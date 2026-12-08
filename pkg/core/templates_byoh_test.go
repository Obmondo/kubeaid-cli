// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

func byohTV() TemplateValues {
	installKubernetes := true
	tv := TemplateValues{
		ClusterConfig: config.ClusterConfig{
			Name: "demo", Type: constants.ClusterTypeWorkload, K8sVersion: "v1.35.6",
			APIServer: config.APIServerConfig{ExtraArgs: map[string]string{"audit-log-maxage": "30"}},
		},
		BYOHVersion: constants.BYOHVersion,
		BYOHConfig: &config.BYOHConfig{
			BundleRegistry:    "quay.io/platform9",
			InstallKubernetes: &installKubernetes,
			ControlPlane: config.BYOHControlPlane{
				Endpoint: config.BareMetalControlPlaneEndpoint{Host: "10.97.0.240", Port: 6443},
				Hosts:    []*config.BYOHHost{{Address: "10.97.0.11"}, {Address: "10.97.0.12"}, {Address: "10.97.0.13"}},
			},
			NodeGroups: []config.BYOHNodeGroup{{
				NodeGroup: config.NodeGroup{
					Name:   "workers",
					Labels: map[string]string{"node-role.kubernetes.io/workers": ""},
					Taints: []*config.Taint{{Key: "dedicated", Value: "db", Effect: "NoSchedule"}},
				},
				Hosts: []*config.BYOHHost{{Address: "10.97.0.21"}, {Address: "10.97.0.22"}},
			}},
		},
	}
	tv.KubeaidFork = config.KubeAidForkConfig{URL: "https://example.test/KubeAid.git", Version: "38.1.0"}
	tv.KubeaidConfigFork = config.KubeaidConfigForkConfig{URL: "https://example.test/cfg.git", Directory: "demo"}
	return tv
}

// The capi-cluster values must match KubeAid's capi-cluster chart: provider.byoh, the byoh
// subchart's values, and global.byoh.version for the vendored controller.
func TestCapiClusterValuesBYOH(t *testing.T) {
	out := renderEmbeddedTemplate(t, "templates/argocd-apps/values-capi-cluster.yaml.tmpl", byohTV())

	var values map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(out), &values), out)

	assert.Equal(t, map[string]any{"byoh": true}, values["provider"])
	global, ok := values["global"].(map[string]any)
	require.True(t, ok, out)
	assert.Equal(t, map[string]any{"version": constants.BYOHVersion}, global["byoh"])

	byoh, ok := values["byoh"].(map[string]any)
	require.True(t, ok, out)
	assert.Equal(t, "quay.io/platform9", byoh["bundleRegistry"])
	assert.Equal(t, true, byoh["installKubernetes"])

	controlPlane, ok := byoh["controlPlane"].(map[string]any)
	require.True(t, ok, out)
	assert.Equal(t, map[string]any{"host": "10.97.0.240", "port": float64(6443)}, controlPlane["endpoint"])
	assert.Equal(t, float64(3), controlPlane["replicas"], "one control-plane node per host")
	assert.Equal(t,
		map[string]any{"extraArgs": map[string]any{"audit-log-maxage": "30"}, "extraVolumes": []any{}, "files": []any{}},
		controlPlane["apiServer"],
	)

	assert.Equal(t, []any{map[string]any{
		"name":     "workers",
		"replicas": float64(2),
		"maxSurge": float64(0),
		"labels":   map[string]any{"node-role.kubernetes.io/workers": ""},
		"taints":   []any{map[string]any{"key": "dedicated", "value": "db", "effect": "NoSchedule"}},
	}}, byoh["nodeGroups"], "no spare host : nodes are replaced in place")

	// A spare host : new nodes are added first.
	tv := byohTV()
	one := uint(1)
	tv.BYOHConfig.NodeGroups[0].Replicas = &one
	out = renderEmbeddedTemplate(t, "templates/argocd-apps/values-capi-cluster.yaml.tmpl", tv)
	values = map[string]any{}
	require.NoError(t, yaml.Unmarshal([]byte(out), &values), out)
	byohValues, ok := values["byoh"].(map[string]any)
	require.True(t, ok, out)
	nodeGroupList, ok := byohValues["nodeGroups"].([]any)
	require.True(t, ok, out)
	nodeGroup, ok := nodeGroupList[0].(map[string]any)
	require.True(t, ok, out)
	assert.Equal(t, float64(1), nodeGroup["replicas"])
	assert.Equal(t, float64(1), nodeGroup["maxSurge"])

	t.Run("no node groups renders an empty list", func(t *testing.T) {
		tv := byohTV()
		tv.BYOHConfig.NodeGroups = nil
		out := renderEmbeddedTemplate(t, "templates/argocd-apps/values-capi-cluster.yaml.tmpl", tv)

		var values map[string]any
		require.NoError(t, yaml.Unmarshal([]byte(out), &values), out)
		byoh, ok := values["byoh"].(map[string]any)
		require.True(t, ok, out)
		assert.Equal(t, []any{}, byoh["nodeGroups"])
	})
}

