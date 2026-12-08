// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	argoCDV1Aplha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	clusterctlClientLib "sigs.k8s.io/cluster-api/cmd/clusterctl/client"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/cloud/byoh"
	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
)

// minRollingControlPlane is the smallest control plane Cluster API replaces one node at a time in
// place (maxSurge 0). A smaller one adds the new node first, on a spare host.
const minRollingControlPlane = 3

// UpgradeBYOHCluster upgrades a BYOH cluster to general.yaml's cluster.k8sVersion. BYOH replaces
// every node : it resets the host and installs the new version's Kubernetes bundle on it, one host
// at a time. Config validation has already checked that Platform9 publishes that bundle.
func UpgradeBYOHCluster(ctx context.Context, skipPRWorkflow bool) {
	provider := mustBYOHProvider(ctx)

	bar := progress.New("Upgrading cluster")
	defer bar.Finish()
	ctx = progress.WithBar(ctx, bar)

	assert.AssertErrNil(ctx, checkBYOHControlPlaneSpare(config.ParsedGeneralConfig.Cloud.BYOH),
		"The control plane can't be upgraded")

	// Every host needs the agent at the controller's version, and spare hosts need to be onboarded
	// for Cluster API to place replacement nodes on them.
	target := byohCurrentTarget(ctx)
	onboardBYOHHosts(ctx, provider, target)
	ensureBYOHAgentVersions(ctx, provider)

	bar.Describe("Rolling out the new Kubernetes version")
	UpgradeCluster(ctx, UpgradeClusterArgs{
		SkipPRWorkflow:       skipPRWorkflow,
		NewKubernetesVersion: config.ParsedGeneralConfig.Cluster.K8sVersion,
	})
	bar.Substep("Upgraded the control plane and every node group")
}

// checkBYOHControlPlaneSpare fails when the control plane is too small to be replaced in place and
// has no spare host to put the new node on first.
func checkBYOHControlPlaneSpare(byohConfig *config.BYOHConfig) error {
	controlPlane := byohConfig.ControlPlane
	replicas := controlPlane.DesiredReplicas()
	if replicas >= minRollingControlPlane || uint(len(controlPlane.Hosts)) > replicas {
		return nil
	}
	return fmt.Errorf(
		"a control plane with %d node(s) is upgraded by adding the new node first, and all %d host(s) in "+
			"cloud.byoh.controlPlane.hosts are in use : add a spare host there (keeping replicas at %d), "+
			"or grow the control plane to %d nodes",
		replicas, len(controlPlane.Hosts), replicas, minRollingControlPlane,
	)
}

// upgradeBYOHNodeGroups upgrades the node groups once the control plane has finished upgrading
// (kubelets mustn't be newer than the API server), one group at a time. BYOH usually replaces
// worker nodes in place, so the workloads of a group (ArgoCD included) can be down while it rolls :
// each group is waited for, and ArgoCD reconnected, before the next one.
func upgradeBYOHNodeGroups(ctx context.Context, clusterClient client.Client,
	clusterctlClient clusterctlClientLib.Client, args UpgradeClusterArgs,
) {
	byohConfig := config.ParsedGeneralConfig.Cloud.BYOH
	target := byoh.Target{Client: clusterClient, Namespace: kubernetes.GetCapiClusterNamespace()}

	err := waitForBYOHControlPlane(ctx, clusterClient)
	assert.AssertErrNil(ctx, err, "The control plane didn't finish upgrading")

	for i, nodeGroup := range byohConfig.NodeGroups {
		// The control-plane rollout (or the previous group's) may have moved the API server or
		// ArgoCD : reconnect once ArgoCD answers again.
		err = kubernetes.WaitForArgoCDServer(ctx, clusterClient, byohRolloutTimeout)
		assert.AssertErrNil(ctx, err, "ArgoCD didn't come back")
		err = kubernetes.RecreateArgoCDApplicationClient(ctx, clusterClient)
		assert.AssertErrNil(ctx, err, "Failed reconnecting to ArgoCD")

		upgradeNodeGroup(ctx, clusterClient, clusterctlClient, nodeGroup.Name, args)

		group := &config.BYOHConfig{NodeGroups: byohConfig.NodeGroups[i : i+1]}
		err = waitForBYOHMachineDeployments(ctx, target, group)
		assert.AssertErrNil(ctx, err, "Node group "+nodeGroup.Name+" didn't finish upgrading")
	}
}

