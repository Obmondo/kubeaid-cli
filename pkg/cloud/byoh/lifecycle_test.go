// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

func withBYOHConfig(t *testing.T, byohConfig *config.BYOHConfig) {
	t.Helper()
	original := config.ParsedGeneralConfig
	t.Cleanup(func() { config.ParsedGeneralConfig = original })
	config.ParsedGeneralConfig = &config.GeneralConfig{Cloud: config.CloudConfig{BYOH: byohConfig}}
}

func fastPolling(t *testing.T) {
	t.Helper()
	original := pollInterval
	pollInterval = 10 * time.Millisecond
	t.Cleanup(func() { pollInterval = original })
}

func providerFor(sessions map[string]*fakeSession) *BYOH {
	return &BYOH{dial: func(_ context.Context, h host) (session, error) {
		sess, ok := sessions[h.address]
		if !ok {
			return nil, errors.New("dial tcp " + h.address + ":22: i/o timeout")
		}
		return sess, nil
	}}
}

func labCluster() *config.BYOHConfig {
	return &config.BYOHConfig{
		SSH:               config.BareMetalSSHConfig{Port: 22},
		ManagementCluster: config.BYOHManagementClusterConfig{APIServerHost: "10.97.0.1", APIServerPort: 6550},
		OS:                config.BYOHOSConfig{Version: "24.04", Arch: "amd64"},
		BundleRegistry:    "quay.io/platform9",
		ControlPlane: config.BYOHControlPlane{
			Endpoint: config.BareMetalControlPlaneEndpoint{Host: "10.97.0.250", Port: 6443},
			Hosts:    []*config.BYOHHost{{Address: "10.97.0.11"}},
		},
		NodeGroups: []config.BYOHNodeGroup{{
			NodeGroup: config.NodeGroup{Name: "workers"},
			Hosts:     []*config.BYOHHost{{Address: "10.97.0.21"}},
		}},
	}
}

func TestAgentVersionAndAPIServers(t *testing.T) {
	byohConfig := labCluster()
	assert.Equal(t, constants.BYOHVersion, AgentVersion(byohConfig))
	assert.Equal(t, "https://10.97.0.1:6550", ManagementAPIServer(byohConfig))
	assert.Equal(t, "https://10.97.0.250:6443", WorkloadAPIServer(byohConfig))

	byohConfig.AgentBundle = "registry.lab:5001/byoh/agent:v9"
	assert.Equal(t, "v9", AgentVersion(byohConfig))
	byohConfig.AgentBundle = "registry.lab:5001/byoh/agent"
	assert.Empty(t, AgentVersion(byohConfig), "the registry port isn't a tag")
	byohConfig.AgentBundle = "registry.lab:5001/byoh/agent:v9@sha256:abc"
	assert.Equal(t, "v9", AgentVersion(byohConfig), "the digest isn't a tag")
}

func TestEnsureAgentVersions(t *testing.T) {
	withBYOHConfig(t, labCluster())
	want := constants.BYOHVersion

	sessions := map[string]*fakeSession{
		"10.97.0.11": {agentRunning: true, version: want},                      // up to date
		"10.97.0.21": {agentRunning: true, version: "v0.0.1", upgradeTo: want}, // old agent
	}
	require.NoError(t, providerFor(sessions).EnsureAgentVersions(context.Background()))

	assert.Empty(t, sessions["10.97.0.11"].scripts, "an up to date agent is left alone")
	require.Len(t, sessions["10.97.0.21"].scripts, 1)
	assert.Contains(t, sessions["10.97.0.21"].scripts[0],
		constants.BYOHAgentBundleRepo+":"+want+"@"+constants.BYOHAgentBundleDigest, "pinned by digest")

	t.Run("hosts without the agent are left to onboarding", func(t *testing.T) {
		sessions := map[string]*fakeSession{"10.97.0.11": {}, "10.97.0.21": {}}
		require.NoError(t, providerFor(sessions).EnsureAgentVersions(context.Background()))
		assert.Empty(t, sessions["10.97.0.11"].scripts)
	})

	t.Run("an upgrade that doesn't take fails", func(t *testing.T) {
		sessions := map[string]*fakeSession{
			"10.97.0.11": {agentRunning: true, version: want},
			"10.97.0.21": {agentRunning: true, version: "v0.0.1", upgradeTo: "v0.0.1"},
		}
		err := providerFor(sessions).EnsureAgentVersions(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "still v0.0.1")
	})
}

