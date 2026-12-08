// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1 "k8s.io/api/core/v1"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
)

var (
	bootstrapKubeconfigGVK = schema.GroupVersionKind{
		Group: "infrastructure.cluster.x-k8s.io", Version: "v1beta1", Kind: "BootstrapKubeconfig",
	}
	byoHostListGVK = schema.GroupVersionKind{
		Group: "infrastructure.cluster.x-k8s.io", Version: "v1beta1", Kind: "ByoHostList",
	}
	byoHostGVK = byoHostListGVK.GroupVersion().WithKind("ByoHost")
)

func listByoHosts(ctx context.Context, c client.Client, namespace string) ([]unstructured.Unstructured, error) {
	byoHosts := &unstructured.UnstructuredList{}
	byoHosts.SetGroupVersionKind(byoHostListGVK)
	if err := c.List(ctx, byoHosts, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("listing ByoHosts: %w", err)
	}
	return byoHosts.Items, nil
}

// readHostName returns the host's name as BYOH normalizes it.
func readHostName(sess session) (string, error) {
	rawHostName, err := sess.run("hostname")
	if err != nil {
		return "", fmt.Errorf("reading the host name: %w", err)
	}
	return normalizeHostName(rawHostName)
}

func agentRunning(sess session) (bool, error) {
	return ask(sess, "systemctl is-active --quiet "+agentServiceName)
}

const (
	credentialTimeout = 2 * time.Minute
	// After the package is installed, the agent has to get its CSR approved and register.
	registrationTimeout = 5 * time.Minute
	// Releasing a host runs kubeadm reset and BYOH's uninstall script on it, after Cluster API has
	// drained its node.
	releaseTimeout = 20 * time.Minute

	credentialSecretKubeconfigKey = "kubeconfig"
	agentServiceName              = "pf9-byohost-agent"
)

// pollInterval is a variable so tests can speed it up.
var pollInterval = 3 * time.Second

// Inventory maps each host's normalized host name (the ByoHost name without its suffix) to its
// pool.
type Inventory map[string]string

// OnboardHosts installs the BYOH agent on every host in general.yaml that doesn't run it yet, and
// waits until each host is registered as a ByoHost in its pool on the target cluster. It returns
// the hosts general.yaml lists.
func (b *BYOH) OnboardHosts(ctx context.Context, target Target) (Inventory, error) {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	if byohConfig == nil {
		return nil, errNoBYOHConfig
	}
	if err := target.validate(); err != nil {
		return nil, err
	}

	agentBundle := AgentBundle(byohConfig)

	expected := Inventory{}
	for _, h := range hosts(byohConfig) {
		ctx := logger.AppendSlogAttributesToCtx(ctx, []slog.Attr{
			slog.String("host", h.address), slog.String("pool", h.pool),
		})

		hostName, err := b.onboardHost(ctx, h, onboardHostParams{
			Target:      target,
			osVersion:   byohConfig.OS.Version,
			arch:        byohConfig.OS.Arch,
			agentBundle: agentBundle,
		})
		if err != nil {
			return nil, fmt.Errorf("onboarding host %s: %w", h.address, err)
		}
		if pool, ok := expected[hostName]; ok {
			return nil, fmt.Errorf("hosts in pools %q and %q both have the host name %q: BYOH needs unique host names",
				pool, h.pool, hostName)
		}
		expected[hostName] = h.pool
	}

	if err := relabelMovedHosts(ctx, target, expected); err != nil {
		return nil, err
	}
	return expected, waitForByoHosts(ctx, target.Client, target.Namespace, expected)
}

type onboardHostParams struct {
	Target

	osVersion   string
	arch        string
	agentBundle string
}

// onboardHost returns the host's normalized host name.
func (b *BYOH) onboardHost(ctx context.Context, h host, params onboardHostParams) (string, error) {
	sess, err := b.dial(ctx, h)
	if err != nil {
		return "", err
	}
	defer sess.Close()

	hostName, err := readHostName(sess)
	if err != nil {
		return "", err
	}

	running, err := agentRunning(sess)
	if err != nil {
		return "", err
	}
	if running {
		if err := setAgentPool(sess, h.pool); err != nil {
			return "", err
		}
		return hostName, adoptRunningAgent(ctx, sess, params.Target, hostName)
	}

	// Without the agent, a host running a node is another cluster's (a typo or a reused address in
	// general.yaml), or this cluster's with its agent stopped. Installing the agent would put it in
	// this cluster's pool, where Cluster API could claim it.
	runsNode, err := ask(sess, runsNodeQuery)
	if err != nil {
		return "", err
	}
	if runsNode {
		return "", fmt.Errorf("%s runs a Kubernetes node but not the BYOH agent : %s", hostName, nodeWithoutAgentHint)
	}

	// An agent whose cluster is gone (deleted while the host was unreachable, so BYOH never reset
	// it) can't log in and keeps exiting. Installing again keeps its old identity, so it's rehomed.
	rehomed, err := rehomeStoppedAgent(ctx, sess, params.Target, hostName, h.pool)
	if err != nil || rehomed {
		return hostName, err
	}

	kubeconfig, err := issueBootstrapKubeconfig(ctx, params.Target, hostName)
	if err != nil {
		return "", err
	}

	script, err := renderInstallAgentScript(newInstallAgentParams(
		params.osVersion, params.arch, params.Namespace, h, params.APIServer, params.agentBundle, kubeconfig,
	))
	if err != nil {
		return "", err
	}

	slog.InfoContext(ctx, "Installing the BYOH agent", slog.String("hostname", hostName))
	if output, err := sess.runScript(script); err != nil {
		return "", fmt.Errorf("installing the BYOH agent: %w\n%s", err, output)
	}
	return hostName, nil
}

