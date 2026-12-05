// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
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
	stdinIsTerminalFn = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
	askToDeleteFn     = askToDelete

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
	bar := progress.New("Deleting cluster")
	defer bar.Finish()
	ctx = progress.WithBar(ctx, bar)

	if !kubernetes.UsingClusterAPI() {
		stop(ctx, notClusterAPIReport(args))
		return
	}

	pivot := requireSettledPivot(ctx)
	if pivot.State == kubernetes.PivotStateNotProvisioned {
		stop(ctx, nothingToDeleteReport(ctx, pivot))
		return
	}

	k3dName := resolveManagementClusterName(args.ManagementClusterName)
	if pivot.Management.Missing || pivot.Management.Err != nil {
		stop(ctx, managementClusterNeededReport(ctx, args, pivot, k3dName))
		return
	}

	if agreed, reason := confirmDeletion(ctx, args.Yes, deleteClusterPrompt(pivot, k3dName)); !agreed {
		stop(ctx, "Didn't delete "+clusterName()+withReason(reason)+". Nothing was deleted.")
		return
	}

	if pivot.State == kubernetes.PivotStatePivoted {
		bar.Describe("Moving Cluster API back to k3d")
		moveClusterAPIObjects(ctx, reversePivotMove())
	}

	bar.Describe("Deleting " + clusterName())
	deleteMainCluster(ctx)
	bar.Substep("Deleted " + clusterName())

	bar.Describe("Cleaning up")
	notes := offerToDeleteFiles(ctx, args.Yes,
		clusterName()+" is deleted, so its kubeconfig isn't needed any more.",
		constants.OutputPathMainClusterKubeconfig,
	)

	k3dDeletion := deleteK3DIfAgreed(ctx, args.Yes, k3dName)
	if k3dDeletion.gone {
		notes = append(notes, offerToDeleteK3DFiles(ctx, args.Yes, k3dName)...)
	}
	if !k3dDeletion.gone {
		notes = append(notes, keptK3DNote(args, k3dName, k3dDeletion))
	}

	bar.Finish()
	printDeleteNotes("Deleted "+clusterName(), notes)
}

// Names `cluster delete management` only when it would delete k3d: it keeps a k3d that still has a
// Cluster too.
func keptK3DNote(args DeleteClusterArgs, k3dName string, deletion k3dDeletion) string {
	note := "Kept k3d " + k3dName + withReason(deletion.kept) + "."
	if deletion.hasClusters {
		return note
	}
	return note + " `" + deleteManagementCommand(args) + "` deletes it."
}

// DeleteManagementCluster deletes the k3d management cluster after asking, then offers to delete
// the files only it used. It never deletes k3d while k3d still has a Cluster.
func DeleteManagementCluster(ctx context.Context, args DeleteClusterArgs) {
	bar := progress.New("Deleting management cluster")
	defer bar.Finish()
	ctx = progress.WithBar(ctx, bar)

	k3dName := resolveManagementClusterName(args.ManagementClusterName)
	k3dDeletion := deleteK3DIfAgreed(ctx, args.Yes, k3dName)
	if !k3dDeletion.gone {
		stop(ctx, "Didn't delete k3d "+k3dName+withReason(k3dDeletion.kept)+". Nothing was deleted.")
		return
	}
	title := "Deleted k3d " + k3dName
	if !k3dDeletion.deleted {
		title = "No k3d cluster " + k3dName + " to delete"
		bar.Substep(title)
	}

	notes := offerToDeleteK3DFiles(ctx, args.Yes, k3dName)
	notes = append(notes, offerToDeleteUnreachableMainKubeconfig(ctx, args.Yes)...)

	bar.Finish()
	printDeleteNotes(title, notes)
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

	slog.InfoContext(ctx, "Deleted cluster successfully")
}

// What became of k3d.
type k3dDeletion struct {
	// k3d no longer exists.
	gone bool

	// k3d was deleted now.
	deleted bool

	// k3d is still there because it still has a Cluster.
	hasClusters bool

	// Why k3d is still there, when it's not just that the operator answered no.
	kept string
}

// Deletes k3d, if the operator agrees. A k3d that still has a Cluster is kept: its Cluster API
// objects would go with it.
func deleteK3DIfAgreed(ctx context.Context, yes bool, k3dName string) k3dDeletion {
	exists, err := k3dClusterExistsFn(ctx, k3dName)
	if err != nil {
		return k3dKept("couldn't check whether it exists: " + err.Error())
	}
	if !exists {
		return k3dDeletion{gone: true, deleted: false, hasClusters: false, kept: ""}
	}

	managementKubeconfig, _ := kubeconfigPaths(ctx)
	clusters, err := listClustersFn(ctx, managementKubeconfig)
	if err != nil {
		return k3dKept("couldn't check that it manages no cluster: " + err.Error())
	}
	if len(clusters) > 0 {
		return k3dDeletion{
			gone: false, deleted: false, hasClusters: true,
			kept: "it still has the Cluster API objects of " + strings.Join(clusters, ", ") + ", and they'd go with it",
		}
	}

	description := fmt.Sprintf("k3d %s manages no cluster.", k3dName)
	if globals.CloudProviderName == constants.CloudProviderLocal {
		description = fmt.Sprintf("For the local provider, k3d %s is %s itself.", k3dName, clusterName())
	}
	agreed, reason := confirmDeletion(ctx, yes, deletionPrompt{
		title:       "Delete the k3d management cluster",
		description: description,
		question:    fmt.Sprintf("Delete k3d %s?", k3dName),
		affirmative: "Yes, delete it",
	})
	if !agreed {
		return k3dKept(reason)
	}

	release := progress.FromCtx(ctx).InProgress("Deleting k3d " + k3dName)
	err = deleteK3DClusterFn(ctx, k3dName)
	release()
	if err != nil {
		return k3dKept("deleting it failed: " + err.Error())
	}

	progress.FromCtx(ctx).Substep("Deleted k3d " + k3dName)
	return k3dDeletion{gone: true, deleted: true, hasClusters: false, kept: ""}
}

