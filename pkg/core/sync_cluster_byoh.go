// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path"
	"reflect"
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
)

const capiClusterValuesTemplateName = "argocd-apps/values-capi-cluster.yaml.tmpl"

// BYOH rollouts replace one host at a time, each reset and reinstalled from the bundle.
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
	provider := byohProvider()
	assert.Assert(ctx, provider != nil, "Implementation error : the BYOH cloud provider isn't set up")
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH

	bar := progress.New("Syncing cluster with general.yaml")
	defer bar.Finish()
	ctx = progress.WithBar(ctx, bar)
	bar.Describe("Syncing cluster with general.yaml")

	moved := isClusterPivoted(ctx)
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

	if !args.Yes {
		confirmBYOHSync(ctx, bar, currentVersion, added, removed, poolMoves)
	}

	// (3) Onboard new hosts, and the agent version everywhere.

	onboardBYOHHosts(ctx, provider, target)

	release = bar.InProgress("Checking the BYOH agent versions")
	err = provider.EnsureAgentVersions(ctx)
	release()
	assert.AssertErrNil(ctx, err, "Failed bringing the BYOH agents to the controller's version")

	// (4) Pick the Machines of the removed hosts, so the scale-down deletes exactly those.

	err = byoh.MarkForRemoval(ctx, target, removed)
	assert.AssertErrNil(ctx, err, "Failed marking the removed hosts' Machines for deletion")

	// (5) Push the re-rendered values-capi-cluster.yaml, then apply it.

	pushBYOHCapiClusterValues(ctx, args.SkipPRWorkflow)
	applyBYOHCapiClusterValues(ctx, target, moved, byohConfig)

	// (6) Retire the removed hosts once Cluster API has let go of them.

	if len(removed) > 0 {
		err = byoh.DeleteMachines(ctx, target, removed)
		assert.AssertErrNil(ctx, err, "Failed deleting the removed hosts' Machines")

		release = bar.InProgress("Waiting for the removed hosts to be released")
		err = byoh.WaitUntilReleased(ctx, target, removed)
		release()
		assert.AssertErrNil(ctx, err, "The removed hosts weren't released")

		err = provider.Decommission(ctx, target, removed)
		assert.AssertErrNil(ctx, err, "Failed decommissioning the removed hosts")
		bar.Substep(fmt.Sprintf("Decommissioned %d host(s)", len(removed)))
	}

	// (7) Wait for the rollouts to finish : a kubelet change replaces nodes one host at a time,
	// and Machines are Running long before the last old one is gone.

	release = bar.InProgress("Waiting for the control plane and node groups to finish rolling out")
	err = waitForBYOHControlPlane(ctx, target.Client)
	if err == nil {
		err = waitForBYOHMachineDeployments(ctx, target, byohConfig)
	}
	release()
	assert.AssertErrNil(ctx, err, "The rollout didn't finish")

	// (8) Wait for every Machine to be Running : new hosts joined, replaced nodes back.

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
		Name:      config.ParsedGeneralConfig.Cluster.Name + "-control-plane",
	}, kcp)
	assert.AssertErrNil(ctx, err, "Failed reading the KubeadmControlPlane")

	version, _, _ := unstructured.NestedString(kcp.Object, "spec", "version")
	return version
}