func newByoHost(name, pool string, mutate func(*unstructured.Unstructured)) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(byoHostListGVK.GroupVersion().WithKind("ByoHost"))
	u.SetNamespace("capi-cluster")
	u.SetName(name)
	u.SetLabels(map[string]string{constants.BYOHPoolLabel: pool})
	_ = unstructured.SetNestedField(u.Object, "byoh:host:capi-cluster:"+name, "spec", "identity")
	if mutate != nil {
		mutate(u)
	}
	return u
}

func attachedTo(machine string, annotated bool) func(*unstructured.Unstructured) {
	return func(u *unstructured.Unstructured) {
		labels := u.GetLabels()
		labels[byoMachineNameLabel] = machine
		u.SetLabels(labels)
		if annotated {
			u.SetAnnotations(map[string]string{
				k8sInstalledForAnnotation: machine,
				k8sBootstrappedAnnotation: machine,
			})
		}
	}
}

func fakeClientWith(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	builder := fake.NewClientBuilder().WithScheme(scheme)
	for _, object := range objects {
		builder = builder.WithObjects(object)
	}
	return builder.Build()
}

func TestPrepareMove(t *testing.T) {
	ctx := context.Background()

	ready := fakeClientWith(t,
		newByoHost("cp1-aaaaa", "control-plane", attachedTo("byoh-lab-control-plane-x", true)),
		newByoHost("w1-bbbbb", "workers", nil), // not attached yet : fine
	)
	require.NoError(t, PrepareMove(ctx, ready, "capi-cluster", true))

	notReady := fakeClientWith(t,
		newByoHost("cp1-aaaaa", "control-plane", attachedTo("byoh-lab-control-plane-x", false)),
		newByoHost("w1-bbbbb", "workers", func(u *unstructured.Unstructured) {
			unstructured.RemoveNestedField(u.Object, "spec", "identity")
		}),
	)
	err := PrepareMove(ctx, notReady, "capi-cluster", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cp1-aaaaa is attached to byoh-lab-control-plane-x but its agent hasn't recorded")
	assert.Contains(t, err.Error(), "w1-bbbbb has no identity")

	t.Run("golden images don't record an install", func(t *testing.T) {
		goldenImage := fakeClientWith(t, newByoHost("cp1-aaaaa", "control-plane",
			func(u *unstructured.Unstructured) {
				attachedTo("m", false)(u)
				u.SetAnnotations(map[string]string{k8sBootstrappedAnnotation: "m"})
			}))
		require.NoError(t, PrepareMove(ctx, goldenImage, "capi-cluster", false))
	})
}

func TestRehomeHosts(t *testing.T) {
	fastPolling(t)
	withBYOHConfig(t, labCluster())

	workload := WorkloadAPIServer(config.ParsedGeneralConfig.Cloud.BYOH)
	sessions := map[string]*fakeSession{
		// Still on the management cluster.
		"10.97.0.11": {hostName: "cp1", agentRunning: true, server: "https://10.97.0.1:6550", rehomeTo: workload},
		// Rehomed by an earlier run.
		"10.97.0.21": {hostName: "w1", agentRunning: true, server: workload},
	}

	c := fakeClientWith(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fakeBYOHController(ctx, t, c, sessions)

	skipped, err := providerFor(sessions).RehomeHosts(ctx, Target{
		Client:     c,
		RestConfig: &rest.Config{TLSClientConfig: rest.TLSClientConfig{CAData: []byte("ca")}},
		Namespace:  "capi-cluster",
		APIServer:  workload,
	})
	require.NoError(t, err)
	assert.Empty(t, skipped)

	require.Len(t, sessions["10.97.0.11"].scripts, 1)
	assert.Contains(t, sessions["10.97.0.11"].scripts[0], "byohctl rehome --bootstrap-kubeconfig")
	assert.Equal(t, workload, sessions["10.97.0.11"].server)
	assert.Empty(t, sessions["10.97.0.21"].scripts, "an agent already on the target is left alone")
	assert.Equal(t, "control-plane", sessions["10.97.0.11"].pool)
	assert.Equal(t, "workers", sessions["10.97.0.21"].pool, "its pool still follows general.yaml")

	// The new BootstrapKubeconfig points the agent at the virtual IP.
	bootstrapKubeconfig := &unstructured.Unstructured{}
	bootstrapKubeconfig.SetGroupVersionKind(bootstrapKubeconfigGVK)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "capi-cluster", Name: "kubeaid-cp1"}, bootstrapKubeconfig))
	apiServer, _, _ := unstructured.NestedString(bootstrapKubeconfig.Object, "spec", "apiserver")
	assert.Equal(t, workload, apiServer)
}

