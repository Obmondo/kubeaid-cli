// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/syself/cluster-api-provider-hetzner/api/v1beta1"
	k8sAPIErrors "k8s.io/apimachinery/pkg/api/errors"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	clusterAPIV1Beta1 "sigs.k8s.io/cluster-api/api/core/v1beta1"
	clusterctlClientLib "sigs.k8s.io/cluster-api/cmd/clusterctl/client"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Obmondo/kubeaid-cli/pkg/cloud/hetzner"
	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/logger"
)

func DeleteCluster(ctx context.Context) {
	cluster := &clusterAPIV1Beta1.Cluster{
		ObjectMeta: v1.ObjectMeta{
			Name:      config.ParsedGeneralConfig.Cluster.Name,
			Namespace: kubernetes.GetCapiClusterNamespace(),
		},
	}

	managementClusterKubeconfigPath, err := kubernetes.GetManagementClusterKubeconfigPath(ctx)
	assert.AssertErrNil(ctx, err, "Failed getting management cluster kubeconfig path")

	//nolint:godox
	/*
	  BUG :

	  Suppose this command is running not on the original management cluster, but on a dev
	  environment that the user has created later. There can be 2 scenarios :

	    (1) clusterctl move was executed while provisioning the cluster. Then, we'll re-execute
	        clusterctl move, moving back the ClusterAPI manifests from the provisioned to the
	        management cluster.

	    (2) clusterctl move wasn't executed while provisioning the cluster. In that case, how are
	        we going to have those ClusterAPI resource manifests back in the cluster?
	*/

	// Detect whether the 'clusterctl move' command has already been executed or not.
	if kubernetes.IsClusterctlMoveExecuted(ctx) {
		slog.InfoContext(ctx, "Detected that the 'clusterctl move' command has been executed")

		err := revertPivot(ctx)
		assert.AssertErrNil(ctx, err, "Failed reverting pivoting by executing 'clusterctl move'")
	}

	managementClusterClient, err := kubernetes.CreateKubernetesClient(ctx,
		managementClusterKubeconfigPath,
	)
	assert.AssertErrNil(ctx, err, "Failed constructing Kubernetes cluster client")

	// Get the Cluster resource from the management cluster.
	err = kubernetes.GetKubernetesResource(ctx, managementClusterClient, cluster)
	assert.AssertErrNil(ctx, err,
		"Cluster resource was suppossed to be present in the management cluster",
	)

	// An interrupted 'clusterctl move' leaves the Cluster paused, and Cluster API won't delete it then.
	err = kubernetes.UnpauseCluster(ctx, managementClusterClient)
	assert.AssertErrNil(ctx, err, "Failed unpausing cluster")

	// When using HCloud, disable deletion protection on critical resources before CAPH
	// attempts to delete them. Without this, CAPH receives 403 errors and teardown hangs.
	if globals.CloudProviderName == constants.CloudProviderHetzner && config.UsingHCloud() {
		hetznerCloudProvider, ok := globals.CloudProvider.(*hetzner.Hetzner)
		assert.Assert(ctx, ok, "Failed type-casting globals.CloudProvider to *hetzner.Hetzner")

		err := hetznerCloudProvider.DisableDeletionProtection(ctx)
		assert.AssertErrNil(ctx, err, "Failed disabling deletion protection on HCloud resources")
	}

	// Delete the Cluster resource from the management cluster.
	// This will cause the actual provisioned cluster to be deleted.

	clusterDeletionTimeout := 10 * time.Minute.Milliseconds() // (10 minutes)
	err = managementClusterClient.Delete(ctx, cluster, &client.DeleteOptions{
		GracePeriodSeconds: &clusterDeletionTimeout,
	})
	assert.AssertErrNil(ctx, err, "Failed deleting cluster")

	// Wait for the infrastructure to be destroyed.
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

	slog.InfoContext(ctx, "Deleted cluster successuly")
}

// Retried, since 'clusterctl move' can fail with a 'failed to call webhook' error.
const revertPivotAttempts = 12

var (
	revertPivotRetryDelay = 10 * time.Second

	// Moves the ClusterAPI manifests from the main cluster back to the management cluster, where
	// the management cluster's Infrastructure Provider processes them.
	moveToManagementClusterFn = func(ctx context.Context) error {
		clusterctlClient, err := clusterctlClientLib.New(ctx, "")
		assert.AssertErrNil(ctx, err, "Failed constructing clusterctl client")

		mgmtKubeconfig, err := kubernetes.GetManagementClusterKubeconfigPath(ctx)
		if err != nil {
			return err
		}

		return clusterctlClient.Move(ctx, clusterctlClientLib.MoveOptions{
			FromKubeconfig: clusterctlClientLib.Kubeconfig{
				Path: constants.OutputPathMainClusterKubeconfig,
			},

			ToKubeconfig: clusterctlClientLib.Kubeconfig{
				Path: mgmtKubeconfig,
			},

			Namespace: kubernetes.GetCapiClusterNamespace(),
		})
	}

	unpauseMainClusterFn = func(ctx context.Context) error {
		mainClusterClient, err := kubernetes.CreateKubernetesClient(ctx,
			constants.OutputPathMainClusterKubeconfig,
		)
		if err != nil {
			return err
		}
		return kubernetes.UnpauseCluster(ctx, mainClusterClient)
	}
)

// 'clusterctl move' pauses the Cluster in the source cluster, then creates everything in the target
// cluster before deleting anything from the source. These are its errors from before the deleting.
// REFER : sigs.k8s.io/cluster-api/cmd/clusterctl/client/cluster/mover.go (objectMover.move).
var moveErrorsBeforeDeletingFromSource = []string{
	"error setting Cluster.Spec.Paused=true",
	"error pausing ClusterClasses",
	"error waiting for resources to be ready to move",
	`error creating "`,
	`error reading resource for "`,
	`error updating "`,
	"error patching the managed fields",
}

// Moves the ClusterAPI manifests back to the management cluster, retrying on failure.
//
// clusterctl won't start on a paused Cluster. An attempt failing before it deletes anything leaves
// the main cluster whole but paused, so the pause is undone. After a later failure the main cluster
// may hold only some objects, and unpausing would let its controllers replace the rest.
func revertPivot(ctx context.Context) error {
	// Whether undoing a failed attempt's pause failed too.
	mainClusterPaused := false

	err := utils.WithRetry(revertPivotRetryDelay, revertPivotAttempts, func() error {
		if mainClusterPaused {
			if err := unpauseMainClusterFn(ctx); err != nil {
				return err
			}
			mainClusterPaused = false
		}

		err := moveToManagementClusterFn(ctx)
		if err == nil {
			return nil
		}
		slog.WarnContext(ctx, "'clusterctl move' failed", logger.Error(err))

		if !failedBeforeDeletingFromSource(err) {
			return err
		}

		unpauseErr := unpauseMainClusterFn(ctx)
		mainClusterPaused = unpauseErr != nil
		return errors.Join(err, unpauseErr)
	})
	if !mainClusterPaused {
		return err
	}

	return errors.Join(err, unpauseMainClusterFn(ctx))
}

func failedBeforeDeletingFromSource(moveErr error) bool {
	for _, marker := range moveErrorsBeforeDeletingFromSource {
		if strings.Contains(moveErr.Error(), marker) {
			return true
		}
	}
	return false
}