// adoptRunningAgent handles a host that already runs the agent. Talking to the target cluster, it's
// onboarded already. Talking to another one (like a management cluster that was deleted and
// recreated, after `cluster delete` reset the host), it's rehomed to the target, unless the host
// still runs a node : then it belongs to a live cluster, and taking it would break that cluster.
func adoptRunningAgent(ctx context.Context, sess session, target Target, hostName string) error {
	server, onTarget, err := agentTalksTo(sess, target)
	if err != nil {
		return err
	}
	if onTarget {
		slog.InfoContext(ctx, "BYOH agent already running, skipping", slog.String("hostname", hostName))
		return nil
	}

	runsNode, err := ask(sess, runsNodeQuery)
	if err != nil {
		return err
	}
	if runsNode {
		return fmt.Errorf("the BYOH agent on %s talks to another cluster (at %s), and the host runs a Kubernetes "+
			"node : it belongs to that cluster. Delete it first, or take the host out of general.yaml",
			hostName, server)
	}
	return rehomeAgent(ctx, sess, target, hostName, server)
}

// rehomeStoppedAgent rehomes the agent of a host that runs no node, when the agent is installed but
// not running and talks to another cluster. It reports whether it did.
func rehomeStoppedAgent(ctx context.Context, sess session, target Target, hostName, pool string) (bool, error) {
	installed, err := ask(sess, agentKubeconfigExistsQuery)
	if err != nil || !installed {
		return false, err
	}
	if err := setAgentPool(sess, pool); err != nil {
		return false, err
	}
	server, onTarget, err := agentTalksTo(sess, target)
	if err != nil || onTarget {
		return false, err
	}
	return true, rehomeAgent(ctx, sess, target, hostName, server)
}

// agentEnvFile is where the agent's systemd unit reads its labels (REGION) from; the package's
// setup writes it from agentRegionPath.
const (
	agentEnvFile    = "/etc/pf9-byohost-agent.service.d/pf9-byohost-agent.conf"
	agentRegionPath = "/root/.byoh/region"
)

// setAgentPool makes the installed agent label its ByoHost with the host's pool in general.yaml.
// The agent only labels a ByoHost when it creates it, so a pool move only relabels the ByoHost;
// without this, a host that registers again (after `cluster delete`, on a new cluster) would come
// back in its first pool, where Cluster API could claim it for the wrong role.
func setAgentPool(sess session, pool string) error {
	labels := constants.BYOHPoolLabel + "=" + pool
	if _, err := sess.run(setAgentPoolCommand(labels)); err != nil {
		return fmt.Errorf("setting the BYOH agent's pool to %s: %w", pool, err)
	}
	return nil
}

// setAgentPoolCommand writes the agent's labels. Pool names are DNS labels, so they need no quoting.
func setAgentPoolCommand(labels string) string {
	return fmt.Sprintf("printf '%%s' '%s' > %s && sed -i 's|^REGION=.*|REGION=%s|' %s",
		labels, agentRegionPath, labels, agentEnvFile)
}

// nodeWithoutAgentHint says what a host running a node without the agent is, and what to do.
const nodeWithoutAgentHint = "it's another cluster's node (check its address in general.yaml), or this " +
	"cluster's with its agent stopped (run 'systemctl start " + agentServiceName + "' on it)"

// runsNodeQuery succeeds when kubeadm has set the host up as a node (BYOH removes it on reset).
const runsNodeQuery = "test -e /etc/kubernetes/kubelet.conf"