func TestWaitForMachineRefs(t *testing.T) {
	fastPolling(t)
	ctx := context.Background()

	restored := fakeClientWith(t, newByoHost("cp1-aaaaa", "control-plane", func(u *unstructured.Unstructured) {
		attachedTo("m1", true)(u)
		_ = unstructured.SetNestedField(u.Object, "m1", "status", "machineRef", "name")
	}))
	cp1 := Inventory{"cp1": "control-plane"}
	require.NoError(t, waitForMachineRefs(ctx, restored, "capi-cluster", cp1))

	shortCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	lost := fakeClientWith(t, newByoHost("cp1-aaaaa", "control-plane", attachedTo("m1", true)))
	require.Error(t, waitForMachineRefs(shortCtx, lost, "capi-cluster", cp1))

	// A host that wasn't rehomed can't get its machineRef back : it isn't waited for.
	require.NoError(t, waitForMachineRefs(ctx, lost, "capi-cluster", Inventory{"w1": "workers"}))
}

// One host that can't be rehomed doesn't stop the others : cluster delete would otherwise leave
// the agents split between two clusters.
func TestRehomeHostsSkipsHostsItCantRehome(t *testing.T) {
	fastPolling(t)
	byohConfig := labCluster()
	byohConfig.NodeGroups[0].Hosts = append(byohConfig.NodeGroups[0].Hosts,
		&config.BYOHHost{Address: "10.97.0.22"}, // unreachable
		&config.BYOHHost{Address: "10.97.0.23"}, // never onboarded
		&config.BYOHHost{Address: "10.97.0.24"}, // after the others
	)
	withBYOHConfig(t, byohConfig)

	management := "https://10.97.0.1:6550"
	workload := WorkloadAPIServer(config.ParsedGeneralConfig.Cloud.BYOH)
	sessions := map[string]*fakeSession{
		"10.97.0.11": {hostName: "cp1", agentRunning: true, server: workload, rehomeTo: management},
		"10.97.0.21": {hostName: "w1", agentRunning: true, server: workload, rehomeTo: management},
		"10.97.0.23": {hostName: "w3"},
		"10.97.0.24": {hostName: "w4", agentRunning: true, server: workload, rehomeTo: management},
	}

	// The unreachable host's ByoHost is attached to a Machine, and its agent can't restore its
	// machineRef.
	c := fakeClientWith(t, newByoHost("w2-bbbbb", "workers", attachedTo("m2", true)))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fakeBYOHController(ctx, t, c, sessions)

	skipped, err := providerFor(sessions).RehomeHosts(ctx, Target{
		Client:     c,
		RestConfig: &rest.Config{TLSClientConfig: rest.TLSClientConfig{CAData: []byte("ca")}},
		Namespace:  "capi-cluster",
		APIServer:  management,
	})
	require.NoError(t, err)

	require.Len(t, skipped, 1)
	assert.Contains(t, skipped[0], "10.97.0.22: ")
	for _, address := range []string{"10.97.0.11", "10.97.0.21", "10.97.0.24"} {
		assert.Equal(t, management, sessions[address].server, address)
	}
	assert.Empty(t, sessions["10.97.0.23"].scripts, "a host without the agent has nothing to rehome")
}

