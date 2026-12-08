// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

func TestNormalizeHostName(t *testing.T) {
	tests := map[string]string{
		"cp1":                          "cp1",
		"CP1.Example.COM.":             "cp1.example.com",
		"worker_1\n":                   "worker-1",
		strings.Repeat("a", 60):        strings.Repeat("a", maxHostNameLength),
		strings.Repeat("a", 54) + "-b": strings.Repeat("a", 54),
	}
	for input, want := range tests {
		got, err := normalizeHostName(input)
		require.NoError(t, err, input)
		assert.Equal(t, want, got, input)
	}

	_, err := normalizeHostName("bad host")
	require.Error(t, err)
}

func TestHostsUseOverridesAndPools(t *testing.T) {
	byohConfig := &config.BYOHConfig{
		SSH: config.BareMetalSSHConfig{
			Port:             22,
			SSHKeyPairConfig: &config.SSHKeyPairConfig{PrivateKey: "global-key"},
		},
		ControlPlane: config.BYOHControlPlane{
			Hosts: []*config.BYOHHost{{Address: "10.0.0.1"}},
		},
		NodeGroups: []config.BYOHNodeGroup{{
			NodeGroup: config.NodeGroup{Name: "workers"},
			Hosts: []*config.BYOHHost{{
				Address: "10.0.0.2",
				SSH: &config.BareMetalSSHConfig{
					Port:             2222,
					SSHKeyPairConfig: &config.SSHKeyPairConfig{PrivateKey: "host-key"},
				},
			}},
		}},
	}

	assert.Equal(t, []host{
		{address: "10.0.0.1", pool: constants.BYOHControlPlanePool, sshPort: 22, privateKey: "global-key"},
		{address: "10.0.0.2", pool: "workers", sshPort: 2222, privateKey: "host-key"},
	}, hosts(byohConfig))
}

func TestKubernetesBundleRef(t *testing.T) {
	assert.Equal(t,
		"quay.io/platform9/byoh-bundle-ubuntu_24.04_x86-64_k8s:v1.35.6",
		KubernetesBundleRef("quay.io/platform9/", "24.04", "amd64", "v1.35.6"),
	)
}

// fakeRegistry answers like Quay: 401 with a Bearer challenge without a token, the manifest with
// one, 401 again for a repository it doesn't have.
func fakeRegistry(t *testing.T, existing string) *httptest.Server {
	t.Helper()

	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			assert.Equal(t, "repository:platform9/"+strings.Split(existing, ":")[0]+":pull", r.URL.Query().Get("scope"))
			_, _ = w.Write([]byte(`{"token":"t0k3n"}`))

		case r.Header.Get("Authorization") != "Bearer t0k3n":
			w.Header().Set("WWW-Authenticate",
				`Bearer realm="`+server.URL+`/token",service="registry.test"`)
			w.WriteHeader(http.StatusUnauthorized)

		case r.URL.Path == "/v2/platform9/"+strings.Replace(existing, ":", "/manifests/", 1):
			assert.Equal(t, http.MethodHead, r.Method)
			w.WriteHeader(http.StatusOK)

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestCheckKubernetesBundle(t *testing.T) {
	server := fakeRegistry(t, "byoh-bundle-ubuntu_24.04_x86-64_k8s:v1.35.6")
	registry := strings.TrimPrefix(server.URL, "https://") + "/platform9"

	err := CheckKubernetesBundle(context.Background(), server.Client(),
		KubernetesBundleRef(registry, "24.04", "amd64", "v1.35.6"))
	require.NoError(t, err)

	err = CheckKubernetesBundle(context.Background(), server.Client(),
		KubernetesBundleRef(registry, "24.04", "amd64", "v1.35.7"))
	require.ErrorIs(t, err, ErrBundleNotFound)

	// A registry that can't be reached is not "not found".
	server.Close()
	err = CheckKubernetesBundle(context.Background(), server.Client(),
		KubernetesBundleRef(registry, "24.04", "amd64", "v1.35.6"))
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrBundleNotFound)
}

