// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/globals"
	"github.com/Obmondo/clusteraid/pkg/utils"
	gitUtils "github.com/Obmondo/clusteraid/pkg/utils/git"
	"github.com/Obmondo/clusteraid/pkg/utils/logger"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

// ConfigCheck is one line of `config check`.
type ConfigCheck struct {
	// Name says what passes, like "Docker is reachable".
	Name string
	// Err is set when the check failed, and says what to do.
	Err error
	// Warning is set when the check passed with something to fix.
	Warning string
	// Skipped says why the check didn't run.
	Skipped string
}

type CheckConfigArgs struct {
	SkipMonitoringSetup bool
}

// Swapped in tests, so they don't depend on this machine's Docker or a Git server.
var (
	dockerReachableFn       = utils.EnsureDockerDaemonReachable
	dockerCanRunK3sFn       = utils.EnsureDockerCanRunK3s
	gitAuthMethodFn         = gitUtils.GitAuthMethod
	argoCDDeployKeyAccessFn = argoCDDeployKeyAccess
	pushKeyAccessFn         = pushKeyAccess
	byohHostsCheckFn        = byohHostsCheck
)

// CheckConfig runs what bootstrap checks before it creates anything. The config
// files were parsed and validated before this runs, with bootstrap's rules.
func CheckConfig(ctx context.Context, args CheckConfigArgs) []ConfigCheck {
	checks := []ConfigCheck{{
		Name: fmt.Sprintf("general.yaml and secrets.yaml are valid, and Kubernetes %s is supported",
			config.ParsedGeneralConfig.Cluster.K8sVersion),
	}}
	checks = append(checks, dockerChecks(ctx, globals.CloudProviderName, args.SkipMonitoringSetup)...)
	checks = append(checks, gitAccessChecks(ctx)...)
	if globals.CloudProviderName == constants.CloudProviderBYOH {
		checks = append(checks, ConfigCheck{Name: "The BYOH hosts are ready", Err: byohHostsCheckFn(ctx)})
	}
	return checks
}

// byohHostsCheck is bootstrap's BYOH preflight, without stopping: every host is reachable and ready,
// and the control-plane virtual IP is free unless a host runs a node already.
func byohHostsCheck(ctx context.Context) error {
	provider := byohProvider()
	if provider == nil {
		return errors.New("the BYOH cloud provider isn't set up")
	}
	clusterExists, err := provider.NodeRunningOnAnyHost(ctx)
	if err != nil {
		return err
	}
	return provider.CheckHosts(ctx, "", !clusterExists)
}

// needsDocker matches bootstrap: the K3D management cluster and the KubePrometheus
// build both need Docker, so only Bare Metal and Local k0s, with monitoring skipped, go without.
func needsDocker(provider string, skipMonitoringSetup bool) bool {
	return needsK3s(provider) || !skipMonitoringSetup
}

// needsK3s: Bare Metal and Local k0s don't create a K3D cluster.
func needsK3s(provider string) bool {
	localK0s := provider == constants.CloudProviderLocal && config.LocalK0sEnabled()
	return provider != constants.CloudProviderBareMetal && !localK0s
}

func dockerChecks(ctx context.Context, provider string, skipMonitoringSetup bool) []ConfigCheck {
	reachable := ConfigCheck{Name: "Docker is reachable"}
	canRunK3s := ConfigCheck{Name: "Docker can run the K3D cluster"}

	if !needsDocker(provider, skipMonitoringSetup) {
		name := provider
		if provider == constants.CloudProviderLocal {
			name = constants.CloudProviderLocalK0sLabel
		}
		reachable.Skipped = fmt.Sprintf("%s with --%s doesn't need Docker", name, constants.FlagNameSkipMonitoringSetup)
		return []ConfigCheck{reachable}
	}
	reachable.Err = dockerReachableFn(ctx)
	if !needsK3s(provider) {
		return []ConfigCheck{reachable}
	}

	if reachable.Err != nil {
		canRunK3s.Skipped = "Docker isn't reachable"
	} else {
		canRunK3s.Err = dockerCanRunK3sFn(ctx)
	}
	return []ConfigCheck{reachable, canRunK3s}
}

func gitAccessChecks(ctx context.Context) []ConfigCheck {
	// First: it writes the known hosts file the deploy key check reads.
	auth, authErr := gitAuthMethodFn(ctx)

	argoCD := ConfigCheck{Name: "ArgoCD's deploy key can read kubeaid-config"}
	canPush, err := argoCDDeployKeyAccessFn(ctx)
	argoCD.Err = err
	if canPush {
		argoCD.Name += ", but can also push"
		argoCD.Warning = argoCDKeyCanPushWarning()
	}

	push := ConfigCheck{Name: "clusteraid can push to kubeaid-config"}
	if authErr != nil {
		// Without a Git login there's nothing to push with, but the other checks still run.
		push.Err = &accessError{message: gitLoginAdvice(authErr), err: authErr}
	} else {
		push.Err = pushKeyAccessFn(ctx, auth)
	}

	for _, check := range []ConfigCheck{argoCD, push} {
		if check.Err != nil {
			slog.InfoContext(ctx, "Config check failed", slog.String("check", check.Name), logger.Error(check.Err))
		}
	}
	return []ConfigCheck{argoCD, push}
}

// gitLoginAdvice says how to fix a Git login clusteraid couldn't set up.
func gitLoginAdvice(err error) string {
	if gitUtils.UsesSSHAgent(config.ParsedGeneralConfig.Git) {
		return "clusteraid can't use your SSH agent (" + err.Error() + "). " +
			"Start it and load your key, or set git.privateKeyFilePath to a push key file in general.yaml."
	}
	return "clusteraid can't load its push key (" + err.Error() + ")."
}

// The same colours as the rest of clusteraid, for light and dark terminals alike.
var (
	checkPassStyle = lipgloss.NewStyle().Foreground(ui.Success)
	checkFailStyle = lipgloss.NewStyle().Foreground(ui.ErrorColour)
	checkWarnStyle = lipgloss.NewStyle().Foreground(ui.WarningColour)
	checkSkipStyle = lipgloss.NewStyle().Faint(true)
)

// RenderConfigChecks lists the checks, and returns how many failed.
func RenderConfigChecks(checks []ConfigCheck) (string, int) {
	var w strings.Builder
	failed := 0
	for _, check := range checks {
		switch {
		case check.Err != nil:
			failed++
			fmt.Fprintln(&w, checkFailStyle.Render("  ✗ ")+check.Name)
			fmt.Fprintln(&w, indentDetail(check.Err.Error()))
		case check.Skipped != "":
			fmt.Fprintln(&w, checkSkipStyle.Render("  - "+check.Name+" (skipped: "+check.Skipped+")"))
		case check.Warning != "":
			fmt.Fprintln(&w, checkWarnStyle.Render("  ⚠ ")+check.Name)
			fmt.Fprintln(&w, indentDetail(check.Warning))
		default:
			fmt.Fprintln(&w, checkPassStyle.Render("  ✓ ")+check.Name)
		}
	}
	return w.String(), failed
}

// indentDetail puts the explanation under its check. Lines aren't wrapped, so a
// public key in it still copies as one line.
func indentDetail(detail string) string {
	lines := strings.Split(strings.TrimSpace(detail), "\n")
	for i, line := range lines {
		lines[i] = "    " + line
	}
	return strings.Join(lines, "\n")
}
