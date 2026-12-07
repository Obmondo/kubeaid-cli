// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/syself/cluster-api-provider-hetzner/api/v1beta1"
	"golang.org/x/term"
	k8sAPIErrors "k8s.io/apimachinery/pkg/api/errors"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	clusterAPIV1Beta1 "sigs.k8s.io/cluster-api/api/core/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/cloud/hetzner"
	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes/k3d"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
)

// DeleteClusterArgs are the delete commands' flags.
type DeleteClusterArgs struct {
	// The k3d cluster's name, from --management-cluster-name.
	ManagementClusterName string

	// Delete without asking, from --yes.
	Yes bool
}

var (
	k3dClusterExistsFn = k3d.K3DClusterExists
	deleteK3DClusterFn = k3d.DeleteK3DCluster
	listClustersFn     = kubernetes.ListClusters
	readClusterSideFn  = kubernetes.ReadClusterSide
)

// DeleteCluster deletes the main cluster through Cluster API in k3d, which deletes the machines and
// infrastructure it created. After the pivot, Cluster API is moved back into k3d first. It asks
// before deleting anything, then offers to delete what's left: the main cluster's kubeconfig, and
// k3d.
func DeleteCluster(ctx context.Context, args DeleteClusterArgs) {
	deleteCluster(ctx, args, newConsent(args.Yes))
}

func deleteCluster(ctx context.Context, args DeleteClusterArgs, c consent) {
	bar := progress.New("Deleting cluster")
	defer bar.Finish()
	ctx = progress.WithBar(ctx, bar)

	k3dName := k3dNameToDelete(ctx, args)
	if !kubernetes.UsingClusterAPI() {
		stop(ctx, notClusterAPIReport(k3dName))
		return
	}

	pivot := requireSettledPivot(ctx)
	if pivot.State == kubernetes.PivotStateNotProvisioned {
		stop(ctx, nothingToDeleteReport(ctx, pivot))
		return
	}

	if pivot.Management.Missing || pivot.Management.Err != nil {
		stop(ctx, managementClusterNeededReport(ctx, pivot, k3dName))
		return
	}

	if agreed, reason := c.confirm(ctx, deleteClusterPrompt(pivot, k3dName)); !agreed {
		stop(ctx, "Didn't delete "+clusterName()+withReason(reason)+". Nothing was deleted.")
		return
	}

	if pivot.State == kubernetes.PivotStatePivoted {
		bar.Describe("Moving Cluster API back to k3d")
		moveClusterAPIObjects(ctx, reversePivotMove())
	}

	// BYOH : after clusterctl move, the agents talk to the main cluster, which is about to go. Point
	// them back at the management cluster, so BYOH can reset each host as it releases it. Hosts
	// already pointing there are skipped, so this also covers clusters that were never moved.
	if provider := byohProvider(); provider != nil {
		bar.Describe("Pointing the BYOH agents back at k3d")
		rehomeBYOHHosts(ctx, provider, byohManagementTarget(ctx), "management cluster")
	}

	bar.Describe("Deleting " + clusterName())
	deleteMainCluster(ctx)
	bar.Substep("Deleted " + clusterName())

	bar.Describe("Cleaning up")
	notes := offerToDeleteFiles(ctx, c,
		clusterName()+" is deleted, so its kubeconfig isn't needed any more.",
		constants.OutputPathMainClusterKubeconfig,
	)
	notes = append(notes, cleanUpK3D(ctx, c, k3dName)...)

	bar.Finish()
	printDeleteNotes("Deleted "+clusterName(), notes)
}

// DeleteManagementCluster deletes the k3d management cluster after asking, then offers to delete
// the files only it used. It never deletes k3d while k3d still has a Cluster.
func DeleteManagementCluster(ctx context.Context, args DeleteClusterArgs) {
	deleteManagementCluster(ctx, args, newConsent(args.Yes))
}

func deleteManagementCluster(ctx context.Context, args DeleteClusterArgs, c consent) {
	bar := progress.New("Deleting management cluster")
	defer bar.Finish()
	ctx = progress.WithBar(ctx, bar)

	k3dName := k3dNameToDelete(ctx, args)
	deletion := deleteK3DIfAgreed(ctx, c, k3dName)
	if !deletion.gone() {
		stop(ctx, keptK3DReport(k3dName, deletion))
		return
	}

	title := "Deleted k3d " + k3dName
	if deletion.outcome == k3dAbsent {
		title = "No k3d cluster " + k3dName + " to delete"
		bar.Substep(title)
	}

	// The main cluster's kubeconfig first: once the operator says the main cluster is deleted, k3d's
	// files guard nothing.
	notes := offerToDeleteUnreachableMainKubeconfig(ctx, c)
	notes = append(notes, offerToDeleteK3DFiles(ctx, c, k3dName, deletion)...)

	bar.Finish()
	printDeleteNotes(title, notes)
}