func TestCheckHosts(t *testing.T) {
	withBYOHConfig(t, labCluster())

	sessions := map[string]*fakeSession{
		"10.97.0.11": {hostName: "node", preflight: "checking\nPROBLEM: uses cgroup v1 : Kubernetes v1.35 and newer need cgroup v2\n"},
		"10.97.0.21": {hostName: "NODE"}, // the same host name once normalized
	}
	err := providerFor(sessions).CheckHosts(context.Background(), "https://10.97.0.1:6550", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "10.97.0.11 : uses cgroup v1")
	assert.Equal(t, 1, strings.Count(err.Error(), "uses cgroup v1"))
	assert.Contains(t, err.Error(), `both have the host name "node"`)

	script := sessions["10.97.0.11"].scripts[0]
	assert.Contains(t, script, `reach "https://10.97.0.1:6550/version"`)
	assert.Contains(t, script, `reach "https://quay.io/v2/"`)
	assert.Contains(t, script, `ping -c 1 -W 1 "10.97.0.250"`)

	t.Run("a problem on several hosts is reported once", func(t *testing.T) {
		taken := "PROBLEM: something already answers on the control-plane virtual IP 10.97.0.250\n"
		sessions := map[string]*fakeSession{
			"10.97.0.11": {hostName: "cp1", preflight: taken},
			"10.97.0.21": {hostName: "w1", preflight: taken},
		}
		err := providerFor(sessions).CheckHosts(context.Background(), "", true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "10.97.0.11, 10.97.0.21 : something already answers")
		assert.Equal(t, 1, strings.Count(err.Error(), "already answers"))
	})

	sessions = map[string]*fakeSession{"10.97.0.11": {hostName: "cp1"}, "10.97.0.21": {hostName: "w1"}}
	require.NoError(t, providerFor(sessions).CheckHosts(context.Background(), "", false))
	assert.NotContains(t, sessions["10.97.0.11"].scripts[0], "ping -c 1")
	assert.NotContains(t, sessions["10.97.0.11"].scripts[0], "/version")
}

