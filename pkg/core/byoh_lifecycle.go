// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/cloud/byoh"
	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
)

// The BYOH host lifecycle (onboard, move, rehome, reset) is described in docs/architecture/byoh-provisioning.md.

// byohProvider is the BYOH cloud provider, or nil when another provider is in use.
func byohProvider() *byoh.BYOH {
	provider, _ := globals.CloudProvider.(*byoh.BYOH)
	return provider
}

func mustBYOHProvider(ctx context.Context) *byoh.BYOH {
	provider := byohProvider()
	assert.Assert(ctx, provider != nil, "Implementation error : the BYOH cloud provider isn't set up")
	return provider
}

func byohControlPlaneName() string {
	return config.ParsedGeneralConfig.Cluster.Name + "-control-plane"
}

func byohMachineDeploymentName(nodeGroupName string) string {
	return config.ParsedGeneralConfig.Cluster.Name + "-" + nodeGroupName
}

// ensureBYOHAgentVersions brings every agent to the BYOH controller's version : `byohctl rehome`
// refuses to run otherwise.
func ensureBYOHAgentVersions(ctx context.Context, provider *byoh.BYOH) {
	release := progress.FromCtx(ctx).InProgress("Checking the BYOH agent versions")
	err := provider.EnsureAgentVersions(ctx)
	release()
	assert.AssertErrNil(ctx, err, "Failed bringing the BYOH agents to the controller's version")
}

func newBYOHTarget(ctx context.Context, kubeconfigPath, apiServer string) (byoh.Target, error) {
	restConfig, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		return byoh.Target{}, fmt.Errorf("loading kubeconfig %s: %w", kubeconfigPath, err)
	}
	clusterClient, err := kubernetes.CreateKubernetesClient(ctx, kubeconfigPath)
	if err != nil {
		return byoh.Target{}, fmt.Errorf("creating a client for %s: %w", kubeconfigPath, err)
	}
	return byoh.Target{
		Client:     clusterClient,
		RestConfig: restConfig,
		Namespace:  kubernetes.GetCapiClusterNamespace(),
		APIServer:  apiServer,
	}, nil
}

// byohManagementTarget is the K3D management cluster, as the hosts reach it.
func byohManagementTarget(ctx context.Context) byoh.Target {
	kubeconfigPath, err := kubernetes.GetManagementClusterKubeconfigPath(ctx)
	assert.AssertErrNil(ctx, err, "Failed getting management cluster kubeconfig path")

	target, err := newBYOHTarget(ctx, kubeconfigPath,
		byoh.ManagementAPIServer(config.ParsedGeneralConfig.Cloud.BYOH))
	assert.AssertErrNil(ctx, err, "Failed connecting to the management cluster")
	return target
}

// byohWorkloadTarget is the workload cluster, on its kube-vip virtual IP.
func byohWorkloadTarget(ctx context.Context) byoh.Target {
	target, err := newBYOHTarget(ctx, constants.OutputPathMainClusterKubeconfig,
		byoh.WorkloadAPIServer(config.ParsedGeneralConfig.Cloud.BYOH))
	assert.AssertErrNil(ctx, err, "Failed connecting to the main cluster")
	return target
}

// byohCurrentTarget is whichever cluster runs Cluster API right now.
func byohCurrentTarget(ctx context.Context) byoh.Target {
	if isClusterPivoted(ctx) {
		return byohWorkloadTarget(ctx)
	}
	return byohManagementTarget(ctx)
}

// preflightBYOHHosts checks every host before bootstrap creates anything. The control-plane virtual
// IP must be free, unless a host already runs a node (a previous run got that far). A running agent
// or the main cluster's kubeconfig doesn't count : both outlive `cluster delete`.
func preflightBYOHHosts(ctx context.Context, provider *byoh.BYOH) {
	bar := progress.FromCtx(ctx)

	clusterExists, err := provider.NodeRunningOnAnyHost(ctx)
	assert.AssertErrNil(ctx, err, "Failed checking the BYOH hosts")

	release := bar.InProgress("Checking the BYOH hosts")
	err = provider.CheckHosts(ctx, "", !clusterExists)
	release()
	assert.AssertErrNil(ctx, err, "The BYOH hosts aren't ready")
	bar.Substep("BYOH hosts ready")
}