// The k3d cluster the delete commands work on: the one created for this cluster, as its k3d config
// names it. This cluster's kubeconfigs point at that one, so with --management-cluster-name naming
// another, kubeaid-cli would check one k3d and delete another: it stops instead.
func k3dNameToDelete(ctx context.Context, args DeleteClusterArgs) string {
	configured, err := k3d.ConfiguredClusterName(constants.OutputPathManagementClusterK3DConfig)
	if err != nil {
		stop(ctx, "Can't tell which k3d cluster was created for "+clusterName()+": "+err.Error()+". Nothing was deleted.")
		return ""
	}
	if configured == "" {
		return resolveManagementClusterName(args.ManagementClusterName)
	}

	if args.ManagementClusterName != "" && args.ManagementClusterName != configured {
		stop(ctx, fmt.Sprintf("--%s says k3d %s, but %s was created with k3d %s, and its kubeconfigs point at that one. "+
			"Run `%s` without --%s. Nothing was deleted.",
			constants.FlagNameManagementClusterName, args.ManagementClusterName, clusterName(), configured,
			rerunCommand(), constants.FlagNameManagementClusterName))
		return ""
	}
	return configured
}

// Deletes the Cluster in k3d, whose Cluster API then deletes the main cluster's machines and
// infrastructure, and waits until it's gone.
func deleteMainCluster(ctx context.Context) {
	bar := progress.FromCtx(ctx)

	managementKubeconfig, _ := kubeconfigPaths(ctx)
	managementClusterClient, err := kubernetes.CreateKubernetesClient(ctx, managementKubeconfig)
	assert.AssertErrNil(ctx, err, "Failed constructing Kubernetes cluster client")

	// When using HCloud, disable deletion protection on critical resources before CAPH
	// attempts to delete them. Without this, CAPH receives 403 errors and teardown hangs.
	if globals.CloudProviderName == constants.CloudProviderHetzner && config.UsingHCloud() {
		hetznerCloudProvider, ok := globals.CloudProvider.(*hetzner.Hetzner)
		assert.Assert(ctx, ok, "Failed type-casting globals.CloudProvider to *hetzner.Hetzner")

		err := hetznerCloudProvider.DisableDeletionProtection(ctx)
		assert.AssertErrNil(ctx, err, "Failed disabling deletion protection on HCloud resources")
	}

	cluster := &clusterAPIV1Beta1.Cluster{
		ObjectMeta: v1.ObjectMeta{
			Name:      clusterName(),
			Namespace: kubernetes.GetCapiClusterNamespace(),
		},
	}

	// Delete the Cluster resource from the management cluster.
	// This will cause the actual provisioned cluster to be deleted.
	clusterDeletionTimeout := 10 * time.Minute.Milliseconds() // (10 minutes)
	err = managementClusterClient.Delete(ctx, cluster, &client.DeleteOptions{
		GracePeriodSeconds: &clusterDeletionTimeout,
	})
	assert.AssertErrNil(ctx, err, "Failed deleting cluster")

	// Wait for the infrastructure to be destroyed.
	release := bar.InProgress("Waiting for Cluster API to delete the machines and infrastructure of " + clusterName())
	err = wait.PollUntilContextCancel(ctx, 2*time.Minute, false,
		func(ctx context.Context) (bool, error) {
			slog.InfoContext(ctx, "Waiting for cluster infrastructure to be destroyed")

			err := managementClusterClient.Get(ctx,
				types.NamespacedName{
					Name:      cluster.Name,
					Namespace: cluster.Namespace,
				},
				cluster,
			)
			isInfrastructureDeleted := k8sAPIErrors.IsNotFound(err)
			return isInfrastructureDeleted, nil
		},
	)
	release()
	assert.AssertErrNil(ctx, err, "Failed waiting for the cluster infrastructure to be destroyed")

	// In case of Hetzner bare-metal, the HetznerBareMetalHosts aren't deleted.
	// So, we need to delete them explicitly.
	// TODO : Limit the list scope to only those objects which have the following label :
	//
	//                    cluster.x-k8s.io/cluster-name: <cluster-name>
	if config.ParsedGeneralConfig.Cloud.Hetzner != nil {
		err = managementClusterClient.DeleteAllOf(ctx, &v1beta1.HetznerBareMetalHost{},
			client.InNamespace(kubernetes.GetCapiClusterNamespace()),
		)
		assert.AssertErrNil(ctx, err, "Failed deleting HetznerBareMetalHosts")

		slog.InfoContext(ctx, "Deleted HetznerBareMetalHosts")
	}

	// BYOH resets every host (kubeadm reset, Kubernetes packages removed) as it releases it, but
	// leaves the agent installed and registered, so the hosts can be reused. The reset runs on the
	// hosts after Cluster API counts the Machines as deleted : wait for it while the management
	// cluster is still up, since deleting k3d next would leave a host that hasn't finished with its
	// node, and onboarding would refuse that host next time.
	if provider := byohProvider(); provider != nil {
		release := bar.InProgress("Waiting for the BYOH hosts to be reset")
		err := provider.WaitUntilHostsReset(ctx)
		release()
		assert.AssertErrNil(ctx, err, "The BYOH hosts weren't reset")
		bar.Substep("BYOH hosts reset")

		slog.InfoContext(ctx,
			"The BYOH hosts were reset and are back in their pools, with the agent still running. "+
				"To take a host out for good, run `dpkg --purge pf9-byohost-agent` on it and delete its "+
				"ByoHost and kubeaid-<hostname> BootstrapKubeconfig from the management cluster",
		)
	}

	slog.InfoContext(ctx, "Deleted cluster successfully")
}

