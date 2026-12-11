// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/argoproj/argo-cd/gitops-engine/pkg/health"
	synccommon "github.com/argoproj/argo-cd/gitops-engine/pkg/sync/common"
	"github.com/argoproj/argo-cd/v3/pkg/apiclient/application"
	argoCDV1Aplha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	coreV1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
)

// When a sync or a wait fails, these details are logged as errors, so they reach the log, the
// terminal and the failure report. The limits keep them short.
const (
	maxListedResources   = 15
	maxWarningEvents     = 10
	failureDetailTimeout = 15 * time.Second
)

// logArgoCDAppFailure logs why the named App didn't get synced: its sync and health status, its
// last sync and the resources in it that failed, its conditions, and its resources that aren't
// synced or healthy. For a sync scoped to some resources, only those are listed.
func (m *ArgoCDAppManager) logArgoCDAppFailure(ctx context.Context,
	name string, scope []*argoCDV1Aplha1.SyncOperationResource,
) {
	// The sync usually failed because ctx ran out, so the lookup gets time of its own.
	lookupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), failureDetailTimeout)
	defer cancel()

	app, err := m.client.Get(lookupCtx, &application.ApplicationQuery{
		Name:         &name,
		Project:      []string{constants.ArgoCDProjectKubeAid},
		AppNamespace: ptr.To(constants.NamespaceArgoCD),
	})
	if err != nil {
		slog.WarnContext(ctx, "Couldn't read the ArgoCD App to say why it didn't get synced",
			slog.String("app", name), logger.Error(err))
		return
	}
	slog.ErrorContext(ctx, describeArgoCDApp(app, scope))
}

func describeArgoCDApp(app *argoCDV1Aplha1.Application, scope []*argoCDV1Aplha1.SyncOperationResource) string {
	var b strings.Builder
	fmt.Fprintf(&b, "ArgoCD App %s: sync %s, health %s\n",
		app.Name, orDash(string(app.Status.Sync.Status)), orDash(string(app.Status.Health.Status)))

	if operation := app.Status.OperationState; operation != nil {
		fmt.Fprintf(&b, "  Last sync: %s: %s\n", operation.Phase, operation.Message)
		if operation.SyncResult != nil {
			var failed []string
			for _, result := range operation.SyncResult.Resources {
				if result.Status == synccommon.ResultCodeSyncFailed ||
					result.HookPhase == synccommon.OperationFailed || result.HookPhase == synccommon.OperationError {
					failed = append(failed, fmt.Sprintf("    %s %s: %s",
						result.Kind, qualifiedName(result.Namespace, result.Name), result.Message))
				}
			}
			writeLimited(&b, "  Failed in the last sync:", failed, maxListedResources)
		}
	}

	for _, condition := range app.Status.Conditions {
		fmt.Fprintf(&b, "  %s: %s\n", condition.Type, condition.Message)
	}

	var notReady []string
	for _, resource := range app.Status.Resources {
		if !inScope(resource, scope) || isSyncedAndHealthy(resource) {
			continue
		}
		line := fmt.Sprintf("    %s %s: %s", resource.Kind, qualifiedName(resource.Namespace, resource.Name), resource.Status)
		if resource.Health != nil {
			line += ", " + string(resource.Health.Status)
			if resource.Health.Message != "" {
				line += ": " + resource.Health.Message
			}
		}
		notReady = append(notReady, line)
	}
	writeLimited(&b, "  Resources not synced or healthy:", notReady, maxListedResources)

	return strings.TrimRight(b.String(), "\n")
}

// isSyncedAndHealthy says whether a resource needs no attention. A resource without a health
// check, or one that's suspended on purpose, like a paused CronJob, counts as healthy.
func isSyncedAndHealthy(resource argoCDV1Aplha1.ResourceStatus) bool {
	if resource.Status != argoCDV1Aplha1.SyncStatusCodeSynced {
		return false
	}
	if resource.Health == nil {
		return true
	}
	switch resource.Health.Status { //nolint:exhaustive // Every other status needs attention.
	case "", health.HealthStatusHealthy, health.HealthStatusSuspended:
		return true
	default:
		return false
	}
}

// inScope says whether a sync scoped to the given resources covers resource. An empty scope
// covers everything.
func inScope(resource argoCDV1Aplha1.ResourceStatus, scope []*argoCDV1Aplha1.SyncOperationResource) bool {
	if len(scope) == 0 {
		return true
	}
	for _, scoped := range scope {
		if scoped.Kind == resource.Kind && scoped.Name == resource.Name &&
			(scoped.Namespace == "" || scoped.Namespace == resource.Namespace) {
			return true
		}
	}
	return false
}

// logCAPIWaitFailure records what Cluster API looked like when a wait gave up, and the recent
// Warning events in its namespace. The terminal already shows the status table, so this goes only
// to the log file and the failure report.
func logCAPIWaitFailure(ctx context.Context, clusterClient client.Client, waitName string, rows []capiStatusRow) {
	var b strings.Builder
	fmt.Fprintf(&b, "Cluster API status when the wait gave up (%s):\n", waitName)
	for _, row := range rows {
		fmt.Fprintf(&b, "  %s  %s  %s\n", row.Resource, row.Phase, row.Status)
	}
	if events := recentWarningEvents(ctx, clusterClient, GetCapiClusterNamespace()); events != "" {
		b.WriteString("Recent Warning events in " + GetCapiClusterNamespace() + ":\n" + events)
	}
	logger.LogFailureDetail(ctx, strings.TrimRight(b.String(), "\n"))
}

// recentWarningEvents lists the latest Warning events in namespace, oldest first. It returns ""
// when there are none or they can't be read.
func recentWarningEvents(ctx context.Context, clusterClient client.Client, namespace string) string {
	lookupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), failureDetailTimeout)
	defer cancel()

	events := &coreV1.EventList{}
	if err := clusterClient.List(lookupCtx, events, client.InNamespace(namespace)); err != nil {
		return ""
	}

	var warnings []*coreV1.Event
	for i := range events.Items {
		if events.Items[i].Type == coreV1.EventTypeWarning {
			warnings = append(warnings, &events.Items[i])
		}
	}
	slices.SortStableFunc(warnings, func(a, b *coreV1.Event) int {
		return cmp.Compare(eventTime(a).UnixNano(), eventTime(b).UnixNano())
	})
	if len(warnings) > maxWarningEvents {
		warnings = warnings[len(warnings)-maxWarningEvents:]
	}

	var b strings.Builder
	for _, event := range warnings {
		fmt.Fprintf(&b, "  %s %s %s: %s: %s%s\n",
			eventTime(event).UTC().Format(time.RFC3339),
			event.InvolvedObject.Kind,
			event.InvolvedObject.Name,
			event.Reason,
			event.Message,
			eventRepeats(event),
		)
	}
	return b.String()
}

func qualifiedName(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return namespace + "/" + name
}

func orDash(text string) string {
	if text == "" {
		return "-"
	}
	return text
}

// writeLimited writes heading and the first limit lines, then how many more there are. It writes
// nothing when there are no lines.
func writeLimited(b *strings.Builder, heading string, lines []string, limit int) {
	if len(lines) == 0 {
		return
	}
	b.WriteString(heading + "\n")
	for i, line := range lines {
		if i == limit {
			fmt.Fprintf(b, "    ... and %d more\n", len(lines)-limit)
			return
		}
		b.WriteString(line + "\n")
	}
}
