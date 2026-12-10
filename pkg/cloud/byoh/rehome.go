// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"text/template"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
)

// Labels and annotations BYOH puts on a ByoHost. A host attached to a Machine carries the
// byomachine-name label; the install annotations are how the agent knows, after a move, that its
// node is already set up.
const (
	byoMachineNameLabel        = "byoh.infrastructure.cluster.x-k8s.io/byomachine-name"
	k8sInstalledForAnnotation  = "byoh.infrastructure.cluster.x-k8s.io/k8s-installed-for"
	k8sBootstrappedAnnotation  = "byoh.infrastructure.cluster.x-k8s.io/k8s-bootstrapped-for"
	rehomeBootstrapKubeconfig  = "/root/.byoh/kubeaid-rehome-bootstrap-kubeconfig.yaml"
	agentKubeconfigPath        = "/root/.byoh/config"
	agentKubeconfigExistsQuery = "test -f " + agentKubeconfigPath
	agentKubeconfigServerQuery = "awk '$1 == \"server:\" { print $2; exit }' " + agentKubeconfigPath
	agentKubeconfigCAQuery     = "awk '$1 == \"certificate-authority-data:\" { print $2; exit }' " + agentKubeconfigPath
)

// agentTalksTo reports the API server the host's agent talks to, and whether that's the target
// cluster : the same address and the same CA. A management cluster deleted and created again is
// published at the same address, with a new CA.
func agentTalksTo(sess session, target Target) (string, bool, error) {
	server, err := sess.run(agentKubeconfigServerQuery)
	if err != nil {
		return "", false, fmt.Errorf("reading the agent's API server from %s: %w", agentKubeconfigPath, err)
	}
	server = strings.TrimSpace(server)
	if server != target.APIServer {
		return server, false, nil
	}
	if target.RestConfig == nil || len(target.RestConfig.CAData) == 0 {
		return server, true, nil
	}
	ca, err := sess.run(agentKubeconfigCAQuery)
	if err != nil {
		return "", false, fmt.Errorf("reading the agent's cluster CA from %s: %w", agentKubeconfigPath, err)
	}
	agentCA, err := base64.StdEncoding.DecodeString(strings.TrimSpace(ca))
	if err != nil {
		return server, false, nil //nolint:nilerr // An unreadable CA can't be the target's.
	}
	return server, bytes.Equal(agentCA, target.RestConfig.CAData), nil
}

//go:embed templates/rehome-agent.sh.tmpl
var rehomeAgentScriptTemplate string

var rehomeAgentScript = template.Must(template.New("rehome-agent.sh").Parse(rehomeAgentScriptTemplate))