// What became of k3d. The zero value keeps it.
type k3dOutcome int

const (
	// Kept: the operator didn't agree, or it couldn't be checked.
	k3dKept k3dOutcome = iota

	// Kept: it still has a Cluster, whose Cluster API objects would go with it.
	k3dHasClusters

	// Deleting it failed, maybe partway.
	k3dDeleteFailed

	// There was no k3d to delete.
	k3dAbsent

	k3dDeleted
)

type k3dDeletion struct {
	outcome k3dOutcome

	// Why k3d is still there, or how deleting it failed. Empty when the operator answered no.
	reason string
}

func (d k3dDeletion) gone() bool {
	return d.outcome == k3dAbsent || d.outcome == k3dDeleted
}

// Deletes k3d, if the operator agrees. A k3d that still has a Cluster is kept: its Cluster API
// objects would go with it.
func deleteK3DIfAgreed(ctx context.Context, c consent, k3dName string) k3dDeletion {
	exists, err := k3dClusterExistsFn(ctx, k3dName)
	if err != nil {
		return k3dDeletion{outcome: k3dKept, reason: "couldn't check whether it exists: " + err.Error()}
	}
	if !exists {
		return k3dDeletion{outcome: k3dAbsent, reason: ""}
	}

	managementKubeconfig, _ := kubeconfigPaths(ctx)
	clusters, err := listClustersFn(ctx, managementKubeconfig)
	if err != nil {
		return k3dDeletion{outcome: k3dKept, reason: "couldn't check that it manages no cluster: " + err.Error()}
	}
	if len(clusters) > 0 {
		return k3dDeletion{
			outcome: k3dHasClusters,
			reason:  "it still has the Cluster API objects of " + strings.Join(clusters, ", ") + ", and they'd go with it",
		}
	}

	description := fmt.Sprintf("k3d %s manages no cluster.", k3dName)
	if globals.CloudProviderName == constants.CloudProviderLocal {
		description = fmt.Sprintf("For the local provider, k3d %s is %s itself.", k3dName, clusterName())
	}
	agreed, reason := c.confirm(ctx, deletionPrompt{
		title:       "Delete the k3d management cluster",
		description: description,
		question:    fmt.Sprintf("Delete k3d %s?", k3dName),
		affirmative: "Yes, delete it",
	})
	if !agreed {
		return k3dDeletion{outcome: k3dKept, reason: reason}
	}

	release := progress.FromCtx(ctx).InProgress("Deleting k3d " + k3dName)
	err = deleteK3DClusterFn(ctx, k3dName)
	release()
	if err != nil {
		return k3dDeletion{outcome: k3dDeleteFailed, reason: err.Error()}
	}

	progress.FromCtx(ctx).Substep("Deleted k3d " + k3dName)
	return k3dDeletion{outcome: k3dDeleted, reason: ""}
}

