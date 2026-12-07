// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"text/template"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
)

//go:embed templates/upgrade-agent.sh.tmpl
var upgradeAgentScriptTemplate string

var upgradeAgentScript = template.Must(template.New("upgrade-agent.sh").Parse(upgradeAgentScriptTemplate))

// agentVersion is the version of the BYOH agent on the host. The agent package installs byohctl
// from the same build, and `byohctl version` prints just the version.
func agentVersion(sess session) (string, error) {
	out, err := sess.run("byohctl version")
	if err != nil {
		return "", fmt.Errorf("reading the BYOH agent version: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// EnsureAgentVersions upgrades the BYOH agent on every host that runs a different version than the
// one kubeaid-cli pins, so it matches the BYOH controller. `byohctl rehome` refuses to run when
// they differ, and an older agent would ignore the host's saved identity. Hosts without the agent
// are skipped : onboarding installs the right version.
//
// Upgrading keeps the host's identity and registration : the package's remove script only cleans
// up on a real removal.
func (b *BYOH) EnsureAgentVersions(ctx context.Context) error {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	if byohConfig == nil {
		return errors.New("cloud.byoh is not set in general.yaml")
	}
	want := AgentVersion(byohConfig)
	if want == "" {
		return fmt.Errorf("can't tell the agent version from the agent bundle %q : it needs a tag", AgentBundle(byohConfig))
	}

	for _, h := range hosts(byohConfig) {
		ctx := logger.AppendSlogAttributesToCtx(ctx, []slog.Attr{slog.String("host", h.address)})
		if err := b.ensureAgentVersion(ctx, h, want, AgentBundle(byohConfig), byohConfig.OS.Arch); err != nil {
			return fmt.Errorf("host %s: %w", h.address, err)
		}
	}
	return nil
}

func (b *BYOH) ensureAgentVersion(ctx context.Context, h host, want, bundle, arch string) error {
	sess, err := b.dial(ctx, h)
	if err != nil {
		return err
	}
	defer sess.Close()

	if _, err := sess.run("systemctl is-active --quiet " + agentServiceName); err != nil {
		return nil // Not onboarded yet.
	}

	have, err := agentVersion(sess)
	if err != nil {
		return err
	}
	if have == want {
		return nil
	}

	slog.InfoContext(ctx, "Upgrading the BYOH agent", slog.String("from", have), slog.String("to", want))
	var script strings.Builder
	if err := upgradeAgentScript.Execute(&script, struct{ AgentBundle, Arch string }{bundle, arch}); err != nil {
		return fmt.Errorf("rendering the BYOH agent upgrade script: %w", err)
	}
	if output, err := sess.runScript(script.String()); err != nil {
		return fmt.Errorf("upgrading the BYOH agent from %s to %s: %w\n%s", have, want, err, output)
	}

	if have, err = agentVersion(sess); err != nil {
		return err
	}
	if have != want {
		return fmt.Errorf("the BYOH agent is still %s after upgrading it to %s", have, want)
	}
	return nil
}

// NodeRunningOnAnyHost reports whether any host in general.yaml already runs a Kubernetes node :
// the cluster was (at least partly) bootstrapped, so its control-plane virtual IP may be up. Hosts
// `cluster delete` reset run the agent but no node.
func (b *BYOH) NodeRunningOnAnyHost(ctx context.Context) (bool, error) {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	if byohConfig == nil {
		return false, errors.New("cloud.byoh is not set in general.yaml")
	}
	for _, h := range hosts(byohConfig) {
		sess, err := b.dial(ctx, h)
		if err != nil {
			continue // CheckHosts reports unreachable hosts.
		}
		_, err = sess.run(runsNodeQuery)
		_ = sess.Close()
		if err == nil {
			return true, nil
		}
	}
	return false, nil
}