func TestSupportedVersions(t *testing.T) {
	tags := []string{"v1.34.9", "v1.35.6", "v1.36.1", "v1.35.10", "v1.36.0-rc.1", "v1.36", "latest", "v1.35.6+p9"}
	assert.Equal(t, []string{"v1.36.1", "v1.35.10", "v1.35.6"}, supportedVersions(tags, "v1.35"))
}

func TestDeniedMeansMissing(t *testing.T) {
	assert.True(t, deniedMeansMissing("quay.io", http.StatusUnauthorized))
	assert.False(t, deniedMeansMissing("registry.lab:5001", http.StatusUnauthorized), "a private mirror may need a login")
	assert.False(t, deniedMeansMissing("quay.io", http.StatusInternalServerError))
}

func TestInstallAgentScriptWithoutPrivateAddress(t *testing.T) {
	script, err := renderInstallAgentScript(newInstallAgentParams(
		"24.04", "amd64", "capi-cluster", host{pool: "workers"},
		"https://10.97.0.1:6550", "quay.io/p9/agent:v1", []byte("apiVersion: v1\n"),
	))
	require.NoError(t, err)

	// A host onboarded before with a privateAddress mustn't keep its old node IP.
	assert.NotContains(t, script, "--node-ip=")
	assert.Contains(t, script,
		"rm -f /etc/kubeaid/kubelet-node-ip.env /etc/systemd/system/kubelet.service.d/20-kubeaid-node-ip.conf")
}

func TestParseChallenge(t *testing.T) {
	assert.Equal(t,
		map[string]string{"realm": "https://quay.io/v2/auth", "service": "quay.io"},
		parseChallenge(`Bearer realm="https://quay.io/v2/auth",service="quay.io"`),
	)
	assert.Empty(t, parseChallenge(`Basic realm="x"`))
}

func TestInstallAgentScript(t *testing.T) {
	script, err := renderInstallAgentScript(newInstallAgentParams(
		"24.04", "amd64", "capi-cluster", host{pool: "workers", privateAddress: "10.0.0.5"},
		"https://10.97.0.1:6550", "quay.io/p9/agent:v1", []byte("apiVersion: v1\n"),
	))
	require.NoError(t, err)

	// The kubelet package ships /etc/default/kubelet as a config file : writing it makes dpkg stop
	// and ask, failing BYOH's install.
	assert.NotContains(t, script, "> /etc/default/kubelet")

	for _, want := range []string{
		`echo 'KUBELET_EXTRA_ARGS=--node-ip=10.0.0.5' > /etc/kubeaid/kubelet-node-ip.env`,
		"/etc/systemd/system/kubelet.service.d/20-kubeaid-node-ip.conf",
		`"https://10.97.0.1:6550/version"`,
		`[ "${VERSION_ID}" = "24.04" ]`,
		`printf '%s' "capi-cluster" > /root/.byoh/namespace`,
		`printf '%s' "kubeaid.io/byoh-pool=workers" > /root/.byoh/region`,
		base64.StdEncoding.EncodeToString([]byte("apiVersion: v1\n")),
		`imgpkg pull -i "quay.io/p9/agent:v1"`,
		"imgpkg-linux-amd64",
		constants.BYOHImgpkgSHA256,
		`apt_get() { apt-get -o DPkg::Lock::Timeout=600 "$@"; }`,
		`apt_get install -y -q --reinstall "${bundle}/pf9-byohost-agent.deb"`,
	} {
		assert.Contains(t, script, want)
	}

	// The script must at least be valid bash.
	if _, err := exec.LookPath("bash"); err == nil {
		path := filepath.Join(t.TempDir(), "install-agent.sh")
		require.NoError(t, os.WriteFile(path, []byte(script), 0o600))
		output, err := exec.Command("bash", "-n", path).CombinedOutput() //nolint:gosec // path is this test's own temp file.
		require.NoError(t, err, string(output))
	}
}

func TestLimitedBufferKeepsTheTail(t *testing.T) {
	buffer := &limitedBuffer{limit: 5}
	_, _ = buffer.Write([]byte("abc"))
	_, _ = buffer.Write([]byte("defgh"))
	assert.Equal(t, "defgh", buffer.String())
}