// Deletes k3d, if the operator agrees, then offers to delete the files only it used: with the main
// cluster deleted, nothing needs them. It returns notes on what it kept.
func cleanUpK3D(ctx context.Context, c consent, k3dName string) []string {
	deletion := deleteK3DIfAgreed(ctx, c, k3dName)
	if !deletion.gone() {
		return []string{keptK3DNote(k3dName, deletion)}
	}
	return offerToDeleteFiles(ctx, c, k3dGoneWhy(k3dName), k3dFilePaths()...)
}

// Names `cluster delete management` only when it would delete k3d: it keeps a k3d that still has a
// Cluster too.
func keptK3DNote(k3dName string, deletion k3dDeletion) string {
	if deletion.outcome == k3dDeleteFailed {
		failed, partly := k3dDeleteFailedSentences(k3dName, deletion)
		return failed + "\n" + partly
	}

	note := "Kept k3d " + k3dName + withReason(deletion.reason) + "."
	if deletion.outcome == k3dHasClusters {
		return note
	}
	return note + " `" + deleteManagementCommand(k3dName) + "` deletes it."
}

func keptK3DReport(k3dName string, deletion k3dDeletion) string {
	if deletion.outcome == k3dDeleteFailed {
		failed, partly := k3dDeleteFailedSentences(k3dName, deletion)
		return failed + "\n  " + partly
	}
	return "Didn't delete k3d " + k3dName + withReason(deletion.reason) + ". Nothing was deleted."
}

// k3d logs which of its containers, network and volumes it couldn't delete.
func k3dDeleteFailedSentences(k3dName string, deletion k3dDeletion) (failed, partly string) {
	return "Deleting k3d " + k3dName + " failed" + withReason(deletion.reason) + ".",
		"Part of it may be deleted already: the log in " + constants.OutputLogsDirectory + " says what's left."
}

// The files only k3d uses.
func k3dFilePaths() []string {
	return []string{
		constants.OutputPathManagementClusterHostKubeconfig,
		constants.OutputPathManagementClusterContainerKubeconfig,
		constants.OutputPathManagementClusterK3DConfig,
	}
}

func k3dGoneWhy(k3dName string) string {
	return "k3d " + k3dName + " is gone, so its kubeconfigs and config aren't needed any more."
}

// Offers to delete the files only k3d used, once it's gone. Those of a k3d that was gone already
// are kept while the main cluster may not have the Cluster: k3d may then have had the only copy of
// its Cluster API objects, and its files are what makes kubeaid-cli stop rather than provision the
// cluster anew next to its machines.
func offerToDeleteK3DFiles(ctx context.Context, c consent, k3dName string, deletion k3dDeletion) []string {
	paths := existingPaths(k3dFilePaths()...)
	if len(paths) == 0 {
		return nil
	}
	if reason := k3dFilesStillNeeded(ctx, deletion); reason != "" {
		return []string{keptK3DFilesNote(k3dName, reason)}
	}
	return offerToDeleteFiles(ctx, c, k3dGoneWhy(k3dName), paths...)
}

// Why the files of a k3d that's gone still matter, or "" when they don't. Those of a k3d this run
// deleted don't: it had no Cluster.
func k3dFilesStillNeeded(ctx context.Context, deletion k3dDeletion) string {
	if deletion.outcome != k3dAbsent {
		return ""
	}

	main := readClusterSideFn(ctx, constants.OutputPathMainClusterKubeconfig)
	if main.Missing || main.HasCluster {
		return ""
	}
	if main.Err != nil {
		return "kubeaid-cli can't tell whether the main cluster has the Cluster " + clusterName() +
			", so k3d may have had the only copy of its Cluster API objects"
	}
	return "the main cluster doesn't have the Cluster " + clusterName() + ", so k3d had its Cluster API objects"
}

// Never says how to delete them.
func keptK3DFilesNote(k3dName, reason string) string {
	return "Kept the kubeconfigs and config of k3d " + k3dName + ", which is gone:" +
		"\n" + reason + "." +
		"\nWhile they're here, kubeaid-cli stops rather than create " + clusterName() + " anew next to its machines:" +
		"\nsee " + moveRecoveryDoc + "#k3d-is-gone"
}

