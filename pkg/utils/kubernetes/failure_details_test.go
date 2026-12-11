// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/argoproj/argo-cd/gitops-engine/pkg/health"
	synccommon "github.com/argoproj/argo-cd/gitops-engine/pkg/sync/common"
	argoCDV1Aplha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coreV1 "k8s.io/api/core/v1"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func failedArgoCDApp() *argoCDV1Aplha1.Application {
	return &argoCDV1Aplha1.Application{
		ObjectMeta: metaV1.ObjectMeta{Name: "argocd"},
		Status: argoCDV1Aplha1.ApplicationStatus{
			Sync:   argoCDV1Aplha1.SyncStatus{Status: argoCDV1Aplha1.SyncStatusCodeOutOfSync},
			Health: argoCDV1Aplha1.AppHealthStatus{Status: health.HealthStatusDegraded},
			OperationState: &argoCDV1Aplha1.OperationState{
				Phase:   synccommon.OperationFailed,
				Message: "one or more objects failed to apply",
				SyncResult: &argoCDV1Aplha1.SyncOperationResult{Resources: argoCDV1Aplha1.ResourceResults{
					{Kind: "Job", Namespace: "argocd", Name: "migrate", HookPhase: synccommon.OperationFailed, Message: "Job has reached the specified backoff limit"},
					{Kind: "Service", Namespace: "argocd", Name: "argocd-server", Status: synccommon.ResultCodeSynced},
				}},
			},
			Conditions: []argoCDV1Aplha1.ApplicationCondition{
				{Type: "SyncError", Message: "Failed sync attempt"},
			},
			Resources: []argoCDV1Aplha1.ResourceStatus{
				{
					Kind: "Deployment", Namespace: "argocd", Name: "argocd-server",
					Status: argoCDV1Aplha1.SyncStatusCodeSynced,
					Health: &argoCDV1Aplha1.HealthStatus{Status: health.HealthStatusDegraded, Message: "Deployment exceeded its progress deadline"},
				},
				{
					Kind: "ConfigMap", Namespace: "argocd", Name: "argocd-cm",
					Status: argoCDV1Aplha1.SyncStatusCodeSynced,
					Health: &argoCDV1Aplha1.HealthStatus{Status: health.HealthStatusHealthy},
				},
				{
					Kind: "CronJob", Namespace: "argocd", Name: "cleanup",
					Status: argoCDV1Aplha1.SyncStatusCodeSynced,
					Health: &argoCDV1Aplha1.HealthStatus{Status: health.HealthStatusSuspended},
				},
				{Kind: "ClusterRole", Name: "argocd-server", Status: argoCDV1Aplha1.SyncStatusCodeOutOfSync},
			},
		},
	}
}

func TestDescribeArgoCDApp(t *testing.T) {
	assert.Equal(t, `ArgoCD App argocd: sync OutOfSync, health Degraded
  Last sync: Failed: one or more objects failed to apply
  Failed in the last sync:
    Job argocd/migrate: Job has reached the specified backoff limit
  SyncError: Failed sync attempt
  Resources not synced or healthy:
    Deployment argocd/argocd-server: Synced, Degraded: Deployment exceeded its progress deadline
    ClusterRole argocd-server: OutOfSync`, describeArgoCDApp(failedArgoCDApp(), nil),
		"a healthy or suspended resource isn't listed")
}

func TestDescribeArgoCDAppScopedSync(t *testing.T) {
	scope := []*argoCDV1Aplha1.SyncOperationResource{{Kind: "Deployment", Name: "argocd-server"}}

	description := describeArgoCDApp(failedArgoCDApp(), scope)
	assert.Contains(t, description, "Deployment argocd/argocd-server")
	assert.NotContains(t, description, "ClusterRole", "a resource the sync left out isn't listed")
}

func TestDescribeArgoCDAppWithoutStatus(t *testing.T) {
	app := &argoCDV1Aplha1.Application{ObjectMeta: metaV1.ObjectMeta{Name: "cilium"}}
	assert.Equal(t, "ArgoCD App cilium: sync -, health -", describeArgoCDApp(app, nil))
}