func TestRemovedHostsMarkAndDecommission(t *testing.T) {
	fastPolling(t)
	withBYOHConfig(t, labCluster())
	ctx := context.Background()

	// BYOH labels the ByoHost with <namespace>.<ByoMachine name>, not the Machine name.
	removedByoHost := newByoHost("w2-ccccc", "workers", func(u *unstructured.Unstructured) {
		attachedTo("capi-cluster.byoh-lab-workers-x", true)(u)
		_ = unstructured.SetNestedSlice(u.Object, []any{
			map[string]any{"isDefault": false, "ipAddrs": []any{"192.168.9.9/24"}},
			map[string]any{"isDefault": true, "ipAddrs": []any{"fe80::1/64", "10.97.0.22/24"}},
		}, "status", "network")
	})
	machine := &unstructured.Unstructured{}
	machine.SetGroupVersionKind(machineGVK)
	machine.SetNamespace("capi-cluster")
	machine.SetName("byoh-lab-workers-x")
	byoMachine := newByoMachine("byoh-lab-workers-x", "byoh-lab-workers-x")
	bootstrapKubeconfig := &unstructured.Unstructured{}
	bootstrapKubeconfig.SetGroupVersionKind(bootstrapKubeconfigGVK)
	bootstrapKubeconfig.SetNamespace("capi-cluster")
	bootstrapKubeconfig.SetName("kubeaid-w2")
	unmanaged := newByoHost("other-ddddd", "x", func(u *unstructured.Unstructured) { u.SetLabels(nil) })

	c := fakeClientWith(t,
		newByoHost("cp1-aaaaa", "control-plane", nil),
		newByoHost("w1-bbbbb", "workers", nil),
		removedByoHost, byoMachine, machine, bootstrapKubeconfig, unmanaged,
	)
	const thisCluster = "https://10.97.0.250:6443"
	target := Target{Client: c, Namespace: "capi-cluster", APIServer: thisCluster}

	removed, err := RemovedHosts(ctx, target, Inventory{"cp1": "control-plane", "w1": "workers"})
	require.NoError(t, err)
	assert.Equal(t, []RemovedHost{{
		ByoHost: "w2-ccccc", HostName: "w2", Pool: "workers",
		Machine: "byoh-lab-workers-x", Address: "10.97.0.22",
	}}, removed, "a host kubeaid-cli didn't onboard is never touched")

	require.NoError(t, MarkForRemoval(ctx, target, removed))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(machine), machine))
	assert.Equal(t, "true", machine.GetAnnotations()[deleteMachineAnnotation])

	// Replicas unchanged (a spare takes over) : the Machine is deleted directly.
	require.NoError(t, DeleteMachines(ctx, target, removed))
	err = c.Get(ctx, client.ObjectKeyFromObject(machine), machine)
	assert.True(t, client.IgnoreNotFound(err) == nil && err != nil, "the Machine is deleted")
	require.NoError(t, DeleteMachines(ctx, target, removed), "deleting again is fine")

	// Not attached (no machineRef) : released.
	require.NoError(t, providerFor(nil).WaitUntilReleased(ctx, target, removed))

	recreate := func() {
		recreated := removedByoHost.DeepCopy()
		recreated.SetResourceVersion("")
		require.NoError(t, c.Create(ctx, recreated))
	}

	// DHCP gave the address to another host : it's left alone.
	other := map[string]*fakeSession{"10.97.0.22": {hostName: "db1", server: thisCluster}}
	require.NoError(t, providerFor(other).Decommission(ctx, target, removed))
	assert.False(t, other["10.97.0.22"].purged, "another host's agent is never purged")

	// ... or to another cluster's host with the same name.
	recreate()
	otherCluster := map[string]*fakeSession{"10.97.0.22": {hostName: "w2", server: "https://10.98.0.250:6443"}}
	require.NoError(t, providerFor(otherCluster).Decommission(ctx, target, removed))
	assert.False(t, otherCluster["10.97.0.22"].purged, "another cluster's w2 is never purged")

	recreate()
	sessions := map[string]*fakeSession{"10.97.0.22": {hostName: "W2", server: thisCluster}}
	require.NoError(t, providerFor(sessions).Decommission(ctx, target, removed))
	assert.True(t, sessions["10.97.0.22"].purged)
	assert.True(t, sessions["10.97.0.22"].nodeIPCleaned, "the privateAddress kubelet drop-in is removed too")

	byoHosts := &unstructured.UnstructuredList{}
	byoHosts.SetGroupVersionKind(byoHostListGVK)
	require.NoError(t, c.List(ctx, byoHosts))
	names := []string{}
	for _, item := range byoHosts.Items {
		names = append(names, item.GetName())
	}
	assert.ElementsMatch(t, []string{"cp1-aaaaa", "w1-bbbbb", "other-ddddd"}, names)
	err = c.Get(ctx, client.ObjectKeyFromObject(bootstrapKubeconfig), bootstrapKubeconfig)
	assert.True(t, client.IgnoreNotFound(err) == nil && err != nil, "the BootstrapKubeconfig is deleted")
}

func newByoMachine(name, owner string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(byoMachineGVK)
	u.SetNamespace("capi-cluster")
	u.SetName(name)
	if owner != "" {
		u.SetOwnerReferences([]metav1.OwnerReference{{
			APIVersion: machineGVK.GroupVersion().String(), Kind: machineGVK.Kind, Name: owner, UID: types.UID("uid-" + owner),
		}})
	}
	return u
}

