// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	appsV1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

var argoCDServerPollInterval = 10 * time.Second

// WaitForArgoCDServer waits until the argocd-server Deployment has an available replica, so a
// port-forward to it can succeed. Creating an ArgoCD client while no argocd-server Pod runs exits
// the process (the ArgoCD client library is fatal there), which happens while the nodes running
// ArgoCD are being replaced.
func WaitForArgoCDServer(ctx context.Context, clusterClient client.Client, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		deployment := &appsV1.Deployment{}
		err := clusterClient.Get(ctx,
			client.ObjectKey{Namespace: constants.NamespaceArgoCD, Name: "argocd-server"}, deployment)
		if err == nil && deployment.Status.AvailableReplicas > 0 {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("argocd-server not available after %s: %w", timeout, err)
			}
			return fmt.Errorf("argocd-server not available after %s", timeout)
		}
		slog.InfoContext(ctx, "Waiting for argocd-server to be available")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(argoCDServerPollInterval):
		}
	}
}
