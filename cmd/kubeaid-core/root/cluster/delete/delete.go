// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package delete

import (
	"github.com/spf13/cobra"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/core"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
)

var DeleteCmd = &cobra.Command{
	Use: "delete",

	Short: "Delete a KubeAid managed K8s cluster (main, or the local K3D management cluster)",
}

var yes bool

func init() {
	// Subcommands.
	DeleteCmd.AddCommand(MainCmd)
	DeleteCmd.AddCommand(ManagementCmd)

	// Flags.
	DeleteCmd.PersistentFlags().BoolVarP(&yes, constants.FlagNameYes, "y", false,
		"Delete without asking. Without a terminal, nothing is deleted unless this is set")
}

func deleteClusterArgs(cmd *cobra.Command) core.DeleteClusterArgs {
	// Inherited from the cluster command.
	managementClusterName, err := cmd.Flags().GetString(constants.FlagNameManagementClusterName)
	assert.AssertErrNil(cmd.Context(), err, "Failed reading the --"+constants.FlagNameManagementClusterName+" flag")

	return core.DeleteClusterArgs{
		ManagementClusterName: managementClusterName,
		Yes:                   yes,
	}
}