// The ByoHost label names the ByoMachine as <namespace>.<name> : the Machine is the ByoMachine's owner.
func TestMachineOf(t *testing.T) {
	ctx := context.Background()
	attached := *newByoHost("w2-ccccc", "workers", attachedTo("capi-cluster.byoh-lab-workers-x", true))

	for name, test := range map[string]struct {
		objects []client.Object
		want    string
	}{
		"owner Machine":            {[]client.Object{newByoMachine("byoh-lab-workers-x", "byoh-lab-workers-y")}, "byoh-lab-workers-y"},
		"ByoMachine without owner": {[]client.Object{newByoMachine("byoh-lab-workers-x", "")}, "byoh-lab-workers-x"},
		"ByoMachine already gone":  {nil, "byoh-lab-workers-x"},
	} {
		t.Run(name, func(t *testing.T) {
			target := Target{Client: fakeClientWith(t, test.objects...), Namespace: "capi-cluster"}
			machine, err := machineOf(ctx, target, attached)
			require.NoError(t, err)
			assert.Equal(t, test.want, machine)
		})
	}

	free := *newByoHost("w3-ddddd", "workers", nil)
	machine, err := machineOf(ctx, Target{Client: fakeClientWith(t), Namespace: "capi-cluster"}, free)
	require.NoError(t, err)
	assert.Empty(t, machine, "a free host runs no Machine")
}

func TestWaitUntilReleasedLetsGoOfDeadHosts(t *testing.T) {
	fastPolling(t)
	withBYOHConfig(t, labCluster())

	removed := []RemovedHost{{ByoHost: "w2-ccccc", HostName: "w2", Address: "10.97.0.22"}}
	byoHost := newByoHost("w2-ccccc", "workers", func(u *unstructured.Unstructured) {
		_ = unstructured.SetNestedField(u.Object, "byoh-lab-workers-x", "status", "machineRef", "name")
	})
	byoMachine := &unstructured.Unstructured{}
	byoMachine.SetGroupVersionKind(byoMachineGVK)
	byoMachine.SetNamespace("capi-cluster")
	byoMachine.SetName("byoh-lab-workers-x")

	dead := &BYOH{dial: func(context.Context, host) (session, error) { return nil, errors.New("no route to host") }}
	alive := providerFor(map[string]*fakeSession{"10.97.0.22": {}})
	shortly := func() context.Context {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	}

	// Cluster API hasn't deleted the ByoMachine yet : wait, even for a dead host.
	target := Target{Client: fakeClientWith(t, byoHost.DeepCopy(), byoMachine), Namespace: "capi-cluster"}
	require.ErrorContains(t, dead.WaitUntilReleased(shortly(), target, removed), "still attached: w2")

	// ByoMachine gone : a live agent is still waited for, a dead host is let go of.
	target = Target{Client: fakeClientWith(t, byoHost.DeepCopy()), Namespace: "capi-cluster"}
	require.ErrorContains(t, alive.WaitUntilReleased(shortly(), target, removed), "still attached: w2")
	require.NoError(t, dead.WaitUntilReleased(context.Background(), target, removed))

	// One failed dial doesn't make a host dead : it may be rebooting, and answer the next time.
	dials := 0
	flaky := &BYOH{dial: func(context.Context, host) (session, error) {
		dials++
		if dials%deadAfterFailedDials == 0 {
			return &fakeSession{}, nil
		}
		return nil, errors.New("no route to host")
	}}
	require.ErrorContains(t, flaky.WaitUntilReleased(shortly(), target, removed), "still attached: w2",
		"a host that answers now and then is waited for")
	assert.Greater(t, dials, deadAfterFailedDials)
}

