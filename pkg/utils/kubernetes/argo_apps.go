// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"

	argoCDV1Aplha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ListArgoCDApplications lists ArgoCD Applications in every namespace, read
// through the unstructured client so it needs no port-forward to ArgoCD's API
// server. It returns none, without an error, when ArgoCD isn't installed.
func ListArgoCDApplications(ctx context.Context, kubeClient client.Client) ([]unstructured.Unstructured, error) {
	return listUnstructured(ctx, kubeClient, argoCDV1Aplha1.ApplicationSchemaGroupVersionKind)
}
