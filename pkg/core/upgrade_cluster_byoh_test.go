// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"

	argoCDV1Aplha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
)

func TestNeedsRolloutRestart(t *testing.T) {
	orig := globals.CloudProviderName
	t.Cleanup(func() { globals.CloudProviderName = orig })

	globals.CloudProviderName = constants.CloudProviderBYOH
	assert.False(t, needsRolloutRestart(UpgradeClusterArgs{NewKubernetesVersion: "v1.36.5"}),
		"a BYOH version change already rolls the nodes")
	assert.True(t, needsRolloutRestart(UpgradeClusterArgs{}))

	globals.CloudProviderName = constants.CloudProviderHetzner
	assert.True(t, needsRolloutRestart(UpgradeClusterArgs{NewKubernetesVersion: "v1.36.5"}),
		"other providers keep their behaviour")
}

func TestControlPlaneRolledOut(t *testing.T) {
	kcp := func(desired, replicas, upToDate, ready, available int64) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{
			"spec": map[string]any{"replicas": desired},
			"status": map[string]any{
				"observedGeneration": int64(2), "replicas": replicas, "upToDateReplicas": upToDate,
				"readyReplicas": ready, "availableReplicas": available,
			},
		}}
		u.SetGeneration(2)
		return u
	}

	_, done := kcp(3, 3, 3, 3, 3), true
	_, got := controlPlaneRolledOut(kcp(3, 3, 3, 3, 3))
	assert.Equal(t, done, got)

	// In place (maxSurge 0) : the old node is gone, its replacement isn't created yet.
	_, got = controlPlaneRolledOut(kcp(3, 2, 2, 2, 2))
	assert.False(t, got, "between removing a node and adding its replacement")
	_, got = controlPlaneRolledOut(kcp(3, 3, 3, 2, 2))
	assert.False(t, got, "the replacement isn't ready yet")
	_, got = controlPlaneRolledOut(kcp(3, 3, 2, 3, 3))
	assert.False(t, got, "an old node is left")
}

func TestNodeGroupSyncResources(t *testing.T) {
	orig := globals.CloudProviderName
	t.Cleanup(func() { globals.CloudProviderName = orig })

	for _, provider := range []string{constants.CloudProviderBYOH, constants.CloudProviderHetzner} {
		globals.CloudProviderName = provider
		resources := nodeGroupSyncResources("demo-workers-0a00114a", "demo-workers")
		require.Len(t, resources, 2, "only this node group's objects : node groups upgrade one at a time")
		assert.Equal(t, "KubeadmConfigTemplate", resources[0].Kind)
		assert.Equal(t, "demo-workers-0a00114a", resources[0].Name)
		assert.Equal(t, "MachineDeployment", resources[1].Kind)
	}
}

// The App lists each node group's current hash-named KubeadmConfigTemplate; an old one waiting to
// be pruned, or another group's with a longer name, never matches.
func TestSelectBYOHKubeadmConfigTemplate(t *testing.T) {
	resources := []argoCDV1Aplha1.ResourceStatus{
		{Kind: "KubeadmConfigTemplate", Name: "demo-workers-0a00114a"},
		{Kind: "KubeadmConfigTemplate", Name: "demo-workers-9f8e7d6c", RequiresPruning: true},
		{Kind: "KubeadmConfigTemplate", Name: "demo-workers-gpu-11223344"},
		{Kind: "MachineDeployment", Name: "demo-workers"},
	}
	name, err := selectBYOHKubeadmConfigTemplate(resources, "demo-workers")
	require.NoError(t, err)
	assert.Equal(t, "demo-workers-0a00114a", name)

	name, err = selectBYOHKubeadmConfigTemplate(resources, "demo-workers-gpu")
	require.NoError(t, err)
	assert.Equal(t, "demo-workers-gpu-11223344", name)

	_, err = selectBYOHKubeadmConfigTemplate(resources, "demo-db")
	require.ErrorContains(t, err, "expected one KubeadmConfigTemplate for demo-db")
}

// cluster sync applies everything but the node groups' rolling objects first, then each node group.
func TestSharedCapiClusterResources(t *testing.T) {
	original := config.ParsedGeneralConfig
	t.Cleanup(func() { config.ParsedGeneralConfig = original })
	config.ParsedGeneralConfig = &config.GeneralConfig{Cluster: config.ClusterConfig{Name: "demo"}}
	byohConfig := &config.BYOHConfig{NodeGroups: []config.BYOHNodeGroup{
		{NodeGroup: config.NodeGroup{Name: "workers"}}, {NodeGroup: config.NodeGroup{Name: "gpu"}},
	}}

	shared := sharedCapiClusterResources([]argoCDV1Aplha1.ResourceStatus{
		{Group: "cluster.x-k8s.io", Kind: "Cluster", Name: "demo"},
		{Group: "controlplane.cluster.x-k8s.io", Kind: "KubeadmControlPlane", Name: "demo-control-plane"},
		{Group: "infrastructure.cluster.x-k8s.io", Kind: "ByoMachineTemplate", Name: "demo-workers"},
		{Group: "cluster.x-k8s.io", Kind: "MachineDeployment", Name: "demo-workers"},
		{Group: "cluster.x-k8s.io", Kind: "MachineDeployment", Name: "demo-gpu"},
		{Group: "bootstrap.cluster.x-k8s.io", Kind: "KubeadmConfigTemplate", Name: "demo-workers-0a00114a"},
		{Group: "bootstrap.cluster.x-k8s.io", Kind: "KubeadmConfigTemplate", Name: "demo-gpu-11223344"},
		{Group: "v1", Kind: "ConfigMap", Name: "stale", RequiresPruning: true},
	}, byohConfig)

	var names []string
	for _, resource := range shared {
		names = append(names, resource.Kind+"/"+resource.Name)
	}
	assert.Equal(t, []string{
		"Cluster/demo", "KubeadmControlPlane/demo-control-plane", "ByoMachineTemplate/demo-workers",
	}, names)
}