// A host WaitUntilReleased gave up on as dead is still attached : BYOH never reset it, so its agent
// is left alone, while its objects are removed from the cluster.
func TestDecommissionLeavesUnresetHostsAlone(t *testing.T) {
	withBYOHConfig(t, labCluster())
	ctx := context.Background()

	removed := []RemovedHost{{ByoHost: "w2-ccccc", HostName: "w2", Address: "10.97.0.22"}}
	byoHost := newByoHost("w2-ccccc", "workers", func(u *unstructured.Unstructured) {
		_ = unstructured.SetNestedField(u.Object, "byoh-lab-workers-x", "status", "machineRef", "name")
	})
	c := fakeClientWith(t, byoHost)
	target := Target{Client: c, Namespace: "capi-cluster", APIServer: "https://10.97.0.250:6443"}

	// It came back up just now.
	sessions := map[string]*fakeSession{"10.97.0.22": {hostName: "w2", server: target.APIServer}}
	require.NoError(t, providerFor(sessions).Decommission(ctx, target, removed))
	assert.False(t, sessions["10.97.0.22"].purged, "a host BYOH didn't reset keeps its agent")

	err := c.Get(ctx, client.ObjectKeyFromObject(byoHost), byoHost)
	assert.True(t, client.IgnoreNotFound(err) == nil && err != nil, "its ByoHost is deleted")
}

func TestPoolMoves(t *testing.T) {
	ctx := context.Background()
	inventory := Inventory{"cp1": "control-plane", "w1": "control-plane", "w2": "workers"}

	c := fakeClientWith(t,
		newByoHost("cp1-aaaaa", "control-plane", nil),
		newByoHost("w1-bbbbb", "workers", nil), // A spare, moved to the control plane.
		newByoHost("w2-ccccc", "workers", nil),
	)
	target := Target{Client: c, Namespace: "capi-cluster"}

	moves, err := PoolMoves(ctx, target, inventory)
	require.NoError(t, err)
	assert.Equal(t, []PoolMove{{ByoHost: "w1-bbbbb", HostName: "w1", From: "workers", To: "control-plane"}}, moves)

	unregistered, err := UnregisteredHosts(ctx, target, inventory)
	require.NoError(t, err)
	assert.Empty(t, unregistered, "a moved host isn't onboarded again")

	require.NoError(t, relabelMovedHosts(ctx, target, inventory))
	moved := newByoHost("w1-bbbbb", "", nil)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(moved), moved))
	assert.Equal(t, "control-plane", moved.GetLabels()[constants.BYOHPoolLabel])

	t.Run("refuses a host that runs a node of its old pool", func(t *testing.T) {
		c := fakeClientWith(t, newByoHost("w1-bbbbb", "workers", attachedTo("byoh-lab-workers-x", false)))
		_, err := PoolMoves(ctx, Target{Client: c, Namespace: "capi-cluster"}, inventory)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "w1 (workers -> control-plane)")
	})
}

func TestRegistryURLAndHostNameOf(t *testing.T) {
	assert.Equal(t, "https://quay.io/v2/", registryURL("quay.io/platform9"))
	assert.Equal(t, "https://10.97.0.1:5001/v2/", registryURL("10.97.0.1:5001"))

	inventory := Inventory{"w1": "workers"}
	assert.Equal(t, "w1", hostNameOf("w1", inventory))
	assert.Equal(t, "w2", hostNameOf("w2-abcde", inventory))
	assert.Equal(t, "long-name", hostNameOf("long-name", inventory))
}

// Every shell script kubeaid-cli pipes to a host must at least be valid bash.
func TestScriptsAreValidBash(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}

	scripts := map[string]struct {
		tmpl *template.Template
		data any
	}{
		"upgrade-agent": {upgradeAgentScript, upgradeAgentParams{"quay.io/p9/agent:v1", dpkgLockTimeoutSeconds}},
		"rehome-agent":  {rehomeAgentScript, struct{ Path, BootstrapKubeconfigBase64 string }{"/root/.byoh/x", "YQ=="}},
		"preflight": {preflightScript, preflightParams{
			OSVersion: "24.04", Arch: "amd64", NodeIP: "10.0.0.5", APIServer: "https://10.97.0.1:6550",
			BundleRegistry: "https://quay.io/v2/", ControlPlaneVIP: "10.97.0.250", CheckVIPIsUnused: true,
			AgentService: agentServiceName, NodeWithoutAgentHint: nodeWithoutAgentHint,
		}},
	}
	for name, script := range scripts {
		t.Run(name, func(t *testing.T) {
			var rendered strings.Builder
			require.NoError(t, script.tmpl.Execute(&rendered, script.data))

			path := filepath.Join(t.TempDir(), name+".sh")
			require.NoError(t, os.WriteFile(path, []byte(rendered.String()), 0o600))
			output, err := exec.Command("bash", "-n", path).CombinedOutput() //nolint:gosec // path is this test's own temp file.
			require.NoError(t, err, string(output))
		})
	}
}

