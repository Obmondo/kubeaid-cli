// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"os"
	"path"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	argoCDV1Aplha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"github.com/charmbracelet/huh"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/Obmondo/kubeaid-cli/pkg/cloud/byoh"
	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/git"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
)

const capiClusterValuesTemplateName = "argocd-apps/values-capi-cluster.yaml.tmpl"

// capiClusterSyncTimeout bounds applying values-capi-cluster.yaml. Applying takes seconds (the
// rollouts it starts are waited for separately), so an App still not Synced after this never will.
const capiClusterSyncTimeout = 10 * time.Minute

// BYOH replaces one host at a time, each reset and reinstalled from the bundle.
var (
	byohRolloutTimeout      = 90 * time.Minute
	byohRolloutPollInterval = 15 * time.Second
)

var (
	kubeadmControlPlaneGVK = schema.GroupVersionKind{
		Group: "controlplane.cluster.x-k8s.io", Version: "v1beta2", Kind: "KubeadmControlPlane",
	}
	machineDeploymentGVK = schema.GroupVersionKind{
		Group: "cluster.x-k8s.io", Version: "v1beta2", Kind: "MachineDeployment",
	}
	kubeadmConfigTemplateGVK = schema.GroupVersionKind{
		Group: "bootstrap.cluster.x-k8s.io", Version: "v1beta2", Kind: "KubeadmConfigTemplate",
	}
	byoMachineTemplateGVK = schema.GroupVersionKind{
		Group: "infrastructure.cluster.x-k8s.io", Version: "v1beta1", Kind: "ByoMachineTemplate",
	}
	k8sInstallerConfigTemplateGVK = schema.GroupVersionKind{
		Group: "infrastructure.cluster.x-k8s.io", Version: "v1beta1", Kind: "K8sInstallerConfigTemplate",
	}
)

type SyncBYOHClusterArgs struct {
	SkipPRWorkflow bool
	// Yes skips the upfront confirmation, for unattended runs.
	Yes bool
}

