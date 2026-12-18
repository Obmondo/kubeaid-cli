// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationV1 "k8s.io/api/coordination/v1"
	coreV1 "k8s.io/api/core/v1"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// A node still shows Ready while its kubelet restarts: only a Lease renewed since counts.
func TestNodesReadySince(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, coreV1.AddToScheme(scheme))
	require.NoError(t, coordinationV1.AddToScheme(scheme))

	since := time.Now()
	node := func(ready coreV1.ConditionStatus) *coreV1.Node {
		return &coreV1.Node{
			ObjectMeta: metaV1.ObjectMeta{Name: "home"},
			Status: coreV1.NodeStatus{Conditions: []coreV1.NodeCondition{
				{Type: coreV1.NodeReady, Status: ready},
			}},
		}
	}
	lease := func(renewed time.Time) *coordinationV1.Lease {
		return &coordinationV1.Lease{
			ObjectMeta: metaV1.ObjectMeta{Namespace: coreV1.NamespaceNodeLease, Name: "home"},
			Spec:       coordinationV1.LeaseSpec{RenewTime: &metaV1.MicroTime{Time: renewed}},
		}
	}
	ready := func(objects ...client.Object) bool {
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
		return nodesReadySince(context.Background(), c, since)
	}

	assert.True(t, ready(node(coreV1.ConditionTrue), lease(since.Add(time.Second))))
	assert.False(t, ready(node(coreV1.ConditionTrue), lease(since.Add(-time.Second))), "renewed before: the old kubelet")
	assert.False(t, ready(node(coreV1.ConditionTrue)), "no Lease yet")
	assert.False(t, ready(node(coreV1.ConditionFalse), lease(since.Add(time.Second))), "NotReady")
	assert.False(t, ready(), "no nodes")
}
