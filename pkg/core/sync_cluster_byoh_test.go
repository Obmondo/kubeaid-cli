// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/Obmondo/kubeaid-cli/pkg/cloud/byoh"
	"github.com/Obmondo/kubeaid-cli/pkg/config"
)

func TestMachineDeploymentRolledOut(t *testing.T) {
	md := func(generation, observed, desired, replicas, upToDate, available int64) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{
			"spec": map[string]any{"replicas": desired},
			"status": map[string]any{
				"observedGeneration": observed,
				"replicas":           replicas,
				"upToDateReplicas":   upToDate,
				"availableReplicas":  available,
			},
		}}
		u.SetGeneration(generation)
		return u
	}

	tests := []struct {
		name string
		md   *unstructured.Unstructured
		want bool
	}{
		{"rolled out", md(3, 3, 2, 2, 2, 2), true},
		{"spec not observed yet", md(4, 3, 2, 2, 2, 2), false},
		{"old Machine still there", md(3, 3, 2, 2, 1, 2), false},
		{"replacement not available yet", md(3, 3, 2, 2, 2, 1), false},
		{"scaling down", md(3, 3, 1, 2, 2, 2), false},
		{"scaling up", md(3, 3, 3, 2, 2, 2), false},
		{"scaled to zero", md(3, 3, 0, 0, 0, 0), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, got := machineDeploymentRolledOut(tt.md); got != tt.want {
				t.Errorf("machineDeploymentRolledOut() = %v, want %v", got, tt.want)
			}
		})
	}
}

// A node group taken out of general.yaml : ArgoCD leaves its Cluster-owned objects alone, so sync
// finds its MachineDeployment and deletes it, then its templates, and only those.
func TestRemovedBYOHNodeGroups(t *testing.T) {
	original := config.ParsedGeneralConfig
	t.Cleanup(func() { config.ParsedGeneralConfig = original })
	config.ParsedGeneralConfig = &config.GeneralConfig{Cluster: config.ClusterConfig{Name: "lab"}}
	byohConfig := &config.BYOHConfig{NodeGroups: []config.BYOHNodeGroup{{NodeGroup: config.NodeGroup{Name: "workers"}}}}

	object := func(gvk schema.GroupVersionKind, name, cluster string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		u.SetNamespace("capi-cluster")
		u.SetName(name)
		if cluster != "" {
			u.SetLabels(map[string]string{clusterNameLabel: cluster})
		}
		return u
	}
	c := fake.NewClientBuilder().WithObjects(
		object(machineDeploymentGVK, "lab-workers", "lab"),
		object(machineDeploymentGVK, "lab-gpu", "lab"),
		object(machineDeploymentGVK, "other-gpu", "other"), // Another cluster's.
		object(kubeadmConfigTemplateGVK, "lab-workers-0a00114a", ""),
		object(kubeadmConfigTemplateGVK, "lab-gpu-1b2c3d4e", ""),
		object(kubeadmConfigTemplateGVK, "lab-gpu-5f6a7b8c", ""), // From an earlier kubelet change.
		object(kubeadmConfigTemplateGVK, "lab-gpu-large-1b2c3d4e", ""),
		object(byoMachineTemplateGVK, "lab-gpu", ""),
		object(byoMachineTemplateGVK, "lab-workers", ""),
		object(k8sInstallerConfigTemplateGVK, "lab-gpu", ""),
	).Build()
	target := byoh.Target{Client: c, Namespace: "capi-cluster"}
	ctx := context.Background()

	removed, err := removedBYOHNodeGroups(ctx, target, byohConfig)
	require.NoError(t, err)
	assert.Equal(t, []string{"lab-gpu"}, removed)

	require.NoError(t, deleteBYOHMachineDeployments(ctx, target, removed))
	require.NoError(t, deleteBYOHNodeGroupTemplates(ctx, target, removed))
	require.NoError(t, deleteBYOHNodeGroupTemplates(ctx, target, removed), "deleting again is fine")

	exists := func(gvk schema.GroupVersionKind, name string) bool {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		return c.Get(ctx, client.ObjectKey{Namespace: "capi-cluster", Name: name}, u) == nil
	}
	assert.False(t, exists(machineDeploymentGVK, "lab-gpu"))
	assert.False(t, exists(kubeadmConfigTemplateGVK, "lab-gpu-1b2c3d4e"))
	assert.False(t, exists(kubeadmConfigTemplateGVK, "lab-gpu-5f6a7b8c"))
	assert.False(t, exists(byoMachineTemplateGVK, "lab-gpu"))
	assert.False(t, exists(k8sInstallerConfigTemplateGVK, "lab-gpu"))

	assert.True(t, exists(machineDeploymentGVK, "lab-workers"))
	assert.True(t, exists(machineDeploymentGVK, "other-gpu"))
	assert.True(t, exists(kubeadmConfigTemplateGVK, "lab-workers-0a00114a"))
	assert.True(t, exists(kubeadmConfigTemplateGVK, "lab-gpu-large-1b2c3d4e"), "another group's template")
	assert.True(t, exists(byoMachineTemplateGVK, "lab-workers"))
}