// SyncClusterUsingBYOH brings a BYOH cluster in line with general.yaml, the way `cluster sync`
// does for the KubeOne provider : hosts added to a pool are onboarded and get nodes, hosts removed
// from it have exactly their node removed and are decommissioned, and replica counts and kubelet
// tuning are applied. Kubernetes version changes are `cluster upgrade`'s job.
func SyncClusterUsingBYOH(ctx context.Context, args SyncBYOHClusterArgs) {
	provider := mustBYOHProvider(ctx)
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH

	bar := progress.New("Syncing cluster with general.yaml")
	defer bar.Finish()
	ctx = progress.WithBar(ctx, bar)

	pivoted := isClusterPivoted(ctx)
	target := byohCurrentTarget(ctx)

	// (1) Pre-flight : no pending version bump, and the hosts are fit.

	currentVersion := byohControlPlaneVersion(ctx, target.Client)
	assert.Assert(ctx, currentVersion == config.ParsedGeneralConfig.Cluster.K8sVersion, fmt.Sprintf(
		"The cluster runs Kubernetes %s while general.yaml declares %s - run 'kubeaid-cli cluster upgrade' first. "+
			"'cluster sync' only reconciles non-version changes",
		currentVersion, config.ParsedGeneralConfig.Cluster.K8sVersion,
	))
	bar.Substep(fmt.Sprintf("Cluster is at Kubernetes %s", currentVersion))

	release := bar.InProgress("Checking the BYOH hosts")
	err := provider.CheckHosts(ctx, target.APIServer, false)
	release()
	assert.AssertErrNil(ctx, err, "The BYOH hosts aren't ready")

	// (2) Plan, and ask before touching anything.

	inventory, err := provider.Inventory(ctx)
	assert.AssertErrNil(ctx, err, "Failed reading the BYOH hosts")
	added, err := byoh.UnregisteredHosts(ctx, target, inventory)
	assert.AssertErrNil(ctx, err, "Failed comparing general.yaml with the registered hosts")
	removed, err := byoh.RemovedHosts(ctx, target, inventory)
	assert.AssertErrNil(ctx, err, "Failed comparing general.yaml with the registered hosts")
	poolMoves, err := byoh.PoolMoves(ctx, target, inventory)
	assert.AssertErrNil(ctx, err, "Hosts can't change pools")
	removedNodeGroups, err := removedBYOHNodeGroups(ctx, target, byohConfig)
	assert.AssertErrNil(ctx, err, "Failed comparing general.yaml with the node groups")

	if !args.Yes {
		confirmBYOHSync(ctx, bar, currentVersion, added, removed, poolMoves, removedNodeGroups)
	}

	// (3) Onboard new hosts, and the agent version everywhere.

	onboardBYOHHosts(ctx, provider, target)
	ensureBYOHAgentVersions(ctx, provider)

	// (4) Push the re-rendered values-capi-cluster.yaml, and wait for its PR to be merged.

	pushBYOHCapiClusterValues(ctx, args.SkipPRWorkflow)

	// (5) Pick the Machines of the removed hosts, so the scale-down deletes exactly those. Only now :
	// marks left by an abandoned PR would make a later, unrelated scale-down remove those nodes first.
	// Nothing scales down before the apply below : the capi-cluster App doesn't sync on its own.

	err = byoh.MarkForRemoval(ctx, target, removed)
	assert.AssertErrNil(ctx, err, "Failed marking the removed hosts' Machines for deletion")

	// (6) Apply the new values.

	// ArgoCD never prunes a removed node group : Cluster API makes the Cluster own its objects, and
	// ArgoCD leaves owned objects alone. Deleting the MachineDeployment deletes its nodes.
	if len(removedNodeGroups) > 0 {
		err = deleteBYOHMachineDeployments(ctx, target, removedNodeGroups)
		assert.AssertErrNil(ctx, err, "Failed deleting the removed node groups")
		bar.Substep("Deleted node group(s) " + strings.Join(removedNodeGroups, ", "))
	}

	applyBYOHCapiClusterValues(ctx, target, pivoted, byohConfig)

	// (7) Retire the removed hosts once Cluster API has let go of them.

	if len(removed) > 0 {
		err = byoh.DeleteMachines(ctx, target, removed)
		assert.AssertErrNil(ctx, err, "Failed deleting the removed hosts' Machines")

		release = bar.InProgress("Waiting for the removed hosts to be released")
		err = provider.WaitUntilReleased(ctx, target, removed)
		release()
		assert.AssertErrNil(ctx, err, "The removed hosts weren't released")

		err = provider.Decommission(ctx, target, removed)
		assert.AssertErrNil(ctx, err, "Failed decommissioning the removed hosts")
		bar.Substep(fmt.Sprintf("Decommissioned %d host(s)", len(removed)))
	}
	if len(removedNodeGroups) > 0 {
		err = deleteBYOHNodeGroupTemplates(ctx, target, removedNodeGroups)
		assert.AssertErrNil(ctx, err, "Failed deleting the removed node groups' templates")
	}

	// (8) Wait for the rollouts : Machines are Running long before the last old one is gone.

	release = bar.InProgress("Waiting for the control plane and node groups to finish rolling out")
	err = waitForBYOHControlPlane(ctx, target.Client)
	if err == nil {
		err = waitForBYOHMachineDeployments(ctx, target, byohConfig)
	}
	release()
	assert.AssertErrNil(ctx, err, "The rollout didn't finish")

	// (9) Wait for every Machine to be Running : new hosts joined, replaced nodes back.

	mainClusterClient, err := kubernetes.CreateKubernetesClient(ctx, constants.OutputPathMainClusterKubeconfig)
	assert.AssertErrNil(ctx, err, "Failed constructing main cluster client")
	err = kubernetes.WaitForAllMachinesRunning(ctx, target.Client, mainClusterClient)
	assert.AssertErrNil(ctx, err, "Timed out waiting for the Machines to be Running")
	bar.Substep("Cluster in sync with general.yaml")
}

