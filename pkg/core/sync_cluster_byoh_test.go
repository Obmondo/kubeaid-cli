// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