// onboardBYOHHosts installs the BYOH agent on every host in general.yaml that doesn't run it yet.
func onboardBYOHHosts(ctx context.Context, provider *byoh.BYOH, target byoh.Target) byoh.Inventory {
	bar := progress.FromCtx(ctx)

	release := bar.InProgress("Installing the BYOH agent on the hosts")
	inventory, err := provider.OnboardHosts(ctx, target)
	release()
	assert.AssertErrNil(ctx, err, "Failed onboarding the BYOH hosts")
	bar.Substep("Installed the BYOH agent on every host")
	return inventory
}

// prepareBYOHMove gets the hosts ready for clusterctl move.
func prepareBYOHMove(ctx context.Context, provider *byoh.BYOH, managementClusterClient client.Client) {
	ensureBYOHAgentVersions(ctx, provider)

	err := byoh.PrepareMove(ctx, managementClusterClient, kubernetes.GetCapiClusterNamespace(),
		config.ParsedGeneralConfig.Cloud.BYOH.InstallsKubernetes())
	assert.AssertErrNil(ctx, err, "The BYOH hosts can't be moved")
	progress.FromCtx(ctx).Substep("BYOH hosts ready to move")
}

// rehomeBYOHHosts points every agent at the target cluster. Hosts already pointing there are
// skipped, so it's safe on every run. It returns the hosts it couldn't rehome, as
// "<address>: <reason>", after rehoming all the others.
func rehomeBYOHHosts(ctx context.Context, provider *byoh.BYOH, target byoh.Target, where string) []string {
	bar := progress.FromCtx(ctx)

	release := bar.InProgress("Pointing the BYOH agents at the " + where)
	skipped, err := provider.RehomeHosts(ctx, target)
	release()
	assert.AssertErrNil(ctx, err, "Failed rehoming the BYOH agents to the "+where)
	if len(skipped) > 0 {
		bar.Substep(fmt.Sprintf("BYOH agents talk to the %s, except on %d host(s)", where, len(skipped)))
		return skipped
	}
	bar.Substep("BYOH agents talk to the " + where)

	slog.InfoContext(ctx, "Rehomed the BYOH agents", slog.String("api-server", target.APIServer))
	return nil
}

// skippedRehomeNote tells the operator what to do about the hosts `cluster delete` couldn't point
// back at the management cluster : BYOH can't reset them, so their node outlives the cluster.
func skippedRehomeNote(skipped []string) string {
	return "Couldn't point these hosts' BYOH agents at the management cluster, so BYOH didn't reset them:\n  " +
		strings.Join(skipped, "\n  ") +
		"\nOnce you can reach one, run 'kubeadm reset -f' on it, and 'dpkg --purge pf9-byohost-agent' " +
		"unless you'll reuse it (the next bootstrap moves its agent to the new cluster)."
}

// kubeAidBYOHControllerDir is where KubeAid vendors the BYOH controller for the capi-cluster chart.
func kubeAidBYOHControllerDir(kubeAidDir string) string {
	return filepath.Join(kubeAidDir, "argocd-helm-charts", "capi-cluster", "files", "byoh", constants.BYOHVersion)
}

// checkKubeAidHasBYOH fails when the KubeAid checkout at kubeAidDir doesn't vendor the BYOH
// controller version kubeaid-cli pins : the capi-cluster chart couldn't deploy it, and bootstrap
// would wait for a provider Pod that never comes.
func checkKubeAidHasBYOH(kubeAidDir, kubeAidVersion string) error {
	dir := kubeAidBYOHControllerDir(kubeAidDir)
	info, err := os.Stat(dir)
	switch {
	case err == nil && info.IsDir():
		return nil
	case err != nil && !os.IsNotExist(err):
		return fmt.Errorf("checking %s: %w", dir, err)
	}
	return fmt.Errorf("KubeAid %s doesn't have the BYOH controller %s (argocd-helm-charts/capi-cluster/files/byoh/%s) : "+
		"set forks.kubeaid.version to a KubeAid release with BYOH support", kubeAidVersion, constants.BYOHVersion,
		constants.BYOHVersion)
}