// byohControlPlaneVersion is the Kubernetes version the control plane is declared at.
func byohControlPlaneVersion(ctx context.Context, c client.Client) string {
	kcp := &unstructured.Unstructured{}
	kcp.SetGroupVersionKind(kubeadmControlPlaneGVK)
	err := c.Get(ctx, client.ObjectKey{
		Namespace: kubernetes.GetCapiClusterNamespace(),
		Name:      byohControlPlaneName(),
	}, kcp)
	assert.AssertErrNil(ctx, err, "Failed reading the KubeadmControlPlane")

	version, _, _ := unstructured.NestedString(kcp.Object, "spec", "version")
	return version
}

func confirmBYOHSync(ctx context.Context, bar *progress.Bar, currentVersion string,
	added []string, removed []byoh.RemovedHost, poolMoves []byoh.PoolMove, removedNodeGroups []string,
) {
	clusterName := config.ParsedGeneralConfig.Cluster.Name

	changes := []string{}
	for _, host := range added {
		changes = append(changes, "  + onboard "+host)
	}
	for _, host := range removed {
		line := fmt.Sprintf("  - remove %s (%s)", host.HostName, host.Pool)
		if host.Machine != "" {
			line += " : its node is drained and deleted, then the BYOH agent is purged"
		}
		changes = append(changes, line)
	}
	for _, move := range poolMoves {
		changes = append(changes, fmt.Sprintf("  ~ move %s from %s to %s", move.HostName, move.From, move.To))
	}
	for _, machineDeployment := range removedNodeGroups {
		changes = append(changes, "  - remove node group "+machineDeployment+" : its MachineDeployment and nodes are deleted")
	}
	if len(changes) == 0 {
		changes = append(changes, "  no hosts added or removed")
	}

	description := fmt.Sprintf(
		"Cluster : %s (Kubernetes %s)\n\n"+
			"Hosts :\n%s\n\n"+
			"Then values-capi-cluster.yaml is re-rendered from general.yaml, pushed to KubeAid Config\n"+
			"and applied : replica counts and kubelet tuning. Changed kubelet tuning replaces every\n"+
			"node, one host at a time.",
		clusterName, currentVersion, strings.Join(changes, "\n"),
	)

	proceed := false

	bar.Pause()
	defer bar.Resume()

	err := ui.NewForm(
		huh.NewGroup(
			huh.NewNote().
				Title("Sync cluster with general.yaml").
				Description(description),
			huh.NewConfirm().
				Title(fmt.Sprintf("Sync cluster %s now?", clusterName)).
				Affirmative("Yes, sync it").
				Negative("No, abort").
				Value(&proceed),
		),
	).Run()
	assert.AssertErrNil(ctx, err,
		"Couldn't ask for sync confirmation (no TTY?). Pass --yes to run 'cluster sync' unattended",
	)

	assert.Assert(ctx, proceed,
		"Sync declined - nothing was pushed or applied. Rerun when ready, or pass --yes to skip this prompt",
	)
}

// pushBYOHCapiClusterValues re-renders values-capi-cluster.yaml from general.yaml and pushes it to
// the KubeAid Config repository, through the PR workflow unless it's skipped. Only that file :
// re-rendering everything could bring back Apps the bootstrap left out on purpose.
func pushBYOHCapiClusterValues(ctx context.Context, skipPRWorkflow bool) {
	bar := progress.FromCtx(ctx)

	gitAuthMethod := git.GetGitAuthMethod(ctx)
	repo := git.CloneRepo(ctx, config.ParsedGeneralConfig.Forks.KubeaidConfigFork.URL, gitAuthMethod)

	workTree, err := repo.Worktree()
	assert.AssertErrNil(ctx, err, "Failed getting kubeaid-config repo worktree")

	defaultBranchName := git.GetDefaultBranchName(ctx, gitAuthMethod, repo)
	targetBranchName := defaultBranchName
	if !skipPRWorkflow {
		targetBranchName = fmt.Sprintf("kubeaid-%s-%d", config.ParsedGeneralConfig.Cluster.Name, time.Now().Unix())
		git.CreateAndCheckoutToBranch(ctx, repo, targetBranchName, workTree, gitAuthMethod)
	}

	valuesPath := path.Join(utils.GetClusterDir(), strings.TrimSuffix(capiClusterValuesTemplateName, ".tmpl"))
	oldValues, _ := os.ReadFile(valuesPath) // Missing : treated as changed.
	createFileFromTemplate(ctx, valuesPath, capiClusterValuesTemplateName, getTemplateValues(ctx))
	newValues, err := os.ReadFile(valuesPath)
	assert.AssertErrNil(ctx, err, "Failed reading the rendered values-capi-cluster.yaml")

	// A changed control plane is replaced node by node : make sure that can finish before pushing.
	changed, err := byohControlPlaneChanged(oldValues, newValues)
	assert.AssertErrNil(ctx, err, "Failed comparing values-capi-cluster.yaml with the pushed one")
	if changed {
		assert.AssertErrNil(ctx, checkBYOHControlPlaneSpare(config.ParsedGeneralConfig.Cloud.BYOH),
			"The control plane would be replaced, but can't be. Nothing was pushed")
	}

	commitHash := git.AddCommitAndPushChanges(ctx,
		repo, workTree, targetBranchName, gitAuthMethod,
		config.ParsedGeneralConfig.Cluster.Name,
		fmt.Sprintf("(cluster/%s) : synced values-capi-cluster.yaml with general.yaml",
			config.ParsedGeneralConfig.Cluster.Name),
		defaultBranchName,
	)
	if commitHash.IsZero() {
		bar.Substep("values-capi-cluster.yaml already up to date")
		return
	}
	bar.Substep("Pushed values-capi-cluster.yaml")

	if !skipPRWorkflow {
		git.WaitUntilPRMerged(ctx, repo, defaultBranchName, commitHash, gitAuthMethod, targetBranchName)
	}
}