// BYOH has no cloud API, so the operator must not wait for a cloud-credentials Secret.
func TestClusterAPIOperatorValuesBYOHHasNoConfigSecret(t *testing.T) {
	tv := byohTV()
	tv.CAPIClusterNamespace = "capi-cluster"
	out := renderEmbeddedTemplate(t, "templates/argocd-apps/values-cluster-api-operator.yaml.tmpl", tv)

	assert.NotContains(t, out, "configSecret")
}

// replicas leaves spare hosts out of the node counts, and kubelet tuning reaches the chart under
// the keys its kubelet values use.
func TestCapiClusterValuesBYOHReplicasAndKubelet(t *testing.T) {
	tv := byohTV()
	one, maxPods := uint(1), int32(150)
	tv.BYOHConfig.NodeGroups[0].Replicas = &one
	tv.BYOHConfig.Kubelet = &config.BareMetalKubeletConfig{
		MaxPods:        &maxPods,
		SystemReserved: map[string]string{"cpu": "100m"},
		EvictionHard:   map[string]string{"memory.available": "200Mi"},
	}
	out := renderEmbeddedTemplate(t, "templates/argocd-apps/values-capi-cluster.yaml.tmpl", tv)

	var values map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(out), &values), out)
	byoh, ok := values["byoh"].(map[string]any)
	require.True(t, ok, out)

	nodeGroups, ok := byoh["nodeGroups"].([]any)
	require.True(t, ok, out)
	nodeGroup, ok := nodeGroups[0].(map[string]any)
	require.True(t, ok, out)
	assert.Equal(t, float64(1), nodeGroup["replicas"], "the second host is a spare")
	assert.Equal(t, map[string]any{
		"maxPods":        float64(150),
		"systemReserved": map[string]any{"cpu": "100m"},
		"evictionHard":   map[string]any{"memory.available": "200Mi"},
	}, byoh["kubelet"])
}

func TestCheckBYOHControlPlaneSpare(t *testing.T) {
	one := uint(1)
	hosts := func(n int) []*config.BYOHHost {
		list := make([]*config.BYOHHost, n)
		for i := range list {
			list[i] = &config.BYOHHost{}
		}
		return list
	}

	single := &config.BYOHConfig{ControlPlane: config.BYOHControlPlane{Hosts: hosts(1)}}
	err := checkBYOHControlPlaneSpare(single)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "add a spare host")

	withSpare := &config.BYOHConfig{ControlPlane: config.BYOHControlPlane{Hosts: hosts(2), Replicas: &one}}
	require.NoError(t, checkBYOHControlPlaneSpare(withSpare))

	ha := &config.BYOHConfig{ControlPlane: config.BYOHControlPlane{Hosts: hosts(3)}}
	require.NoError(t, checkBYOHControlPlaneSpare(ha), "3 control-plane nodes are replaced in place")
}

func TestBYOHControlPlaneChanged(t *testing.T) {
	base := `global:
  additionalUsers: [{name: alice}]
byoh:
  kubelet: {maxPods: 110}
  controlPlane: {replicas: 1, endpoint: {host: 10.0.0.1}}
  nodeGroups: [{name: workers, replicas: 2}]
`
	scaled := strings.NewReplacer("replicas: 1", "replicas: 3", "replicas: 2", "replicas: 5").Replace(base)
	changed, err := byohControlPlaneChanged([]byte(base), []byte(scaled))
	require.NoError(t, err)
	assert.False(t, changed, "replica counts don't replace control-plane nodes")

	tuned := strings.Replace(base, "maxPods: 110", "maxPods: 150", 1)
	changed, err = byohControlPlaneChanged([]byte(base), []byte(tuned))
	require.NoError(t, err)
	assert.True(t, changed, "kubelet tuning does")

	withUser := strings.Replace(base, "{name: alice}", "{name: alice}, {name: bob}", 1)
	changed, err = byohControlPlaneChanged([]byte(base), []byte(withUser))
	require.NoError(t, err)
	assert.True(t, changed, "the control plane renders global.additionalUsers too")

	changed, err = byohControlPlaneChanged(nil, []byte(base))
	require.NoError(t, err)
	assert.True(t, changed, "no pushed file yet")
}

// Bootstrap stops before waiting on a BYOH controller the KubeAid version doesn't vendor.
func TestCheckKubeAidHasBYOH(t *testing.T) {
	kubeAidDir := t.TempDir()
	err := checkKubeAidHasBYOH(kubeAidDir, "39.0.1")
	require.ErrorContains(t, err, "KubeAid 39.0.1 doesn't have the BYOH controller "+constants.BYOHVersion)

	require.NoError(t, os.MkdirAll(kubeAidBYOHControllerDir(kubeAidDir), 0o750))
	require.NoError(t, checkKubeAidHasBYOH(kubeAidDir, "byoh-lab"))
}