// The main cluster's kubeconfig isn't needed once the main cluster is deleted. A main cluster that
// doesn't answer may only be unreachable, and its kubeconfig the only way in, so --yes never
// deletes it: only an operator who answers yes does.
func offerToDeleteUnreachableMainKubeconfig(ctx context.Context, c consent) []string {
	mainKubeconfig := constants.OutputPathMainClusterKubeconfig
	main := readClusterSideFn(ctx, mainKubeconfig)
	if !unreachable(main) {
		return nil
	}

	if c.yes || !c.terminal {
		return []string{"Kept the main cluster's kubeconfig: the main cluster doesn't answer, which may only be a network problem." +
			"\nIf " + clusterName() + " was deleted:" + rmLines(mainKubeconfig)}
	}

	// Without --yes, so the operator is asked.
	return offerToDeleteFiles(ctx, c,
		fmt.Sprintf("The main cluster doesn't answer: %v\n\n"+
			"If %s was deleted, its kubeconfig isn't needed any more. If it's only unreachable (VPN, network), "+
			"keep it: it may be the only way into the cluster.",
			main.Err, clusterName()),
		mainKubeconfig,
	)
}

// Offers to delete the files of paths that exist, saying why they're no longer needed. It returns
// notes on the files it kept.
func offerToDeleteFiles(ctx context.Context, c consent, why string, paths ...string) []string {
	existing := existingPaths(paths...)
	if len(existing) == 0 {
		return nil
	}

	question := "Delete this file?"
	if len(existing) > 1 {
		question = "Delete these files?"
	}
	agreed, reason := c.confirm(ctx, deletionPrompt{
		title:       "Delete files no longer needed",
		description: why + "\n\n  " + strings.Join(existing, "\n  "),
		question:    question,
		affirmative: "Yes, delete",
	})
	if !agreed {
		return []string{keptFilesNote(existing, reason)}
	}

	notes := []string{}
	for _, path := range existing {
		if err := os.Remove(path); err != nil {
			notes = append(notes, fmt.Sprintf("Couldn't delete %s: %v", path, err))
			continue
		}
		progress.FromCtx(ctx).Substep("Deleted " + path)
	}
	return notes
}

func existingPaths(paths ...string) []string {
	existing := []string{}
	for _, path := range paths {
		if _, err := os.Stat(path); err == nil {
			existing = append(existing, path)
		}
	}
	return existing
}

// One rm per line, so the notes box stays narrow.
func keptFilesNote(paths []string, reason string) string {
	them := "it"
	if len(paths) > 1 {
		them = "them"
	}
	return "Kept " + pluralize(len(paths), "file") + withReason(reason) + ". To delete " + them + ":" + rmLines(paths...)
}

func rmLines(paths ...string) string {
	lines := ""
	for _, path := range paths {
		lines += commandLine("rm " + shellQuote(path))
	}
	return lines
}

// How the operator agrees to a deletion: --yes up front, or an answer on the terminal.
type consent struct {
	// From --yes.
	yes bool

	// There's a terminal to ask on.
	terminal bool

	// Asks the question. Tests answer it.
	ask func(deletionPrompt) (bool, error)

	// Ends the run when the operator presses Ctrl+C at a question.
	cancel func()
}

func newConsent(yes bool) consent {
	return consent{
		yes:      yes,
		terminal: term.IsTerminal(int(os.Stdin.Fd())),
		ask:      askToDelete,
		cancel:   exitCancelled,
	}
}

// Whether the operator agrees to a deletion, and if not why, unless they just answered no. Without
// a terminal to ask on, and without --yes, nothing is deleted.
func (c consent) confirm(ctx context.Context, prompt deletionPrompt) (agreed bool, reason string) {
	if c.yes {
		return true, ""
	}
	if !c.terminal {
		return false, "there's no terminal to ask on, and --yes wasn't set"
	}

	bar := progress.FromCtx(ctx)
	bar.Pause()
	defer bar.Resume()

	agreed, err := c.ask(prompt)
	if errors.Is(err, huh.ErrUserAborted) {
		c.cancel()
		return false, "cancelled"
	}
	if err != nil {
		return false, "couldn't ask: " + err.Error()
	}
	return agreed, ""
}

// Cancelling isn't a failure: 130, as for the config prompts.
func exitCancelled() {
	fmt.Fprintln(os.Stderr, "  Cancelled.")
	os.Exit(130)
}

// A yes/no question before deleting something.
type deletionPrompt struct {
	title       string
	description string
	question    string
	affirmative string
}

// Defaults to no.
func askToDelete(prompt deletionPrompt) (bool, error) {
	agreed := false
	err := huh.NewForm(
		huh.NewGroup(
			huh.NewNote().
				Title(prompt.title).
				Description(prompt.description),
			huh.NewConfirm().
				Title(prompt.question).
				Affirmative(prompt.affirmative).
				Negative("No, keep it").
				Value(&agreed),
		),
	).Run()
	return agreed, err
}