// byohControlPlaneChanged reports whether anything the KubeadmControlPlane is rendered from (the
// global and byoh values, except node groups and replica counts) differs between two
// values-capi-cluster.yaml files. Any such change replaces every control-plane node.
func byohControlPlaneChanged(oldValues, newValues []byte) (bool, error) {
	type controlPlaneValues struct {
		Global map[string]any `json:"global"`
		BYOH   map[string]any `json:"byoh"`
	}
	parse := func(raw []byte) (controlPlaneValues, error) {
		var values controlPlaneValues
		if err := yaml.Unmarshal(raw, &values); err != nil {
			return values, err
		}
		delete(values.BYOH, "nodeGroups")
		if controlPlane, ok := values.BYOH["controlPlane"].(map[string]any); ok {
			delete(controlPlane, "replicas")
		}
		return values, nil
	}
	oldBYOH, err := parse(oldValues)
	if err != nil {
		return false, err
	}
	newBYOH, err := parse(newValues)
	if err != nil {
		return false, err
	}
	return !reflect.DeepEqual(oldBYOH, newBYOH), nil
}

// applyBYOHCapiClusterValues syncs the capi-cluster ArgoCD App on the cluster that runs Cluster
// API, one rollout at a time : first everything but the node groups (a control-plane change rolls
// the control plane, waited for), then each node group, waiting for its nodes before the next. Two
// node groups never lose a node at the same moment. It also sets each MachineDeployment's
// replicas : the App ignores those, so the autoscaler (on other providers) can own them.
func applyBYOHCapiClusterValues(ctx context.Context, target byoh.Target, pivoted bool,
	byohConfig *config.BYOHConfig,
) {
	bar := progress.FromCtx(ctx)

	kubeconfigPath := constants.OutputPathMainClusterKubeconfig
	if !pivoted {
		mgmtKubeconfig, err := kubernetes.GetManagementClusterKubeconfigPath(ctx)
		assert.AssertErrNil(ctx, err, "Failed getting management cluster kubeconfig path")
		kubeconfigPath = mgmtKubeconfig
	}
	utils.MustSetEnv(constants.EnvNameKubeconfig, kubeconfigPath)

	argoCDClient, err := kubernetes.NewArgoCDClient(ctx, target.Client)
	assert.AssertErrNil(ctx, err, "Failed creating ArgoCD client")
	globals.ArgoCDApplicationClientCloser, globals.ArgoCDApplicationClient = argoCDClient.NewApplicationClientOrDie()
	defer func() { _ = globals.ArgoCDApplicationClientCloser.Close() }() // The newest client, after any reconnect.

	release := bar.InProgress("Applying values-capi-cluster.yaml")
	resources, err := kubernetes.GetArgoCDAppResources(ctx, constants.ArgoCDAppCapiCluster)
	assert.AssertErrNil(ctx, err, "Failed reading the capi-cluster ArgoCD App")
	err = syncCapiClusterResources(ctx, sharedCapiClusterResources(resources, byohConfig))
	release()
	assert.AssertErrNil(ctx, err, "Failed syncing the capi-cluster ArgoCD App")

	release = bar.InProgress("Waiting for the control plane to finish rolling out")
	err = waitForBYOHControlPlane(ctx, target.Client)
	release()
	assert.AssertErrNil(ctx, err, "The control plane didn't finish rolling out")

	for i, nodeGroup := range byohConfig.NodeGroups {
		name := byohMachineDeploymentName(nodeGroup.Name)
		release = bar.InProgress("Applying node group " + nodeGroup.Name)

		// Replacing the control plane (or the previous group's nodes) may have moved ArgoCD, which
		// breaks the connection to it : reconnect once it answers again.
		err = kubernetes.WaitForArgoCDServer(ctx, target.Client, byohRolloutTimeout)
		assert.AssertErrNil(ctx, err, "ArgoCD didn't come back")
		err = kubernetes.RecreateArgoCDApplicationClient(ctx, target.Client)
		assert.AssertErrNil(ctx, err, "Failed reconnecting to ArgoCD")

		kubeadmConfigTemplateName, err := byohKubeadmConfigTemplateName(ctx, name)
		assert.AssertErrNil(ctx, err, "Failed finding node group "+nodeGroup.Name+"'s KubeadmConfigTemplate")
		err = syncCapiClusterResources(ctx, nodeGroupSyncResources(kubeadmConfigTemplateName, name))
		assert.AssertErrNil(ctx, err, "Failed syncing node group "+nodeGroup.Name)

		machineDeployment := &unstructured.Unstructured{}
		machineDeployment.SetGroupVersionKind(machineDeploymentGVK)
		err = target.Client.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: name}, machineDeployment)
		assert.AssertErrNil(ctx, err, "Failed reading MachineDeployment "+name)

		patch := client.MergeFrom(machineDeployment.DeepCopy())
		err = unstructured.SetNestedField(machineDeployment.Object, int64(nodeGroup.DesiredReplicas()), "spec", "replicas")
		assert.AssertErrNil(ctx, err, "Failed setting the replicas of MachineDeployment "+name)
		err = target.Client.Patch(ctx, machineDeployment, patch)
		assert.AssertErrNil(ctx, err, "Failed scaling MachineDeployment "+name)

		err = waitForBYOHMachineDeployments(ctx, target, &config.BYOHConfig{NodeGroups: byohConfig.NodeGroups[i : i+1]})
		release()
		assert.AssertErrNil(ctx, err, "Node group "+nodeGroup.Name+" didn't finish rolling out")
	}
	bar.Substep("Applied values-capi-cluster.yaml")
}