// PrepareMove checks, on the cluster Cluster API runs on before clusterctl move, that every ByoHost
// can be moved and then rehomed : it has a per-host identity (hosts onboarded with Platform9's
// shared-token flow can't be rehomed), and a host attached to a Machine carries the install
// annotations. The ByoHost status doesn't survive the move; without the annotations the agent
// can't tell its node is already set up.
func PrepareMove(ctx context.Context, c client.Client, namespace string, installKubernetes bool) error {
	byoHosts, err := listByoHosts(ctx, c, namespace)
	if err != nil {
		return err
	}

	var problems []string
	for _, byoHost := range byoHosts {
		if identity, _, _ := unstructured.NestedString(byoHost.Object, "spec", "identity"); identity == "" {
			problems = append(problems, byoHost.GetName()+" has no identity, so it can't be rehomed")
			continue
		}

		machine := byoHost.GetLabels()[byoMachineNameLabel]
		if machine == "" {
			continue
		}
		annotations := byoHost.GetAnnotations()
		if annotations[k8sBootstrappedAnnotation] != machine ||
			(installKubernetes && annotations[k8sInstalledForAnnotation] != machine) {
			problems = append(problems, fmt.Sprintf(
				"%s is attached to %s but its agent hasn't recorded the install : upgrade its agent first",
				byoHost.GetName(), machine))
		}
	}

	if len(problems) > 0 {
		sort.Strings(problems)
		return fmt.Errorf("these hosts can't be moved yet:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}

// RehomeHosts points the agent on every host at the target cluster, with `byohctl rehome` : the
// host keeps its ByoHost name and Kubernetes isn't reinstalled. Hosts whose agent already talks
// to the target are skipped, so it's safe to run again after a partial run.
//
// A host it can't rehome (unreachable, or `byohctl rehome` failed) doesn't stop the others : they'd
// be left talking to a cluster that's being moved away from. It's returned in skipped, as
// "<address>: <reason>". A host without the agent was never onboarded, so it has nothing to rehome
// and is only logged.
func (b *BYOH) RehomeHosts(ctx context.Context, target Target) (skipped []string, err error) {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	if byohConfig == nil {
		return nil, errNoBYOHConfig
	}
	if err := target.validate(); err != nil {
		return nil, err
	}

	expected := Inventory{}
	for _, h := range hosts(byohConfig) {
		ctx := logger.AppendSlogAttributesToCtx(ctx, []slog.Attr{slog.String("host", h.address)})

		hostName, err := b.rehomeHost(ctx, h, target)
		switch {
		case errors.Is(err, errNotOnboarded):
			slog.WarnContext(ctx, "Skipping a host without the BYOH agent : it was never onboarded")
		case err != nil:
			slog.WarnContext(ctx, "Couldn't rehome the BYOH agent, skipping the host", logger.Error(err))
			skipped = append(skipped, fmt.Sprintf("%s: %v", h.address, err))
		default:
			expected[hostName] = h.pool
		}
	}

	if len(expected) > 0 {
		// Rehoming doesn't move hosts between pools (onboarding does), so any pool will do.
		registered := Inventory{}
		for hostName := range expected {
			registered[hostName] = anyPool
		}
		if err := waitForByoHosts(ctx, target.Client, target.Namespace, registered); err != nil {
			return skipped, err
		}
		if err := waitForMachineRefs(ctx, target.Client, target.Namespace, expected); err != nil {
			return skipped, err
		}
	}
	return skipped, nil
}

// errNotOnboarded : the host has no BYOH agent configuration.
var errNotOnboarded = errors.New("the BYOH agent isn't installed")

func (b *BYOH) rehomeHost(ctx context.Context, h host, target Target) (string, error) {
	sess, err := b.dial(ctx, h)
	if err != nil {
		return "", err
	}
	defer sess.Close()

	hostName, err := readHostName(sess)
	if err != nil {
		return "", err
	}

	onboarded, err := ask(sess, agentKubeconfigExistsQuery)
	if err != nil {
		return "", err
	}
	if !onboarded {
		return "", errNotOnboarded
	}
	if err := setAgentPool(sess, h.pool); err != nil {
		return "", err
	}

	server, onTarget, err := agentTalksTo(sess, target)
	if err != nil {
		return "", err
	}
	if onTarget {
		slog.InfoContext(ctx, "BYOH agent already talks to the target cluster, skipping",
			slog.String("hostname", hostName))
		return hostName, nil
	}

	if err := rehomeAgent(ctx, sess, target, hostName, server); err != nil {
		return "", err
	}
	return hostName, nil
}

// rehomeAgent points the host's agent at the target cluster with `byohctl rehome`, keeping its
// identity. It re-registers with a fresh bootstrap kubeconfig, so the cluster the agent talked to
// before needn't be up.
func rehomeAgent(ctx context.Context, sess session, target Target, hostName, from string) error {
	kubeconfig, err := issueBootstrapKubeconfig(ctx, target, hostName)
	if err != nil {
		return err
	}

	var script strings.Builder
	if err := rehomeAgentScript.Execute(&script, struct {
		Path, BootstrapKubeconfigBase64 string
	}{rehomeBootstrapKubeconfig, base64.StdEncoding.EncodeToString(kubeconfig)}); err != nil {
		return fmt.Errorf("rendering the rehome script: %w", err)
	}

	slog.InfoContext(ctx, "Rehoming the BYOH agent", slog.String("hostname", hostName),
		slog.String("from", from), slog.String("to", target.APIServer))
	if output, err := sess.runScript(script.String()); err != nil {
		return fmt.Errorf("byohctl rehome: %w\n%s", err, output)
	}
	return nil
}

// waitForMachineRefs waits until every ByoHost of the expected hosts that's attached to a Machine
// (it has the byomachine-name label) has status.machineRef again. A skipped host's agent can't
// restore it. Until then the agent leaves the node alone, and deleting,
// upgrading or scaling down its Machine would skip `kubeadm reset`.
func waitForMachineRefs(ctx context.Context, c client.Client, namespace string, expected Inventory) error {
	var missing []string
	err := poll(ctx, registrationTimeout, func() (bool, error) {
		byoHosts, err := listByoHosts(ctx, c, namespace)
		if err != nil {
			return false, err
		}

		missing = missing[:0]
		for _, byoHost := range byoHosts {
			if byoHost.GetLabels()[byoMachineNameLabel] == "" {
				continue
			}
			if _, ok := expected[hostNameOf(byoHost.GetName(), expected)]; !ok {
				continue
			}
			if name, _, _ := unstructured.NestedString(byoHost.Object, "status", "machineRef", "name"); name == "" {
				missing = append(missing, byoHost.GetName())
			}
		}
		return len(missing) == 0, nil
	}, "the moved hosts to get their machineRef back")
	if err != nil && len(missing) > 0 {
		return fmt.Errorf("%w: %s (see the MachineRefNotRestored events on their ByoMachines)",
			err, strings.Join(missing, ", "))
	}
	return err
}
