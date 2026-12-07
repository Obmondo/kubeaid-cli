// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	clusterctlClientLib "sigs.k8s.io/cluster-api/cmd/clusterctl/client"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/failure"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
)

const (
	clusterAPIWebhookTimeout = 10 * time.Minute

	moveRecoveryDoc = "https://github.com/Obmondo/kubeaid-cli/blob/main/docs/operations/clusterctl-move-recovery.md"

	managementLabel = "k3d"
	mainLabel       = "main cluster"
)

var (
	getPivotFn                  = kubernetes.GetPivot
	countMovableObjectsFn       = kubernetes.CountMovableObjects
	waitForClusterAPIWebhooksFn = kubernetes.WaitForClusterAPIWebhooks
	clusterctlMoveFn            = clusterctlMove

	// Ends the run, once the reason is logged.
	exitFn = failure.Exit
)

// A 'clusterctl move' of the main cluster's Cluster API objects.
type move struct {
	// For example "into the main cluster".
	into string

	sourceName string
	targetName string

	fromManagement bool

	inProgress string
	done       string

	// Where Cluster API runs once it's done.
	expected kubernetes.PivotState

	// Added to its failure report.
	note string
}

// The pivot: the main cluster takes over managing itself.
func pivotMove() move {
	return move{
		into:           "into the main cluster",
		sourceName:     "k3d",
		targetName:     "the main cluster",
		fromManagement: true,
		inProgress:     "Pivoting ClusterAPI to main cluster",
		done:           "Pivoted ClusterAPI to main cluster",
		expected:       kubernetes.PivotStatePivoted,
		note:           "",
	}
}

// Back to k3d, whose Cluster API then deletes the main cluster.
func reversePivotMove() move {
	return move{
		into:           "back into k3d",
		sourceName:     "the main cluster",
		targetName:     "k3d",
		fromManagement: false,
		inProgress:     "Moving ClusterAPI back to k3d",
		done:           "Moved ClusterAPI back to k3d",
		expected:       kubernetes.PivotStateNotPivoted,
		note:           clusterName() + " itself wasn't deleted.",
	}
}

// isClusterPivoted says whether the main cluster manages itself. It stops the run when that's not
// settled.
func isClusterPivoted(ctx context.Context) bool {
	return requireSettledPivot(ctx).State == kubernetes.PivotStatePivoted
}

// requireSettledPivot reads where the main cluster's Cluster is. It reports and stops the run when
// a move didn't finish, both clusters manage the main cluster, or it can't tell.
func requireSettledPivot(ctx context.Context) kubernetes.Pivot {
	pivot := getPivotFn(ctx)
	if report := unsettledReport(ctx, pivot, "was moved into the main cluster"); report != "" {
		stop(ctx, report)
	}
	return pivot
}

// The report on a state that stops the run, or "" when it's settled. The can't-tell report says
// "Can't tell whether <cluster> <what>".
func unsettledReport(ctx context.Context, pivot kubernetes.Pivot, what string) string {
	switch pivot.State {
	case kubernetes.PivotStateUnfinished:
		return unfinishedMoveReport(ctx, pivot)

	case kubernetes.PivotStateBothActive:
		return bothActiveReport(ctx, pivot)

	case kubernetes.PivotStateUnknown:
		return cantTellReport(ctx, pivot, what)

	case kubernetes.PivotStatePivoted, kubernetes.PivotStateNotPivoted, kubernetes.PivotStateNotProvisioned:
	}
	return ""
}

// moveClusterAPIObjects runs 'clusterctl move' once, after waiting for the target's Cluster API
// webhooks: clusterctl stops at the first one that doesn't answer, leaving the Cluster paused.
// A failed move is reported, never retried or unpaused: unpausing a side that's missing objects
// lets Cluster API recreate them, a new control plane included.
func moveClusterAPIObjects(ctx context.Context, m move) {
	bar := progress.FromCtx(ctx)
	source, target := m.kubeconfigs(ctx)

	release := bar.InProgress("Waiting for the Cluster API webhooks of " + m.targetName)
	err := waitForClusterAPIWebhooksFn(ctx, target, clusterAPIWebhookTimeout)
	release()
	if err != nil {
		stop(ctx, webhooksNotReadyReport(m, err))
		return
	}

	release = bar.InProgress(m.inProgress)
	err = clusterctlMoveFn(ctx, source, target)
	release()
	if err != nil {
		stop(ctx, moveFailedReport(ctx, m, err))
		return
	}

	// Checked rather than assumed from clusterctl's answer, and reported as this move's outcome.
	pivot := getPivotFn(ctx)
	if report := unsettledReport(ctx, pivot, "was moved "+m.into); report != "" {
		stop(ctx, report+noteLine(m))
		return
	}
	if pivot.State != m.expected {
		stop(ctx, unexpectedMoveOutcomeReport(ctx, m, pivot))
		return
	}

	slog.InfoContext(ctx, "Moved the Cluster API objects "+m.into)
	bar.Substep(m.done)
}