// syncCapiClusterResources syncs exactly these resources of the capi-cluster App, within
// capiClusterSyncTimeout.
func syncCapiClusterResources(ctx context.Context, resources []*argoCDV1Aplha1.SyncOperationResource) error {
	if len(resources) == 0 {
		return nil // An empty list would sync the whole App.
	}
	ctx, cancel := context.WithTimeout(ctx, capiClusterSyncTimeout)
	defer cancel()
	return kubernetes.SyncArgoCDApp(ctx, constants.ArgoCDAppCapiCluster, resources)
}

// sharedCapiClusterResources is every resource of the capi-cluster App but the node groups' rolling
// objects, which are synced one node group at a time. Resources waiting to be pruned are left out :
// they'd never read as Synced.
func sharedCapiClusterResources(resources []argoCDV1Aplha1.ResourceStatus,
	byohConfig *config.BYOHConfig,
) []*argoCDV1Aplha1.SyncOperationResource {
	var shared []*argoCDV1Aplha1.SyncOperationResource
	for _, resource := range resources {
		if resource.RequiresPruning || byohNodeGroupObject(resource, byohConfig) {
			continue
		}
		shared = append(shared, &argoCDV1Aplha1.SyncOperationResource{
			Group: resource.Group, Kind: resource.Kind, Name: resource.Name, Namespace: resource.Namespace,
		})
	}
	return shared
}

