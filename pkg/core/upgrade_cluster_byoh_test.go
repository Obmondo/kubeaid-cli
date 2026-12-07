// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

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

	globals.CloudProviderName = constants.CloudProviderBYOH
	assert.Empty(t, nodeGroupSyncResources("demo-workers", "demo-workers"),
		"BYOH's KubeadmConfigTemplate is hash-named : the whole App is synced")

	globals.CloudProviderName = constants.CloudProviderHetzner
	resources := nodeGroupSyncResources("demo-workers", "demo-workers")
	assert.Len(t, resources, 2)
	assert.Equal(t, "KubeadmConfigTemplate", resources[0].Kind)
}
