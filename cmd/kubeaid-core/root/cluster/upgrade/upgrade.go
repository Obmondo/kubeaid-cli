// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package upgrade

import (
	"github.com/spf13/cobra"

	"github.com/Obmondo/clusteraid/pkg/cloud/aws"
	"github.com/Obmondo/clusteraid/pkg/cloud/azure"
	"github.com/Obmondo/clusteraid/pkg/cloud/hetzner"
	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/core"
	"github.com/Obmondo/clusteraid/pkg/globals"
	"github.com/Obmondo/clusteraid/pkg/utils/assert"
)

var UpgradeCmd = &cobra.Command{
	Use: "upgrade",

	Short: "Upgrade a KubeAid managed K8s cluster (to the K8s version and machine images in general.yaml)",

	// Reject legacy 'cluster upgrade <provider>' invocations loudly, instead of silently
	// running an upgrade with the stray argument ignored.
	Args: cobra.NoArgs,

	// GitOps driven : no flags. The cloud provider gets auto-detected from general.yaml, the
	// target Kubernetes version is cluster.k8sVersion, and machine images come from the
	// provider's own config section.
	Run: func(cmd *cobra.Command, args []string) {
		targetK8sVersion := config.ParsedGeneralConfig.Cluster.K8sVersion

		switch globals.CloudProviderName {
		case constants.CloudProviderBareMetal:
			core.UpgradeClusterUsingKubeOne(cmd.Context(), core.UpgradeKubeOneClusterArgs{
				SkipPRWorkflow: skipPRWorkflow,
			})

		case constants.CloudProviderAWS:
			// EKS clusters are upgraded the GitOps way : AWS owns the control
			// plane and CAPA rolls it (plus the MachineDeployments) when the
			// version in the capi-cluster values changes.
			if config.EKSEnabled() {
				assert.Assert(cmd.Context(), false,
					"`cluster upgrade` doesn't apply to EKS clusters : bump global.kubernetes.version in "+
						"argocd-apps/values-capi-cluster.yaml in your kubeaid-config repo and let ArgoCD sync — "+
						"CAPA then upgrades the EKS control plane and rolls the node-groups",
				)
			}

			core.UpgradeCluster(cmd.Context(), core.UpgradeClusterArgs{
				SkipPRWorkflow: skipPRWorkflow,

				NewKubernetesVersion: targetK8sVersion,

				// NOTE : The upgrade machinery applies a single AMI to the control-plane and
				//        every node-group - the control-plane one from general.yaml.
				CloudSpecificUpdates: aws.AWSMachineTemplateUpdates{
					AMIID: config.ParsedGeneralConfig.Cloud.AWS.ControlPlane.AMI.ID,
				},
			})

		case constants.CloudProviderAzure:
			// AKS clusters are upgraded the GitOps way : Azure owns the
			// control plane and CAPZ rolls it (plus the agent pools) when the
			// version in the capi-cluster values changes.
			if config.AKSEnabled() {
				assert.Assert(cmd.Context(), false,
					"`cluster upgrade` doesn't apply to AKS clusters : bump global.kubernetes.version in "+
						"argocd-apps/values-capi-cluster.yaml in your kubeaid-config repo and let ArgoCD sync — "+
						"CAPZ then upgrades the AKS control plane and rolls the agent pools",
				)
			}

			core.UpgradeCluster(cmd.Context(), core.UpgradeClusterArgs{
				SkipPRWorkflow: skipPRWorkflow,

				NewKubernetesVersion: targetK8sVersion,

				CloudSpecificUpdates: azure.AzureMachineTemplateUpdates{
					NewImageOffer: config.ParsedGeneralConfig.Cloud.Azure.CanonicalUbuntuImage.Offer,
				},
			})

		case constants.CloudProviderHetzner:
			hetznerConfig := config.ParsedGeneralConfig.Cloud.Hetzner

			cloudSpecificUpdates := hetzner.HetznerMachineTemplateUpdates{}
			if hetznerConfig.HCloud != nil {
				cloudSpecificUpdates.NewImageName = hetznerConfig.HCloud.ImageName
			}
			if hetznerConfig.BareMetal != nil {
				cloudSpecificUpdates.NewImagePath = hetznerConfig.BareMetal.InstallImage.ImagePath
			}

			core.UpgradeCluster(cmd.Context(), core.UpgradeClusterArgs{
				SkipPRWorkflow: skipPRWorkflow,

				NewKubernetesVersion: targetK8sVersion,

				CloudSpecificUpdates: cloudSpecificUpdates,
			})

		case constants.CloudProviderBYOH:
			// BYOH replaces each node with a fresh install of the new version's bundle, one host at
			// a time.
			core.UpgradeBYOHCluster(cmd.Context(), skipPRWorkflow)

		case constants.CloudProviderLocal:
			// k0s upgrades in place. A K3D cluster keeps the image it was created with.
			assert.Assert(cmd.Context(), config.LocalK0sEnabled(),
				"Cluster upgrade isn't supported for a Local K3D cluster. Delete it and bootstrap again instead",
			)
			core.UpgradeLocalK0sCluster(cmd.Context())

		default:
			assert.Assert(cmd.Context(), false,
				"Cluster upgrade isn't supported for the "+globals.CloudProviderName+" provider",
			)
		}
	},
}

var skipPRWorkflow bool

func init() {
	// Flags.

	UpgradeCmd.PersistentFlags().
		BoolVar(&skipPRWorkflow, constants.FlagNameSkipPRWorkflow, false,
			"Skip the PR workflow and let KubeAid Bootstrap Script push changes directly to the default branch",
		)
}