func k3dKept(reason string) k3dDeletion {
	return k3dDeletion{gone: false, deleted: false, hasClusters: false, kept: reason}
}

func offerToDeleteK3DFiles(ctx context.Context, yes bool, k3dName string) []string {
	return offerToDeleteFiles(ctx, yes,
		"k3d "+k3dName+" is gone, so its kubeconfigs and config aren't needed any more.",
		constants.OutputPathManagementClusterHostKubeconfig,
		constants.OutputPathManagementClusterContainerKubeconfig,
		constants.OutputPathManagementClusterK3DConfig,
	)
}

// The main cluster's kubeconfig isn't needed once the main cluster is deleted. A main cluster that
// doesn't answer may only be unreachable, and its kubeconfig the only way in, so --yes never
// deletes it: only an operator who answers yes does.
func offerToDeleteUnreachableMainKubeconfig(ctx context.Context, yes bool) []string {
	mainKubeconfig := constants.OutputPathMainClusterKubeconfig
	main := readClusterSideFn(ctx, mainKubeconfig)
	if main.Missing || main.Err == nil {
		return nil
	}

	if yes || !stdinIsTerminalFn() {
		return []string{"Kept the main cluster's kubeconfig: the main cluster doesn't answer, which may only be a network problem." +
			"\nIf " + clusterName() + " was deleted:" + rmLines(mainKubeconfig)}
	}

	return offerToDeleteFiles(ctx, false,
		fmt.Sprintf("The main cluster doesn't answer: %v\n\n"+
			"If %s was deleted, its kubeconfig isn't needed any more. If it's only unreachable (VPN, network), "+
			"keep it: it may be the only way into the cluster.",
			main.Err, clusterName()),
		mainKubeconfig,
	)
}

// Offers to delete the files of paths that exist, saying why they're no longer needed. It returns
// notes on the files it kept.
func offerToDeleteFiles(ctx context.Context, yes bool, why string, paths ...string) []string {
	existing := []string{}
	for _, path := range paths {
		if _, err := os.Stat(path); err == nil {
			existing = append(existing, path)
		}
	}
	if len(existing) == 0 {
		return nil
	}

	question := "Delete this file?"
	if len(existing) > 1 {
		question = "Delete these files?"
	}
	agreed, reason := confirmDeletion(ctx, yes, deletionPrompt{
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
		lines += commandLine("rm " + path)
	}
	return lines
}

// A yes/no question before deleting something.
type deletionPrompt struct {
	title       string
	description string
	question    string
	affirmative string
}

// Whether the operator agrees to a deletion, and if not why, unless they just answered no. --yes
// agrees without asking. Without a terminal to ask on, nothing is deleted.
func confirmDeletion(ctx context.Context, yes bool, prompt deletionPrompt) (agreed bool, reason string) {
	if yes {
		return true, ""
	}
	if !stdinIsTerminalFn() {
		return false, "there's no terminal to ask on, and --yes wasn't set"
	}

	bar := progress.FromCtx(ctx)
	bar.Pause()
	defer bar.Resume()

	agreed, err := askToDeleteFn(prompt)
	if err != nil {
		return false, "couldn't ask: " + err.Error()
	}
	return agreed, ""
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

func notClusterAPIReport(args DeleteClusterArgs) string {
	if globals.CloudProviderName == constants.CloudProviderLocal {
		return fmt.Sprintf("For the local provider, k3d is %s itself: `%s` deletes it. Nothing was deleted.",
			clusterName(), deleteManagementCommand(args))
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

func managementClusterNeededReport(ctx context.Context, args DeleteClusterArgs, pivot kubernetes.Pivot, k3dName string) string {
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
			devEnvCreateCommand(args), rerunCommand())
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

func deleteManagementCommand(args DeleteClusterArgs) string {
	return "kubeaid-cli cluster delete management" + managementClusterNameFlag(args)
}

func devEnvCreateCommand(args DeleteClusterArgs) string {
	return "kubeaid-cli devenv create" + managementClusterNameFlag(args)
}

func managementClusterNameFlag(args DeleteClusterArgs) string {
	if args.ManagementClusterName == "" {
		return ""
	}
	return " --" + constants.FlagNameManagementClusterName + " " + args.ManagementClusterName
}