// waitForBYOHMachineDeployments waits until every node group's MachineDeployment has rolled out.
func waitForBYOHMachineDeployments(ctx context.Context, target byoh.Target, byohConfig *config.BYOHConfig) error {
	return waitForBYOHRollout(ctx, "node groups", func() []string {
		var pending []string
		for _, nodeGroup := range byohConfig.NodeGroups {
			name := byohMachineDeploymentName(nodeGroup.Name)
			machineDeployment := &unstructured.Unstructured{}
			machineDeployment.SetGroupVersionKind(machineDeploymentGVK)
			err := target.Client.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: name}, machineDeployment)
			if err != nil {
				pending = append(pending, fmt.Sprintf("%s (%v)", name, err))
				continue
			}
			if status, done := machineDeploymentRolledOut(machineDeployment); !done {
				pending = append(pending, name+" "+status)
				continue
			}
			if status, current := machineSetsCurrent(ctx, target, machineDeployment); !current {
				pending = append(pending, name+" "+status)
			}
		}
		return pending
	})
}

// machineSetsCurrent reports whether every MachineSet of the MachineDeployment that still has
// Machines was made from the MachineDeployment's current template. Right after the template
// changes, Cluster API's status still counts the old Machines as up to date for a few seconds,
// until the MachineSet controller looks at them : the status alone would end the wait before the
// rollout starts.
func machineSetsCurrent(ctx context.Context, target byoh.Target, machineDeployment *unstructured.Unstructured) (string, bool) {
	machineSets := &unstructured.UnstructuredList{}
	machineSets.SetGroupVersionKind(machineDeploymentGVK.GroupVersion().WithKind("MachineSetList"))
	err := target.Client.List(ctx, machineSets, client.InNamespace(target.Namespace),
		client.MatchingLabels{machineDeploymentNameLabel: machineDeployment.GetName()})
	if err != nil {
		return fmt.Sprintf("(listing its MachineSets: %v)", err), false
	}

	want := machineTemplateIdentity(machineDeployment.Object)
	for _, machineSet := range machineSets.Items {
		specReplicas, _, _ := unstructured.NestedInt64(machineSet.Object, "spec", "replicas")
		statusReplicas, _, _ := unstructured.NestedInt64(machineSet.Object, "status", "replicas")
		if specReplicas == 0 && statusReplicas == 0 {
			continue // An old MachineSet with nothing left.
		}
		if machineTemplateIdentity(machineSet.Object) != want {
			return fmt.Sprintf("(MachineSet %s still runs the previous template)", machineSet.GetName()), false
		}
	}
	return "", true
}

// machineDeploymentNameLabel is the label Cluster API puts on a MachineDeployment's MachineSets.
const machineDeploymentNameLabel = "cluster.x-k8s.io/deployment-name"

// machineTemplateIdentity is what a node rollout changes in a MachineDeployment's or MachineSet's
// Machine template : the Kubernetes version, and the bootstrap and infrastructure templates.
func machineTemplateIdentity(object map[string]any) string {
	version, _, _ := unstructured.NestedString(object, "spec", "template", "spec", "version")
	bootstrap, _, _ := unstructured.NestedString(object, "spec", "template", "spec", "bootstrap", "configRef", "name")
	infrastructure, _, _ := unstructured.NestedString(object, "spec", "template", "spec", "infrastructureRef", "name")
	return version + "/" + bootstrap + "/" + infrastructure
}

// machineDeploymentRolledOut reports whether a v1beta2 MachineDeployment has caught up with its
// spec : every Machine up to date and available, and no surplus Machine left.
func machineDeploymentRolledOut(machineDeployment *unstructured.Unstructured) (string, bool) {
	desired, _, _ := unstructured.NestedInt64(machineDeployment.Object, "spec", "replicas")
	observed, _, _ := unstructured.NestedInt64(machineDeployment.Object, "status", "observedGeneration")
	replicas, _, _ := unstructured.NestedInt64(machineDeployment.Object, "status", "replicas")
	upToDate, _, _ := unstructured.NestedInt64(machineDeployment.Object, "status", "upToDateReplicas")
	available, _, _ := unstructured.NestedInt64(machineDeployment.Object, "status", "availableReplicas")

	status := fmt.Sprintf("replicas=%d/%d upToDate=%d available=%d", replicas, desired, upToDate, available)
	done := observed >= machineDeployment.GetGeneration() &&
		replicas == desired && upToDate == desired && available == desired
	return status, done
}