// issueBootstrapKubeconfig creates (or reuses) the host's BootstrapKubeconfig and returns the
// bootstrap kubeconfig the BYOH controller issues for it. The agent trades it for a client
// certificate bound to this host name.
func issueBootstrapKubeconfig(ctx context.Context, params Target, hostName string) ([]byte, error) {
	name := "kubeaid-" + hostName
	key := client.ObjectKey{Namespace: params.Namespace, Name: name}

	bootstrapKubeconfig := &unstructured.Unstructured{}
	bootstrapKubeconfig.SetGroupVersionKind(bootstrapKubeconfigGVK)
	bootstrapKubeconfig.SetNamespace(params.Namespace)
	bootstrapKubeconfig.SetName(name)
	bootstrapKubeconfig.Object["spec"] = map[string]any{
		"apiserver":                  params.APIServer,
		"certificate-authority-data": base64.StdEncoding.EncodeToString(params.RestConfig.CAData),
		"hostName":                   hostName,
	}

	err := params.Client.Create(ctx, bootstrapKubeconfig)
	switch {
	case apierrors.IsAlreadyExists(err):
		// A previous run created it but didn't finish installing the agent. Its token may have
		// expired since, so start over with a fresh one.
		existing := &unstructured.Unstructured{}
		existing.SetGroupVersionKind(bootstrapKubeconfigGVK)
		if err := params.Client.Get(ctx, key, existing); err != nil {
			return nil, fmt.Errorf("reading BootstrapKubeconfig %s: %w", name, err)
		}
		if err := params.Client.Delete(ctx, existing); client.IgnoreNotFound(err) != nil {
			return nil, fmt.Errorf("deleting stale BootstrapKubeconfig %s: %w", name, err)
		}
		if err := waitForDeletion(ctx, params.Client, key); err != nil {
			return nil, err
		}
		if err := params.Client.Create(ctx, bootstrapKubeconfig); err != nil {
			return nil, fmt.Errorf("creating BootstrapKubeconfig %s: %w", name, err)
		}

	case err != nil:
		return nil, fmt.Errorf("creating BootstrapKubeconfig %s: %w", name, err)
	}

	secretName, err := waitForCredentialSecretRef(ctx, params.Client, key)
	if err != nil {
		return nil, err
	}

	secret := &corev1.Secret{}
	if err := params.Client.Get(ctx, client.ObjectKey{Namespace: params.Namespace, Name: secretName}, secret); err != nil {
		return nil, fmt.Errorf("reading bootstrap credential Secret %s: %w", secretName, err)
	}
	kubeconfig := secret.Data[credentialSecretKubeconfigKey]
	if len(kubeconfig) == 0 {
		return nil, fmt.Errorf("bootstrap credential Secret %s has no %q key", secretName, credentialSecretKubeconfigKey)
	}
	return kubeconfig, nil
}

func waitForDeletion(ctx context.Context, c client.Client, key client.ObjectKey) error {
	return poll(ctx, credentialTimeout, func() (bool, error) {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(bootstrapKubeconfigGVK)
		err := c.Get(ctx, key, obj)
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	}, fmt.Sprintf("BootstrapKubeconfig %s to be deleted", key.Name))
}

func waitForCredentialSecretRef(ctx context.Context, c client.Client, key client.ObjectKey) (string, error) {
	var secretName string
	err := poll(ctx, credentialTimeout, func() (bool, error) {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(bootstrapKubeconfigGVK)
		if err := c.Get(ctx, key, obj); err != nil {
			return false, err
		}
		name, _, err := unstructured.NestedString(obj.Object, "status", "credentialSecretRef")
		secretName = name
		return name != "", err
	}, fmt.Sprintf("the BYOH controller to issue a credential for BootstrapKubeconfig %s", key.Name))
	return secretName, err
}

// waitForByoHosts waits until every expected host has registered a ByoHost in its pool.
func waitForByoHosts(ctx context.Context, c client.Client, namespace string, expected Inventory) error {
	var missing []string
	err := poll(ctx, registrationTimeout, func() (bool, error) {
		byoHosts, err := listByoHosts(ctx, c, namespace)
		if err != nil {
			return false, err
		}

		missing = missingByoHosts(byoHosts, expected)
		return len(missing) == 0, nil
	}, "the hosts to register as ByoHosts")
	if err != nil && len(missing) > 0 {
		return fmt.Errorf("%w: not registered: %s (see /var/log/pf9/byoh/byoh-agent.log on those hosts)",
			err, strings.Join(missing, ", "))
	}
	return err
}

// anyPool, as a host's pool in the inventory missingByoHosts checks, accepts its ByoHost in any pool.
const anyPool = ""

// missingByoHosts returns the expected hosts (as "<host name> (<pool>)") with no ByoHost in their
// pool.
func missingByoHosts(byoHosts []unstructured.Unstructured, expected Inventory) []string {
	type hostInPool struct{ hostName, pool string }
	registered := map[hostInPool]bool{}
	for _, byoHost := range byoHosts {
		hostName := hostNameOf(byoHost.GetName(), expected)
		registered[hostInPool{hostName, byoHost.GetLabels()[constants.BYOHPoolLabel]}] = true
		registered[hostInPool{hostName, anyPool}] = true
	}

	var missing []string
	for hostName, pool := range expected {
		if !registered[hostInPool{hostName, pool}] {
			if pool == anyPool {
				missing = append(missing, hostName)
				continue
			}
			missing = append(missing, fmt.Sprintf("%s (%s)", hostName, pool))
		}
	}
	sort.Strings(missing)
	return missing
}

func poll(ctx context.Context, timeout time.Duration, done func() (bool, error), what string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	var lastErr error
	for {
		ok, err := done()
		if ok && err == nil {
			return nil
		}
		if err != nil {
			lastErr = err
		}

		select {
		case <-ctx.Done():
			if lastErr != nil {
				return fmt.Errorf("timed out after %s waiting for %s: %w", timeout, what, lastErr)
			}
			return fmt.Errorf("timed out after %s waiting for %s", timeout, what)
		case <-ticker.C:
		}
	}
}