func clusterctlMove(ctx context.Context, fromKubeconfig, toKubeconfig string) error {
	clusterctlClient, err := clusterctlClientLib.New(ctx, "")
	if err != nil {
		return fmt.Errorf("constructing clusterctl client: %w", err)
	}

	return clusterctlClient.Move(ctx, clusterctlClientLib.MoveOptions{
		FromKubeconfig: clusterctlClientLib.Kubeconfig{Path: fromKubeconfig},
		ToKubeconfig:   clusterctlClientLib.Kubeconfig{Path: toKubeconfig},
		Namespace:      kubernetes.GetCapiClusterNamespace(),
	})
}

func (m move) kubeconfigs(ctx context.Context) (source, target string) {
	management, main := kubeconfigPaths(ctx)
	if m.fromManagement {
		return management, main
	}
	return main, management
}

func kubeconfigPaths(ctx context.Context) (management, main string) {
	management, err := kubernetes.GetManagementClusterKubeconfigPath(ctx)
	assert.AssertErrNil(ctx, err, "Failed getting management cluster kubeconfig path")
	return management, constants.OutputPathMainClusterKubeconfig
}

func stop(ctx context.Context, report string) {
	slog.ErrorContext(ctx, report)
	exitFn()
}

// ---- reports ------------------------------------------------------------

func webhooksNotReadyReport(m move, err error) string {
	report := &strings.Builder{}
	fmt.Fprintf(report, "Didn't move %s %s: the Cluster API webhooks of %s aren't answering, so nothing was paused or moved.",
		clusterName(), m.into, m.targetName)
	report.WriteString(reportLine("webhooks", err.Error()))
	fmt.Fprintf(report, "\n  Run `%s` again once the Cluster API providers of %s are running.", rerunCommand(), m.targetName)
	report.WriteString(noteLine(m))
	return report.String()
}

func moveFailedReport(ctx context.Context, m move, moveErr error) string {
	pivot := getPivotFn(ctx)
	managementKubeconfig, mainKubeconfig := kubeconfigPaths(ctx)

	source, target := pivot.Management, pivot.Main
	sourceKubeconfig := managementKubeconfig
	if !m.fromManagement {
		source, target = target, source
		sourceKubeconfig = mainKubeconfig
	}

	var headline, nextSteps string
	switch {
	// Pausing the source is clusterctl's first change.
	case source.IsActive():
		headline = fmt.Sprintf("clusterctl move %s failed before changing anything.", m.into)
		nextSteps = fmt.Sprintf("\n  Fix the cause, then run `%s` again.", rerunCommand())

	case source.IsPaused() && hasNoCluster(target):
		headline = fmt.Sprintf("clusterctl move %s failed, and left %s paused. %s", m.into, clusterName(), pausedSentence())
		nextSteps = fmt.Sprintf("\n  Every object is still in %s. Fix the cause, unpause %s there, then run `%s` again:%s",
			m.sourceName, clusterName(), rerunCommand(), commandLine(patchPausedCommand(sourceKubeconfig, false)))

	case source.HasCluster && target.HasCluster:
		headline = fmt.Sprintf("clusterctl move %s failed partway. %s", m.into, pausedSentence())
		nextSteps = "\n  " + eitherSideIncompleteSentence()

	// The Cluster goes in clusterctl's last batch of deletions, so a few other objects may be left.
	case hasNoCluster(source) && target.IsPaused():
		headline = fmt.Sprintf("clusterctl move %s failed near its end. %s", m.into, pausedSentence())
		nextSteps = everyObjectSteps(ctx, m.fromManagement)

	case hasNoCluster(source) && target.IsActive():
		headline = fmt.Sprintf("clusterctl move %s reported an error, but %s now manages %s.", m.into, m.targetName, clusterName())
		nextSteps = fmt.Sprintf("\n  Run `%s` again to carry on.", rerunCommand())

	default:
		headline = fmt.Sprintf("clusterctl move %s failed, and kubeaid-cli can't tell where the Cluster API objects of %s are now.",
			m.into, clusterName())
		nextSteps = "\n  Don't unpause anything until you've checked both clusters: see " + moveRecoveryDoc
	}

	report := &strings.Builder{}
	report.WriteString(headline)
	report.WriteString(reportLine("clusterctl", moveErr.Error()))
	report.WriteString(sideLines(ctx, pivot, managementKubeconfig, mainKubeconfig))
	report.WriteString(nextSteps + noteLine(m))
	return report.String()
}