// removedBYOHNodeGroups returns the MachineDeployments of this cluster that no node group in
// general.yaml renders any more.
func removedBYOHNodeGroups(ctx context.Context, target byoh.Target, byohConfig *config.BYOHConfig) ([]string, error) {
	desired := map[string]bool{}
	for _, nodeGroup := range byohConfig.NodeGroups {
		desired[byohMachineDeploymentName(nodeGroup.Name)] = true
	}

	machineDeployments := &unstructured.UnstructuredList{}
	machineDeployments.SetGroupVersionKind(machineDeploymentGVK.GroupVersion().WithKind("MachineDeploymentList"))
	err := target.Client.List(ctx, machineDeployments, client.InNamespace(target.Namespace),
		client.MatchingLabels{clusterNameLabel: config.ParsedGeneralConfig.Cluster.Name})
	if err != nil {
		return nil, fmt.Errorf("listing MachineDeployments: %w", err)
	}

	var removed []string
	for _, machineDeployment := range machineDeployments.Items {
		if !desired[machineDeployment.GetName()] {
			removed = append(removed, machineDeployment.GetName())
		}
	}
	sort.Strings(removed)
	return removed, nil
}

// clusterNameLabel is the label Cluster API puts on every object of a cluster.
const clusterNameLabel = "cluster.x-k8s.io/cluster-name"

func deleteBYOHMachineDeployments(ctx context.Context, target byoh.Target, names []string) error {
	for _, name := range names {
		if err := deleteIfExists(ctx, target, machineDeploymentGVK, name); err != nil {
			return err
		}
	}
	return nil
}

// deleteBYOHNodeGroupTemplates deletes the templates of removed node groups, once their nodes are
// gone : the ByoMachineTemplate and K8sInstallerConfigTemplate named after the MachineDeployment,
// and every KubeadmConfigTemplate named after it with a content hash.
func deleteBYOHNodeGroupTemplates(ctx context.Context, target byoh.Target, machineDeploymentNames []string) error {
	templates := &unstructured.UnstructuredList{}
	templates.SetGroupVersionKind(kubeadmConfigTemplateGVK.GroupVersion().WithKind("KubeadmConfigTemplateList"))
	if err := target.Client.List(ctx, templates, client.InNamespace(target.Namespace)); err != nil {
		return fmt.Errorf("listing KubeadmConfigTemplates: %w", err)
	}

	for _, name := range machineDeploymentNames {
		for _, template := range templates.Items {
			if isHashedTemplateOf(template.GetName(), name) {
				if err := deleteIfExists(ctx, target, kubeadmConfigTemplateGVK, template.GetName()); err != nil {
					return err
				}
			}
		}
		for _, gvk := range []schema.GroupVersionKind{byoMachineTemplateGVK, k8sInstallerConfigTemplateGVK} {
			if err := deleteIfExists(ctx, target, gvk, name); err != nil {
				return err
			}
		}
	}
	return nil
}

// hashedTemplateName matches the 8 hex characters the capi-cluster chart appends to a node group's
// KubeadmConfigTemplate name.
var hashedTemplateName = regexp.MustCompile(`^[0-9a-f]{8}$`)

func isHashedTemplateOf(templateName, machineDeploymentName string) bool {
	suffix, ok := strings.CutPrefix(templateName, machineDeploymentName+"-")
	return ok && hashedTemplateName.MatchString(suffix)
}

func deleteIfExists(ctx context.Context, target byoh.Target, gvk schema.GroupVersionKind, name string) error {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	obj.SetNamespace(target.Namespace)
	obj.SetName(name)
	if err := target.Client.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("deleting %s %s: %w", gvk.Kind, name, err)
	}
	return nil
}