func byoHost(name, pool string) unstructured.Unstructured {
	u := unstructured.Unstructured{}
	u.SetName(name)
	u.SetLabels(map[string]string{constants.BYOHPoolLabel: pool})
	return u
}

func TestMissingByoHosts(t *testing.T) {
	expected := map[string]string{"cp1": "control-plane", "w1": "workers", "w2": "workers"}

	missing := missingByoHosts([]unstructured.Unstructured{
		byoHost("cp1-4hrqm", "control-plane"),
		byoHost("w1", "workers"),          // an agent without a per-host identity
		byoHost("w2-b856g", "other-pool"), // registered, but in the wrong pool
		byoHost("w22-b856g", "workers"),   // a different host whose name starts with w2
	}, expected)

	assert.Equal(t, []string{"w2 (workers)"}, missing)

	// Rehoming waits for the hosts in any pool.
	missing = missingByoHosts([]unstructured.Unstructured{
		byoHost("cp1-4hrqm", "control-plane"),
		byoHost("w2-b856g", "other-pool"),
	}, Inventory{"cp1": anyPool, "w1": anyPool, "w2": anyPool})
	assert.Equal(t, []string{"w1"}, missing)
}

// fakeSession plays a host : it records what was run on it, and answers like the BYOH agent
// would.
type fakeSession struct {
	hostName     string
	agentRunning bool
	// version is what `byohctl version` prints; an upgrade script sets it to upgradeTo.
	version, upgradeTo string
	// server is the API the agent talks to; a rehome script sets it to rehomeTo.
	server, rehomeTo string
	// preflight is what the pre-check script prints.
	preflight string
	purged    bool
	// ca is the cluster CA in the agent's kubeconfig; empty means the tests' cluster ("ca").
	ca string
	// runsNode : kubeadm set the host up as a node (of whichever cluster).
	runsNode bool
	// nodeIPCleaned : the privateAddress kubelet drop-in was removed.
	nodeIPCleaned bool
	// broken : the SSH session breaks on every command after reading the host name.
	broken bool
	// pool is the pool the agent labels its ByoHost with when it creates it.
	pool string

	mu      sync.Mutex
	scripts []string
}

// no is how a host answers "no" to a query : the command exits non-zero.
func no(cmd string) error { return &exitError{cmd: cmd, code: 1} }

func (s *fakeSession) run(cmd string) (string, error) {
	if s.broken && cmd != "hostname" {
		return "", errors.New("ssh: session broken")
	}
	for _, pool := range []string{"control-plane", "workers", "gpu"} {
		if cmd == setAgentPoolCommand(constants.BYOHPoolLabel+"="+pool) {
			s.pool = pool
			return "", nil
		}
	}
	switch cmd {
	case "hostname":
		return s.hostName + "\n", nil
	case "systemctl is-active --quiet " + agentServiceName:
		if s.agentRunning {
			return "", nil
		}
		return "", no(cmd)
	case "byohctl version":
		return s.version + "\n", nil
	case agentKubeconfigServerQuery:
		return s.server + "\n", nil
	case agentKubeconfigExistsQuery:
		if s.server != "" {
			return "", nil
		}
		return "", no(cmd)
	case purgeAgentCommand:
		s.purged = true
		return "", nil
	case agentKubeconfigCAQuery:
		ca := s.ca
		if ca == "" {
			ca = "ca"
		}
		return base64.StdEncoding.EncodeToString([]byte(ca)) + "\n", nil
	case removeNodeIPDropInCommand:
		s.nodeIPCleaned = true
		return "", nil
	case runsNodeQuery:
		if s.runsNode {
			return "", nil
		}
		return "", no(cmd)
	}
	return "", errors.New("unexpected command " + cmd)
}

func (s *fakeSession) runScript(script string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scripts = append(s.scripts, script)
	switch {
	case strings.Contains(script, "BYOH agent upgraded"):
		s.version = s.upgradeTo
	case strings.Contains(script, "byohctl rehome"):
		s.server = s.rehomeTo
	case strings.Contains(script, "PROBLEM"):
		return s.preflight, nil
	}
	return "", nil
}

func (s *fakeSession) Close() error { return nil }