func unfinishedMoveReport(ctx context.Context, pivot kubernetes.Pivot) string {
	managementKubeconfig, mainKubeconfig := kubeconfigPaths(ctx)
	management, main := pivot.Management, pivot.Main

	var nextSteps string
	switch {
	case management.IsPaused() && hasNoCluster(main):
		nextSteps = everyObjectSteps(ctx, false)

	case main.IsPaused() && hasNoCluster(management):
		nextSteps = everyObjectSteps(ctx, true)

	case management.HasCluster && main.HasCluster:
		nextSteps = "\n  " + eitherSideIncompleteSentence()

	default:
		nextSteps = "\n  Don't unpause anything until you've checked both clusters: see " + moveRecoveryDoc
	}

	report := &strings.Builder{}
	fmt.Fprintf(report, "%s is paused and nothing manages it: an earlier clusterctl move didn't finish, or someone paused it. "+
		"kubeaid-cli stops here. %s", clusterName(), pausedSentence())
	report.WriteString(sideLines(ctx, pivot, managementKubeconfig, mainKubeconfig))
	report.WriteString(nextSteps)
	report.WriteString("\n  The failed run's log says where clusterctl stopped: " + constants.OutputLogsDirectory)
	return report.String()
}

func bothActiveReport(ctx context.Context, pivot kubernetes.Pivot) string {
	managementKubeconfig, mainKubeconfig := kubeconfigPaths(ctx)

	report := &strings.Builder{}
	fmt.Fprintf(report, "%s is active in both k3d and the main cluster: two Cluster API instances manage the same machines. "+
		"kubeaid-cli stops here.", clusterName())
	report.WriteString(sideLines(ctx, pivot, managementKubeconfig, mainKubeconfig))
	report.WriteString("\n  Pause both now: on a side that's missing objects, Cluster API can recreate them, a new control plane included." +
		commandLine(patchPausedCommand(managementKubeconfig, true)) +
		commandLine(patchPausedCommand(mainKubeconfig, true)))
	report.WriteString("\n  Then unpause only the side that has every object: see " + moveRecoveryDoc)
	return report.String()
}

func cantTellReport(ctx context.Context, pivot kubernetes.Pivot, what string) string {
	managementKubeconfig, mainKubeconfig := kubeconfigPaths(ctx)

	report := &strings.Builder{}
	fmt.Fprintf(report, "Can't tell whether %s %s, so kubeaid-cli stops here.", clusterName(), what)
	report.WriteString(sideLines(ctx, pivot, managementKubeconfig, mainKubeconfig))
	if servesOtherVersion(pivot.Main) || servesOtherVersion(pivot.Management) {
		fmt.Fprintf(report, "\n  Upgrade kubeaid-cli to a release that reads the Cluster API version installed, then run `%s` again.",
			rerunCommand())
	}
	if unreachable(pivot.Main) {
		fmt.Fprintf(report, "\n  If %s is running, make it reachable (VPN, kubeconfig), then run `%s` again.",
			clusterName(), rerunCommand())
	}
	if unreachable(pivot.Management) {
		fmt.Fprintf(report, "\n  If k3d is only stopped, start it, then run `%s` again: see %s",
			rerunCommand(), moveRecoveryDoc+"#a-cluster-doesnt-answer")
	}
	if unreachable(pivot.Main) {
		fmt.Fprintf(report, "\n  If %s is really gone, remove its kubeconfig so that kubeaid-cli treats it as never created, then run `%s` again:",
			clusterName(), rerunCommand())
		report.WriteString(commandLine("rm " + shellQuote(mainKubeconfig)))
	}
	if unreachable(pivot.Management) {
		report.WriteString(k3dDeletedLine(pivot))
	}
	return report.String()
}

// A cluster that doesn't answer, rather than one that answers with a Cluster API kubeaid-cli can't
// read: advice about reaching it, or removing its kubeconfig, is wrong for that one.
func unreachable(side kubernetes.ClusterSide) bool {
	return side.Err != nil && !servesOtherVersion(side)
}

func servesOtherVersion(side kubernetes.ClusterSide) bool {
	return errors.Is(side.Err, kubernetes.ErrClusterAPIVersionNotServed)
}

// Never suggests removing k3d's kubeconfig: with k3d's copy gone, bootstrap would provision the
// cluster anew next to its running machines.
func k3dDeletedLine(pivot kubernetes.Pivot) string {
	if pivot.Main.Err != nil {
		return "\n  If k3d was deleted: see " + moveRecoveryDoc + "#k3d-is-gone"
	}
	// The main cluster answers without the Cluster, so k3d had the only copy.
	return fmt.Sprintf("\n  If k3d was deleted, the Cluster API objects of %s went with it, and nothing manages its machines: see %s",
		clusterName(), moveRecoveryDoc+"#k3d-is-gone")
}

