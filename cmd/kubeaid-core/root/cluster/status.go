// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/core"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
)

var StatusCmd = &cobra.Command{
	Use: "status",

	Short: "Show the cluster's nodes, ArgoCD apps, certificates and kubeconfig path",

	Long: `Reads the cluster with the kubeconfig bootstrap wrote for it, and shows:

  - the nodes, and whether they're Ready
  - the ArgoCD apps, and whether they're Synced and Healthy (the ones that aren't come first)
  - the cert-manager certificates, whether they're Ready and when they expire
  - the kubeconfig path

It still reads general.yaml first, like every cluster command, so it needs the cluster's config
directory (--configs-directory or --cluster-name) even with --kubeconfig. Without --kubeconfig,
the kubeconfig is the one bootstrap wrote under that directory's outputs.

It exits non-zero only when it can't read the cluster, not when something in it is unhealthy.
Use backup status for backups.`,

	Args: cobra.NoArgs,

	Run: func(cmd *cobra.Command, args []string) {
		ctx := cmd.Context()

		assert.Assert(ctx,
			statusOutputFormat == "" || statusOutputFormat == "json",
			fmt.Sprintf("invalid --%s value %q: only \"json\" is supported",
				constants.FlagNameOutput, statusOutputFormat),
		)

		core.ClusterStatus(ctx, statusKubeconfig, statusOutputFormat)
	},
}

var statusOutputFormat,
	statusKubeconfig string

func init() {
	StatusCmd.Flags().
		StringVarP(&statusOutputFormat, constants.FlagNameOutput, "o", "",
			`Output format. Only "json" is supported; omit for human-readable output`,
		)

	StatusCmd.Flags().
		StringVar(&statusKubeconfig, "kubeconfig", "",
			"Kubeconfig to read the cluster with. Default: the one bootstrap wrote for this cluster. "+
				"The cluster's config directory is still needed",
		)
}
