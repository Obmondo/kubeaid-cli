// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsV1 "k8s.io/api/apps/v1"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

func TestWaitForArgoCDServer(t *testing.T) {
	orig := argoCDServerPollInterval
	argoCDServerPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { argoCDServerPollInterval = orig })

	scheme := runtime.NewScheme()
	require.NoError(t, appsV1.AddToScheme(scheme))
	deployment := func(available int32) *appsV1.Deployment {
		return &appsV1.Deployment{
			ObjectMeta: metaV1.ObjectMeta{Namespace: constants.NamespaceArgoCD, Name: "argocd-server"},
			Status:     appsV1.DeploymentStatus{AvailableReplicas: available},
		}
	}

	up := fake.NewClientBuilder().WithScheme(scheme).WithObjects(deployment(1)).Build()
	require.NoError(t, WaitForArgoCDServer(context.Background(), up, time.Second))

	down := fake.NewClientBuilder().WithScheme(scheme).WithObjects(deployment(0)).Build()
	require.Error(t, WaitForArgoCDServer(context.Background(), down, 50*time.Millisecond))

	missing := fake.NewClientBuilder().WithScheme(scheme).Build()
	require.Error(t, WaitForArgoCDServer(context.Background(), missing, 50*time.Millisecond))
}