func unexpectedMoveOutcomeReport(ctx context.Context, m move, pivot kubernetes.Pivot) string {
	managementKubeconfig, mainKubeconfig := kubeconfigPaths(ctx)

	report := &strings.Builder{}
	fmt.Fprintf(report, "clusterctl move %s reported success, but %s doesn't manage %s. kubeaid-cli stops here.",
		m.into, m.targetName, clusterName())
	report.WriteString(sideLines(ctx, pivot, managementKubeconfig, mainKubeconfig))
	report.WriteString("\n  See " + moveRecoveryDoc + noteLine(m))
	return report.String()
}

// The move's closing note, such as that cluster delete main didn't get as far as deleting.
func noteLine(m move) string {
	if m.note == "" {
		return ""
	}
	return "\n  " + m.note
}

func sideLines(ctx context.Context, pivot kubernetes.Pivot, managementKubeconfig, mainKubeconfig string) string {
	return reportLine(managementLabel, describeSide(ctx, pivot.Management, managementKubeconfig)) +
		reportLine(mainLabel, describeSide(ctx, pivot.Main, mainKubeconfig))
}

func describeSide(ctx context.Context, side kubernetes.ClusterSide, kubeconfigPath string) string {
	if side.Missing {
		return "no kubeconfig at " + kubeconfigPath
	}
	if servesOtherVersion(side) {
		return kubernetes.ErrClusterAPIVersionNotServed.Error()
	}
	if side.Err != nil {
		return "doesn't answer: " + side.Err.Error()
	}

	objects := ""
	if count, err := countMovableObjectsFn(ctx, kubeconfigPath); err == nil {
		objects = ", " + pluralize(count, "Cluster API object")
	}

	if !side.HasCluster {
		return "no Cluster " + clusterName() + objects
	}
	if side.Paused {
		return "Cluster " + clusterName() + ", paused" + objects
	}
	return "Cluster " + clusterName() + ", active" + objects
}

// The steps once one side has every object. When that's the main cluster, what k3d still holds is
// stale (copies, or a failed pivot's leftovers) and goes first.
func everyObjectSteps(ctx context.Context, inMain bool) string {
	managementKubeconfig, mainKubeconfig := kubeconfigPaths(ctx)
	if !inMain {
		return fmt.Sprintf("\n  Every object is in k3d. Unpause %s there, then run `%s` again:%s",
			clusterName(), rerunCommand(), commandLine(patchPausedCommand(managementKubeconfig, false)))
	}

	unpause := commandLine(patchPausedCommand(mainKubeconfig, false))
	if count, err := countMovableObjectsFn(ctx, managementKubeconfig); err == nil && count == 0 {
		return fmt.Sprintf("\n  Every object is in the main cluster. Unpause %s there, then run `%s` again:%s",
			clusterName(), rerunCommand(), unpause)
	}
	return fmt.Sprintf("\n  Every object is in the main cluster. First remove what k3d still holds: see %s"+
		"\n  Then unpause %s in the main cluster, and run `%s` again:%s",
		moveRecoveryDoc+"#remove-what-k3d-still-holds", clusterName(), rerunCommand(), unpause)
}

// Whether the side answered, without the Cluster.
func hasNoCluster(side kubernetes.ClusterSide) bool {
	return !side.Missing && side.Err == nil && !side.HasCluster
}

func pausedSentence() string {
	return clusterName() + " keeps running, but while it's paused Cluster API won't repair, scale or upgrade it."
}

func eitherSideIncompleteSentence() string {
	return "Either side may be missing objects, and unpausing that side can make Cluster API recreate them, " +
		"a new control plane included. kubeaid-cli won't pick a side: see " + moveRecoveryDoc
}

func patchPausedCommand(kubeconfigPath string, paused bool) string {
	return fmt.Sprintf(`kubectl --kubeconfig %s -n %s patch clusters.cluster.x-k8s.io %s --type merge -p '{"spec":{"paused":%t}}'`,
		shellQuote(kubeconfigPath), kubernetes.GetCapiClusterNamespace(), clusterName(), paused)
}

// Quotes s for a POSIX shell when it needs it, such as a path under macOS's "Application Support".
func shellQuote(s string) string {
	if s != "" && !strings.ContainsFunc(s, needsShellQuoting) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func needsShellQuoting(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return false
	}
	return !strings.ContainsRune("@%+=:,./_-", r)
}

// One "  <label> : <text>" report line, the labels aligned and the text's own lines indented.
func reportLine(label, text string) string {
	const indent = "\n                 "
	return fmt.Sprintf("\n  %-12s : %s", label, strings.ReplaceAll(strings.TrimSpace(text), "\n", indent))
}

func commandLine(command string) string {
	return "\n    " + command
}

func rerunCommand() string {
	if globals.CommandPath == "" {
		return "kubeaid-cli"
	}
	return globals.CommandPath
}

func clusterName() string {
	return config.ParsedGeneralConfig.Cluster.Name
}

func pluralize(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", count, noun)
}