// Right after a template change, Cluster API's status still reads "rolled out" : the wait also
// needs every MachineSet with Machines to run the current template.
func TestMachineSetsCurrent(t *testing.T) {
	template := func(version, bootstrap string) map[string]any {
		return map[string]any{"template": map[string]any{"spec": map[string]any{
			"version":           version,
			"bootstrap":         map[string]any{"configRef": map[string]any{"name": bootstrap}},
			"infrastructureRef": map[string]any{"name": "lab-gpu"},
		}}}
	}
	machineSet := func(name, version, bootstrap string, specReplicas, statusReplicas int64) *unstructured.Unstructured {
		spec := template(version, bootstrap)
		spec["replicas"] = specReplicas
		u := &unstructured.Unstructured{Object: map[string]any{
			"spec": spec, "status": map[string]any{"replicas": statusReplicas},
		}}
		u.SetGroupVersionKind(machineDeploymentGVK.GroupVersion().WithKind("MachineSet"))
		u.SetNamespace("capi-cluster")
		u.SetName(name)
		u.SetLabels(map[string]string{machineDeploymentNameLabel: "lab-gpu"})
		return u
	}
	machineDeployment := &unstructured.Unstructured{Object: map[string]any{"spec": template("v1.36.5", "lab-gpu-bbbbbbbb")}}
	machineDeployment.SetName("lab-gpu")

	for name, test := range map[string]struct {
		machineSets []client.Object
		current     bool
	}{
		"only the old MachineSet : the rollout hasn't started": {
			[]client.Object{machineSet("old", "v1.35.6", "lab-gpu-aaaaaaaa", 1, 1)}, false,
		},
		"the old one is scaled down but still has a Machine": {
			[]client.Object{
				machineSet("old", "v1.35.6", "lab-gpu-aaaaaaaa", 0, 1),
				machineSet("new", "v1.36.5", "lab-gpu-bbbbbbbb", 1, 1),
			}, false,
		},
		"a kubelet change : same version, new bootstrap template": {
			[]client.Object{machineSet("old", "v1.36.5", "lab-gpu-aaaaaaaa", 1, 1)}, false,
		},
		"rolled out : the old MachineSet is empty": {
			[]client.Object{
				machineSet("old", "v1.35.6", "lab-gpu-aaaaaaaa", 0, 0),
				machineSet("new", "v1.36.5", "lab-gpu-bbbbbbbb", 1, 1),
			}, true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			target := byoh.Target{Client: fake.NewClientBuilder().WithObjects(test.machineSets...).Build(), Namespace: "capi-cluster"}
			_, current := machineSetsCurrent(context.Background(), target, machineDeployment)
			assert.Equal(t, test.current, current)
		})
	}
}
