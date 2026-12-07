// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package delete

import (
	"github.com/spf13/cobra"

	"github.com/Obmondo/kubeaid-cli/pkg/core"
)

var ManagementCmd = &cobra.Command{
	Use: "management",

	Short: "Delete the K3D based local management cluster (used to bootstrap your KubeAid managed main cluster), after asking",

	Run: func(cmd *cobra.Command, args []string) {
		core.DeleteManagementCluster(cmd.Context(), deleteClusterArgs(cmd))
	},
}