func TestRecentWarningEvents(t *testing.T) {
	base := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	event := func(name, eventType string, at time.Time, count int32) client.Object {
		return &coreV1.Event{
			ObjectMeta:     metaV1.ObjectMeta{Name: name, Namespace: "capi-cluster"},
			Type:           eventType,
			Reason:         "FailedCreate",
			Message:        "no capacity in " + name,
			Count:          count,
			LastTimestamp:  metaV1.NewTime(at),
			InvolvedObject: coreV1.ObjectReference{Kind: "Machine", Namespace: "capi-cluster", Name: "cp-0"},
		}
	}

	var objects []client.Object
	for i := range maxWarningEvents + 2 {
		objects = append(objects, event(fmt.Sprintf("warning-%02d", i), coreV1.EventTypeWarning, base.Add(time.Duration(i)*time.Minute), 1))
	}
	objects = append(objects,
		event("repeated", coreV1.EventTypeWarning, base.Add(time.Hour), 4),
		event("normal", coreV1.EventTypeNormal, base.Add(2*time.Hour), 1),
	)
	clusterClient := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(objects...).Build()

	events := recentWarningEvents(context.Background(), clusterClient, "capi-cluster")
	lines := strings.Split(strings.TrimRight(events, "\n"), "\n")

	assert.Len(t, lines, maxWarningEvents, "only the latest are kept")
	assert.Equal(t, "  2026-12-11T10:03:00Z Machine cp-0: FailedCreate: no capacity in warning-03", lines[0], "oldest kept first")
	assert.Equal(t, "  2026-12-11T11:00:00Z Machine cp-0: FailedCreate: no capacity in repeated (4 times)", lines[len(lines)-1])
	assert.NotContains(t, events, "normal", "Normal events are left out")
}

func TestWriteLimited(t *testing.T) {
	var b strings.Builder
	writeLimited(&b, "Lines:", []string{"a", "b", "c"}, 2)
	assert.Equal(t, "Lines:\na\nb\n    ... and 1 more\n", b.String())

	b.Reset()
	writeLimited(&b, "Lines:", nil, 2)
	assert.Empty(t, b.String(), "no heading without lines")
}

// TestSyncArgoCDAppLogsWhyItFailed covers the details syncArgoCDApp logs when an App doesn't get
// synced, and that a failed lookup for them only warns.
func TestSyncArgoCDAppLogsWhyItFailed(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	failed := failedArgoCDApp()
	failed.Name = "my-app"
	argoCDClient := &fakeArgoCDAppClient{
		getResponses: []fakeGetResponse{
			{app: appWithOverallStatus(argoCDV1Aplha1.SyncStatusCodeOutOfSync)},
			{app: failed},
		},
		syncErr: errors.New("permission denied"),
	}

	err := NewArgoCDAppManager(argoCDClient, nil).syncArgoCDApp(context.Background(), "my-app", nil)
	require.Error(t, err)
	assert.Equal(t, "my-app", argoCDClient.getAppNames[len(argoCDClient.getAppNames)-1], "the failed App is looked up")
	assert.Contains(t, logged.String(), "level=ERROR")
	assert.Contains(t, logged.String(), "ArgoCD App my-app: sync OutOfSync, health Degraded")

	logged.Reset()
	argoCDClient = &fakeArgoCDAppClient{
		getResponses: []fakeGetResponse{
			{app: appWithOverallStatus(argoCDV1Aplha1.SyncStatusCodeOutOfSync)},
			{err: errors.New("connection refused")},
		},
		syncErr: errors.New("permission denied"),
	}
	err = NewArgoCDAppManager(argoCDClient, nil).syncArgoCDApp(context.Background(), "my-app", nil)
	require.Error(t, err, "the sync's own error is still returned")
	assert.Contains(t, logged.String(), "level=WARN")
	assert.NotContains(t, logged.String(), "level=ERROR msg=\"ArgoCD App")
}
