// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/config/parser"
	configSetup "github.com/Obmondo/kubeaid-cli/pkg/config/setup"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/core"
	"github.com/Obmondo/kubeaid-cli/pkg/utils"
	gitUtils "github.com/Obmondo/kubeaid-cli/pkg/utils/git"
)

var CheckCmd = &cobra.Command{
	Use:   "check",
	Short: "Check the config, Docker and both kubeaid-config keys, without creating anything",
	Long: `Runs the checks cluster bootstrap runs before it creates anything, then exits:

  - general.yaml and secrets.yaml parse and validate, with bootstrap's rules
    (an end-of-life Kubernetes version or one key for ArgoCD and pushing fail)
  - Docker is reachable and can run the K3D cluster, when the provider needs it
  - ArgoCD's deploy key can read kubeaid-config (and warns when it can push)
  - kubeaid-cli's push key, or SSH agent, can push to kubeaid-config (nothing is pushed)
  - with BYOH, every host is reachable and ready, as bootstrap checks it

It exits non-zero when a check fails, so it can run in CI. It writes only its
log and the known_hosts file under the cluster's outputs directory. With the
SSH agent, the push check may need a YubiKey touch.`,

	Args: cobra.NoArgs,

	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()

		// Bootstrap's rules, so a config that passes here isn't refused there.
		parser.RejectEOLK8sVersion = true
		parser.RejectSharedGitKey = true

		// Parse and validation failures stop here, with the same message bootstrap gives.
		if err := configSetup.Prepare(ctx); err != nil {
			return fmt.Errorf("preparing config files: %w", err)
		}
		if err := utils.InitTempDir(ctx); err != nil {
			return fmt.Errorf("initializing temp dir: %w", err)
		}

		// UsesSSHAgent, not git.useSSHAgent: a git block with neither key field also pushes with the agent.
		if gitUtils.UsesSSHAgent(config.ParsedGeneralConfig.Git) {
			fmt.Fprintln(os.Stderr, "  Pushing with your SSH agent: touch your YubiKey if it blinks.") //nolint:forbidigo
		}

		checks := core.CheckConfig(ctx, core.CheckConfigArgs{SkipMonitoringSetup: checkSkipMonitoringSetup})
		report, failed := core.RenderConfigChecks(checks)
		fmt.Fprint(os.Stderr, "\n"+report+"\n") //nolint:forbidigo

		if failed > 0 {
			return errConfigCheckFailed(failed)
		}
		return nil
	},
}

func errConfigCheckFailed(failed int) error {
	if failed == 1 {
		return errors.New("1 check failed")
	}
	return fmt.Errorf("%d checks failed", failed)
}

var checkSkipMonitoringSetup bool

func init() {
	CheckCmd.Flags().
		BoolVar(&checkSkipMonitoringSetup, constants.FlagNameSkipMonitoringSetup, false,
			"Check as for a bootstrap with KubePrometheus skipped: Bare Metal then needs no Docker")
}