// fakeBYOHController plays the BYOH controller and agents against the fake client: it issues a
// credential for every BootstrapKubeconfig, and registers a ByoHost for every host that got the
// agent script.
func fakeBYOHController(ctx context.Context, t *testing.T, c client.Client, sessions map[string]*fakeSession) {
	t.Helper()

	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}

			list := &unstructured.UnstructuredList{}
			list.SetGroupVersionKind(bootstrapKubeconfigGVK.GroupVersion().WithKind("BootstrapKubeconfigList"))
			if err := c.List(ctx, list); err != nil {
				continue
			}
			for i := range list.Items {
				item := &list.Items[i]
				if ref, _, _ := unstructured.NestedString(item.Object, "status", "credentialSecretRef"); ref != "" {
					continue
				}
				secret := &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Namespace: item.GetNamespace(), Name: item.GetName() + "-cred"},
					Data:       map[string][]byte{credentialSecretKubeconfigKey: []byte("kubeconfig-for-" + item.GetName())},
				}
				_ = c.Create(ctx, secret)
				_ = unstructured.SetNestedField(item.Object, secret.Name, "status", "credentialSecretRef")
				_ = c.Update(ctx, item)
			}

			for _, sess := range sessions {
				sess.mu.Lock()
				installed := len(sess.scripts) > 0
				sess.mu.Unlock()
				if !installed && !sess.agentRunning {
					continue
				}
				pool := "workers"
				if strings.HasPrefix(strings.ToLower(sess.hostName), "cp") {
					pool = constants.BYOHControlPlanePool
				}
				registered := &unstructured.Unstructured{}
				registered.SetGroupVersionKind(byoHostListGVK.GroupVersion().WithKind("ByoHost"))
				registered.SetNamespace("capi-cluster")
				registered.SetName(strings.ToLower(sess.hostName) + "-abcde")
				registered.SetLabels(map[string]string{constants.BYOHPoolLabel: pool})
				_ = c.Create(ctx, registered)
			}
		}
	}()
}

func TestOnboardHosts(t *testing.T) {
	originalPollInterval := pollInterval
	pollInterval = 10 * time.Millisecond
	t.Cleanup(func() { pollInterval = originalPollInterval })

	originalGeneralConfig := config.ParsedGeneralConfig
	t.Cleanup(func() { config.ParsedGeneralConfig = originalGeneralConfig })

	config.ParsedGeneralConfig = &config.GeneralConfig{
		Cloud: config.CloudConfig{BYOH: &config.BYOHConfig{
			SSH:               config.BareMetalSSHConfig{Port: 22},
			ManagementCluster: config.BYOHManagementClusterConfig{APIServerHost: "10.97.0.1", APIServerPort: 6550},
			OS:                config.BYOHOSConfig{Version: "24.04", Arch: "amd64"},
			ControlPlane: config.BYOHControlPlane{
				Hosts: []*config.BYOHHost{{Address: "10.97.0.11"}},
			},
			NodeGroups: []config.BYOHNodeGroup{{
				NodeGroup: config.NodeGroup{Name: "workers"},
				Hosts:     []*config.BYOHHost{{Address: "10.97.0.21"}, {Address: "10.97.0.22"}},
			}},
		}},
	}

	sessions := map[string]*fakeSession{
		"10.97.0.11": {hostName: "CP1"},
		"10.97.0.21": {hostName: "w1"},
		// Onboarded by an earlier run.
		"10.97.0.22": {hostName: "w2", agentRunning: true, server: "https://10.97.0.1:6550"},
	}

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).Build()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fakeBYOHController(ctx, t, c, sessions)

	provider := &BYOH{dial: func(_ context.Context, h host) (session, error) {
		return sessions[h.address], nil
	}}
	inventory, err := provider.OnboardHosts(ctx, Target{
		Client:     c,
		RestConfig: &rest.Config{TLSClientConfig: rest.TLSClientConfig{CAData: []byte("ca")}},
		Namespace:  "capi-cluster",
		APIServer:  ManagementAPIServer(config.ParsedGeneralConfig.Cloud.BYOH),
	})
	require.NoError(t, err)
	assert.Equal(t, Inventory{"cp1": "control-plane", "w1": "workers", "w2": "workers"}, inventory)

	// The running agent was left alone.
	assert.Empty(t, sessions["10.97.0.22"].scripts)

	// The new hosts got the agent, in their pools, with their own bootstrap kubeconfig.
	require.Len(t, sessions["10.97.0.11"].scripts, 1)
	cpScript := sessions["10.97.0.11"].scripts[0]
	assert.Contains(t, cpScript, "kubeaid.io/byoh-pool=control-plane")
	assert.Contains(t, cpScript, base64.StdEncoding.EncodeToString([]byte("kubeconfig-for-kubeaid-cp1")))
	assert.Contains(t, cpScript, constants.BYOHAgentBundleRepo+":"+constants.BYOHVersion)
	require.Len(t, sessions["10.97.0.21"].scripts, 1)
	assert.Contains(t, sessions["10.97.0.21"].scripts[0], "kubeaid.io/byoh-pool=workers")

	// The BootstrapKubeconfig points the agent at this machine, for the normalized host name.
	bootstrapKubeconfig := &unstructured.Unstructured{}
	bootstrapKubeconfig.SetGroupVersionKind(bootstrapKubeconfigGVK)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "capi-cluster", Name: "kubeaid-cp1"}, bootstrapKubeconfig))
	spec, _, _ := unstructured.NestedStringMap(bootstrapKubeconfig.Object, "spec")
	assert.Equal(t, map[string]string{
		"apiserver":                  "https://10.97.0.1:6550",
		"certificate-authority-data": base64.StdEncoding.EncodeToString([]byte("ca")),
		"hostName":                   "cp1",
	}, spec)
}