func deleteClusterPrompt(pivot kubernetes.Pivot, k3dName string) deletionPrompt {
	description := fmt.Sprintf("Cluster : %s (%s)\n\n", clusterName(), globals.CloudProviderName) +
		"Cluster API deletes its machines and the infrastructure it created for it. This can't be undone."
	if pivot.State == kubernetes.PivotStatePivoted {
		description += fmt.Sprintf("\n\nCluster API is first moved from %s back into k3d %s, which then deletes it.",
			clusterName(), k3dName)
	}

	return deletionPrompt{
		title:       "Delete cluster",
		description: description,
		question:    fmt.Sprintf("Delete cluster %s?", clusterName()),
		affirmative: "Yes, delete it",
	}
}

func printDeleteNotes(title string, notes []string) {
	if len(notes) == 0 {
		return
	}

	lines := []string{""}
	for _, note := range notes {
		for _, line := range strings.Split(note, "\n") {
			lines = append(lines, "  "+line)
		}
		lines = append(lines, "")
	}
	ui.PrintNextStepsBox(title, lines)
}

func notClusterAPIReport(k3dName string) string {
	if globals.CloudProviderName == constants.CloudProviderLocal {
		return fmt.Sprintf("For the local provider, k3d is %s itself: `%s` deletes it. Nothing was deleted.",
			clusterName(), deleteManagementCommand(k3dName))
	}
	return fmt.Sprintf("kubeaid-cli deletes only clusters it provisions with Cluster API, and %s is a %s cluster. Nothing was deleted.",
		clusterName(), globals.CloudProviderName)
}

func nothingToDeleteReport(ctx context.Context, pivot kubernetes.Pivot) string {
	managementKubeconfig, mainKubeconfig := kubeconfigPaths(ctx)

	report := &strings.Builder{}
	fmt.Fprintf(report, "Neither k3d nor the main cluster has the Cluster %s, so Cluster API has nothing to delete. Nothing was deleted.",
		clusterName())
	report.WriteString(sideLines(ctx, pivot, managementKubeconfig, mainKubeconfig))
	fmt.Fprintf(report, "\n  If machines of %s still exist, nothing manages them: delete them with your cloud provider.", clusterName())
	return report.String()
}

func managementClusterNeededReport(ctx context.Context, pivot kubernetes.Pivot, k3dName string) string {
	managementKubeconfig, mainKubeconfig := kubeconfigPaths(ctx)

	problem := "isn't there"
	if !pivot.Management.Missing {
		problem = "doesn't answer"
	}

	report := &strings.Builder{}
	fmt.Fprintf(report, "kubeaid-cli deletes %s through Cluster API in k3d %s, and k3d %s. Nothing was deleted.",
		clusterName(), k3dName, problem)
	report.WriteString(sideLines(ctx, pivot, managementKubeconfig, mainKubeconfig))

	if !pivot.Management.Missing {
		fmt.Fprintf(report, "\n  If k3d is only stopped, start it, then run `%s` again:%s",
			rerunCommand(), commandLine(startK3DCommand(k3dName)))
	}

	if pivot.State == kubernetes.PivotStatePivoted {
		fmt.Fprintf(report, "\n  If k3d is gone, create it with `%s`, then run `%s` again: Cluster API is moved back into it first.",
			devEnvCreateCommand(k3dName), rerunCommand())
		return report.String()
	}

	report.WriteString("\n  If k3d was deleted, the Cluster API objects of " + clusterName() + " went with it, and nothing manages its machines: see " + moveRecoveryDoc + "#k3d-is-gone")
	return report.String()
}

// Without the k3d CLI, which operators don't install.
func startK3DCommand(k3dName string) string {
	return "docker start $(docker ps -aq --filter label=k3d.cluster=" + k3dName + ")"
}

func withReason(reason string) string {
	if reason == "" {
		return ""
	}
	return ": " + reason
}

func deleteManagementCommand(k3dName string) string {
	return "kubeaid-cli cluster delete management" + managementClusterNameFlag(k3dName)
}

func devEnvCreateCommand(k3dName string) string {
	return "kubeaid-cli devenv create" + managementClusterNameFlag(k3dName)
}

// Only when k3dName isn't the name the commands pick without the flag.
func managementClusterNameFlag(k3dName string) string {
	if k3dName == resolveManagementClusterName("") {
		return ""
	}
	return " --" + constants.FlagNameManagementClusterName + " " + k3dName
}