func TestNodeRunningOnAnyHost(t *testing.T) {
	withBYOHConfig(t, labCluster())

	// Fresh hosts, or hosts `cluster delete` reset (agent running, no node).
	reset := map[string]*fakeSession{"10.97.0.11": {agentRunning: true}, "10.97.0.21": {}}
	running, err := providerFor(reset).NodeRunningOnAnyHost(context.Background())
	require.NoError(t, err)
	assert.False(t, running)

	rerun := map[string]*fakeSession{"10.97.0.11": {agentRunning: true, runsNode: true}, "10.97.0.21": {}}
	running, err = providerFor(rerun).NodeRunningOnAnyHost(context.Background())
	require.NoError(t, err)
	assert.True(t, running)

	// A host that can't be checked doesn't count as running a node (CheckHosts reports it).
	broken := map[string]*fakeSession{"10.97.0.11": {broken: true}, "10.97.0.21": {}}
	running, err = providerFor(broken).NodeRunningOnAnyHost(context.Background())
	require.NoError(t, err)
	assert.False(t, running)
}

func TestAsk(t *testing.T) {
	yes, err := ask(&fakeSession{runsNode: true}, runsNodeQuery)
	require.NoError(t, err)
	assert.True(t, yes)

	yes, err = ask(&fakeSession{}, runsNodeQuery)
	require.NoError(t, err, "a non-zero exit is an answer")
	assert.False(t, yes)

	_, err = ask(&fakeSession{broken: true}, runsNodeQuery)
	require.Error(t, err, "a broken session isn't a no")
}

// The preflight reports a host running a node without the agent, before anything is installed.
func TestPreflightReportsNodeWithoutAgent(t *testing.T) {
	var script strings.Builder
	require.NoError(t, preflightScript.Execute(&script, preflightParams{
		OSVersion: "24.04", Arch: "amd64", AgentService: agentServiceName, NodeWithoutAgentHint: nodeWithoutAgentHint,
	}))
	assert.Contains(t, script.String(),
		"if [ -e /etc/kubernetes/kubelet.conf ] && ! systemctl is-active --quiet pf9-byohost-agent; then")
	assert.Contains(t, script.String(), "runs a Kubernetes node but not the BYOH agent : it's another cluster's node")
}

// kubeoneConnection answers Exec like kubeone does : a command that exits non-zero comes back with
// its exit status and an error, a broken session with exit status -1 and an error.
type kubeoneConnection struct {
	exitCode int
	err      error
}

func (c kubeoneConnection) Exec(string) (string, string, int, error) {
	return "", "", c.exitCode, c.err
}

func (c kubeoneConnection) POpen(string, io.Reader, io.Writer, io.Writer) (int, error) {
	return c.exitCode, c.err
}

func (c kubeoneConnection) Close() error { return nil }

func TestAskOverKubeoneSSH(t *testing.T) {
	yes, err := ask(&sshSession{connection: kubeoneConnection{}}, runsNodeQuery)
	require.NoError(t, err)
	assert.True(t, yes)

	yes, err = ask(&sshSession{connection: kubeoneConnection{exitCode: 1, err: errors.New("ssh: exec")}}, runsNodeQuery)
	require.NoError(t, err, "kubeone reports a non-zero exit as an error too : it's still an answer")
	assert.False(t, yes)

	_, err = ask(&sshSession{connection: kubeoneConnection{exitCode: -1, err: errors.New("ssh: session broken")}}, runsNodeQuery)
	require.Error(t, err, "a broken session isn't a no")
}