func confirmBYOHSync(ctx context.Context, bar *progress.Bar, currentVersion string,
	added []string, removed []byoh.RemovedHost, poolMoves []byoh.PoolMove,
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

	err := huh.NewForm(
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

// byohControlPlaneChanged reports whether the byoh values differ between two
// values-capi-cluster.yaml files in anything but the replica counts : kubelet tuning, API server
// args and the like, which make Cluster API replace every control-plane node.
func byohControlPlaneChanged(oldValues, newValues []byte) (bool, error) {
	parse := func(raw []byte) (map[string]any, error) {
		var values struct {
			BYOH map[string]any `json:"byoh"`
		}
		if err := yaml.Unmarshal(raw, &values); err != nil {
			return nil, err
		}
		delete(values.BYOH, "nodeGroups")
		if controlPlane, ok := values.BYOH["controlPlane"].(map[string]any); ok {
			delete(controlPlane, "replicas")
		}
		return values.BYOH, nil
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
// API, and sets each MachineDeployment's replicas : the App ignores those, so the autoscaler (on
// other providers) can own them.
func applyBYOHCapiClusterValues(ctx context.Context, target byoh.Target, moved bool,
	byohConfig *config.BYOHConfig,
) {
	bar := progress.FromCtx(ctx)

	kubeconfigPath := constants.OutputPathMainClusterKubeconfig
	if !moved {
		mgmtKubeconfig, err := kubernetes.GetManagementClusterKubeconfigPath(ctx)
		assert.AssertErrNil(ctx, err, "Failed getting management cluster kubeconfig path")
		kubeconfigPath = mgmtKubeconfig
	}
	utils.MustSetEnv(constants.EnvNameKubeconfig, kubeconfigPath)

	argoCDClient, err := kubernetes.NewArgoCDClient(ctx, target.Client)
	assert.AssertErrNil(ctx, err, "Failed creating ArgoCD client")
	globals.ArgoCDApplicationClientCloser, globals.ArgoCDApplicationClient = argoCDClient.NewApplicationClientOrDie()
	defer globals.ArgoCDApplicationClientCloser.Close()

	release := bar.InProgress("Applying values-capi-cluster.yaml")
	err = kubernetes.SyncArgoCDApp(ctx, constants.ArgoCDAppCapiCluster, []*argoCDV1Aplha1.SyncOperationResource{})
	release()
	assert.AssertErrNil(ctx, err, "Failed syncing the capi-cluster ArgoCD App")

	for _, nodeGroup := range byohConfig.NodeGroups {
		name := fmt.Sprintf("%s-%s", config.ParsedGeneralConfig.Cluster.Name, nodeGroup.Name)
		machineDeployment := &unstructured.Unstructured{}
		machineDeployment.SetGroupVersionKind(machineDeploymentGVK)
		err := target.Client.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: name}, machineDeployment)
		assert.AssertErrNil(ctx, err, "Failed reading MachineDeployment "+name)

		patch := client.MergeFrom(machineDeployment.DeepCopy())
		err = unstructured.SetNestedField(machineDeployment.Object, int64(nodeGroup.DesiredReplicas()), "spec", "replicas")
		assert.AssertErrNil(ctx, err, "Failed setting the replicas of MachineDeployment "+name)
		err = target.Client.Patch(ctx, machineDeployment, patch)
		assert.AssertErrNil(ctx, err, "Failed scaling MachineDeployment "+name)
	}
	bar.Substep("Applied values-capi-cluster.yaml")
}

// waitForBYOHMachineDeployments waits until every node group's MachineDeployment has rolled out :
// all its Machines are on the latest template and available, and none are left over.
func waitForBYOHMachineDeployments(ctx context.Context, target byoh.Target, byohConfig *config.BYOHConfig) error {
	deadline := time.Now().Add(byohRolloutTimeout)
	for {
		pending := []string{}
		for _, nodeGroup := range byohConfig.NodeGroups {
			name := fmt.Sprintf("%s-%s", config.ParsedGeneralConfig.Cluster.Name, nodeGroup.Name)
			machineDeployment := &unstructured.Unstructured{}
			machineDeployment.SetGroupVersionKind(machineDeploymentGVK)
			err := target.Client.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: name}, machineDeployment)
			if err != nil {
				pending = append(pending, fmt.Sprintf("%s (%v)", name, err))
				continue
			}
			if status, done := machineDeploymentRolledOut(machineDeployment); !done {
				pending = append(pending, name+" "+status)
			}
		}
		if len(pending) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("node groups still rolling out after %s: %s", byohRolloutTimeout, strings.Join(pending, ", "))
		}
		slog.InfoContext(ctx, "Waiting for node groups to roll out", slog.String("pending", strings.Join(pending, ", ")))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(byohRolloutPollInterval):
		}
	}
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