// A host reset by `cluster delete` keeps its agent, still pointing at the cluster it was deleted
// from (like a management cluster that's gone since) : onboarding rehomes it instead of waiting
// for a ByoHost that never comes. A host still running a node of another cluster is refused.
func TestOnboardHostsAdoptsAgentsOfOtherClusters(t *testing.T) {
	fastPolling(t)
	withBYOHConfig(t, labCluster())
	management := ManagementAPIServer(config.ParsedGeneralConfig.Cloud.BYOH)
	target := func(c client.Client) Target {
		return Target{
			Client:     c,
			RestConfig: &rest.Config{TLSClientConfig: rest.TLSClientConfig{CAData: []byte("ca")}},
			Namespace:  "capi-cluster",
			APIServer:  management,
		}
	}

	sessions := map[string]*fakeSession{
		"10.97.0.11": {hostName: "cp1", agentRunning: true, server: "https://10.97.0.250:6443", rehomeTo: management},
		"10.97.0.21": {hostName: "w1", agentRunning: true, server: management},
	}
	c := fakeClientWith(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fakeBYOHController(ctx, t, c, sessions)

	_, err := providerFor(sessions).OnboardHosts(ctx, target(c))
	require.NoError(t, err)
	require.Len(t, sessions["10.97.0.11"].scripts, 1)
	assert.Contains(t, sessions["10.97.0.11"].scripts[0], "byohctl rehome --bootstrap-kubeconfig")
	assert.Equal(t, management, sessions["10.97.0.11"].server)
	assert.Empty(t, sessions["10.97.0.21"].scripts)

	// Same address, but a new cluster : the management cluster was deleted and created again.
	recreated := map[string]*fakeSession{
		"10.97.0.11": {hostName: "cp1", agentRunning: true, server: management, ca: "old-ca", rehomeTo: management},
		"10.97.0.21": {hostName: "w1", agentRunning: true, server: management},
	}
	c = fakeClientWith(t)
	fakeBYOHController(ctx, t, c, recreated)
	_, err = providerFor(recreated).OnboardHosts(ctx, target(c))
	require.NoError(t, err)
	require.Len(t, recreated["10.97.0.11"].scripts, 1)
	assert.Contains(t, recreated["10.97.0.11"].scripts[0], "byohctl rehome --bootstrap-kubeconfig")
	assert.Empty(t, recreated["10.97.0.21"].scripts)

	// The agent's cluster is gone (deleted while the host was down) : the agent can't log in and
	// keeps exiting. It's rehomed, not installed again over its old identity.
	stopped := map[string]*fakeSession{
		"10.97.0.11": {hostName: "cp1", server: "https://10.97.0.250:6443", ca: "old-ca", rehomeTo: management},
		"10.97.0.21": {hostName: "w1", agentRunning: true, server: management},
	}
	c = fakeClientWith(t)
	fakeBYOHController(ctx, t, c, stopped)
	_, err = providerFor(stopped).OnboardHosts(ctx, target(c))
	require.NoError(t, err)
	require.Len(t, stopped["10.97.0.11"].scripts, 1)
	assert.Contains(t, stopped["10.97.0.11"].scripts[0], "byohctl rehome --bootstrap-kubeconfig")
	assert.Equal(t, management, stopped["10.97.0.11"].server)
	assert.Equal(t, "control-plane", stopped["10.97.0.11"].pool, "its pool comes from general.yaml")

	busy := map[string]*fakeSession{
		"10.97.0.11": {hostName: "cp1", agentRunning: true, server: "https://10.0.0.1:6443", runsNode: true},
		"10.97.0.21": {hostName: "w1", agentRunning: true, server: management},
	}
	_, err = providerFor(busy).OnboardHosts(ctx, target(fakeClientWith(t)))
	require.ErrorContains(t, err, "talks to another cluster")
	assert.Empty(t, busy["10.97.0.11"].scripts, "a host of a live cluster is never rehomed")
}

// Without the agent, a host running a node is another cluster's (or this one's with its agent
// stopped) : it never gets the agent and a bootstrap kubeconfig. A broken SSH session is "couldn't
// check", not "no agent" : it never leads to an install either.
func TestOnboardHostsRefusesNodesWithoutAgent(t *testing.T) {
	fastPolling(t)
	withBYOHConfig(t, labCluster())
	management := ManagementAPIServer(config.ParsedGeneralConfig.Cloud.BYOH)
	target := Target{
		Client:     fakeClientWith(t),
		RestConfig: &rest.Config{TLSClientConfig: rest.TLSClientConfig{CAData: []byte("ca")}},
		Namespace:  "capi-cluster",
		APIServer:  management,
	}

	for name, w1 := range map[string]*fakeSession{
		"node without agent": {hostName: "w1", runsNode: true},
		"broken session":     {hostName: "w1", broken: true},
	} {
		t.Run(name, func(t *testing.T) {
			sessions := map[string]*fakeSession{
				"10.97.0.11": {hostName: "cp1", agentRunning: true, server: management},
				"10.97.0.21": w1,
			}
			_, err := providerFor(sessions).OnboardHosts(context.Background(), target)
			require.Error(t, err)
			assert.Empty(t, w1.scripts, "the agent is never installed")
			if w1.runsNode {
				assert.ErrorContains(t, err, "runs a Kubernetes node but not the BYOH agent")
			} else {
				assert.ErrorContains(t, err, "session broken")
			}
		})
	}
}

func TestOnboardHostsRejectsDuplicateHostNames(t *testing.T) {
	originalGeneralConfig := config.ParsedGeneralConfig
	t.Cleanup(func() { config.ParsedGeneralConfig = originalGeneralConfig })

	config.ParsedGeneralConfig = &config.GeneralConfig{
		Cloud: config.CloudConfig{BYOH: &config.BYOHConfig{
			ManagementCluster: config.BYOHManagementClusterConfig{APIServerHost: "10.97.0.1", APIServerPort: 6550},
			ControlPlane: config.BYOHControlPlane{
				Hosts: []*config.BYOHHost{{Address: "10.97.0.11"}, {Address: "10.97.0.12"}},
			},
		}},
	}

	provider := &BYOH{dial: func(context.Context, host) (session, error) {
		return &fakeSession{hostName: "ubuntu", agentRunning: true, server: "https://10.97.0.1:6550"}, nil
	}}
	_, err := provider.OnboardHosts(context.Background(), Target{
		Client:     fake.NewClientBuilder().Build(),
		RestConfig: &rest.Config{TLSClientConfig: rest.TLSClientConfig{CAData: []byte("ca")}},
		Namespace:  "capi-cluster",
		APIServer:  "https://10.97.0.1:6550",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unique host names")
}