// waitForBYOHControlPlane waits until the KubeadmControlPlane has rolled out : every node up to
// date, ready and available, at the desired count. Stricter than
// kubernetes.WaitForControlPlaneRolloutComplete, which counts "fewer nodes than desired, all up to
// date" as settled so the first bring-up isn't blocked : an in-place rollout (maxSurge 0) looks
// exactly like that between removing an old node and adding its replacement.
func waitForBYOHControlPlane(ctx context.Context, clusterClient client.Client) error {
	key := client.ObjectKey{Namespace: kubernetes.GetCapiClusterNamespace(), Name: byohControlPlaneName()}
	return waitForBYOHRollout(ctx, "control plane", func() []string {
		kcp := &unstructured.Unstructured{}
		kcp.SetGroupVersionKind(kubeadmControlPlaneGVK)
		if err := clusterClient.Get(ctx, key, kcp); err != nil {
			return []string{err.Error()}
		}
		if status, done := controlPlaneRolledOut(kcp); !done {
			return []string{status}
		}
		return nil
	})
}

// waitForBYOHRollout polls pending, which describes what hasn't rolled out yet, until it's empty.
func waitForBYOHRollout(ctx context.Context, what string, pending func() []string) error {
	deadline := time.Now().Add(byohRolloutTimeout)
	for {
		left := pending()
		if len(left) == 0 {
			return nil
		}
		status := strings.Join(left, ", ")
		if time.Now().After(deadline) {
			return fmt.Errorf("%s still rolling out after %s: %s", what, byohRolloutTimeout, status)
		}
		slog.InfoContext(ctx, "Waiting for the "+what+" to roll out", slog.String("pending", status))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(byohRolloutPollInterval):
		}
	}
}

// controlPlaneRolledOut reports whether a v1beta2 KubeadmControlPlane has caught up with its spec.
func controlPlaneRolledOut(kcp *unstructured.Unstructured) (string, bool) {
	desired, _, _ := unstructured.NestedInt64(kcp.Object, "spec", "replicas")
	observed, _, _ := unstructured.NestedInt64(kcp.Object, "status", "observedGeneration")
	replicas, _, _ := unstructured.NestedInt64(kcp.Object, "status", "replicas")
	upToDate, _, _ := unstructured.NestedInt64(kcp.Object, "status", "upToDateReplicas")
	ready, _, _ := unstructured.NestedInt64(kcp.Object, "status", "readyReplicas")
	available, _, _ := unstructured.NestedInt64(kcp.Object, "status", "availableReplicas")

	progress := fmt.Sprintf("replicas=%d/%d upToDate=%d ready=%d available=%d",
		replicas, desired, upToDate, ready, available)
	done := observed >= kcp.GetGeneration() && replicas == desired &&
		upToDate == desired && ready == desired && available == desired
	return progress, done
}

// byohKubeadmConfigTemplateName returns the KubeadmConfigTemplate the capi-cluster App renders for
// the node group of the given MachineDeployment. The chart names it after a hash of its content.
func byohKubeadmConfigTemplateName(ctx context.Context, machineDeploymentName string) (string, error) {
	resources, err := kubernetes.GetArgoCDAppResources(ctx, constants.ArgoCDAppCapiCluster)
	if err != nil {
		return "", err
	}
	return selectBYOHKubeadmConfigTemplate(resources, machineDeploymentName)
}

func selectBYOHKubeadmConfigTemplate(resources []argoCDV1Aplha1.ResourceStatus, machineDeploymentName string) (string, error) {
	var names []string
	for _, resource := range resources {
		if resource.Kind == kubeadmConfigTemplateGVK.Kind && !resource.RequiresPruning &&
			isHashedTemplateOf(resource.Name, machineDeploymentName) {
			names = append(names, resource.Name)
		}
	}
	if len(names) != 1 {
		return "", fmt.Errorf("expected one KubeadmConfigTemplate for %s in the %s ArgoCD App, found %d: %v",
			machineDeploymentName, constants.ArgoCDAppCapiCluster, len(names), names)
	}
	return names[0], nil
}

// byohNodeGroupObject reports whether an App resource is one of a node group's rolling objects :
// its MachineDeployment, or its hash-named KubeadmConfigTemplate. Those are synced one node group
// at a time.
func byohNodeGroupObject(resource argoCDV1Aplha1.ResourceStatus, byohConfig *config.BYOHConfig) bool {
	for _, nodeGroup := range byohConfig.NodeGroups {
		name := byohMachineDeploymentName(nodeGroup.Name)
		switch {
		case resource.Kind == machineDeploymentGVK.Kind && resource.Name == name,
			resource.Kind == kubeadmConfigTemplateGVK.Kind && isHashedTemplateOf(resource.Name, name):
			return true
		}
	}
	return false
}
