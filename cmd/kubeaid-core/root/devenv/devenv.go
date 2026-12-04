// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package devenv

import (
	"fmt"

	"github.com/spf13/cobra"

	configSetup "github.com/Obmondo/kubeaid-cli/pkg/config/setup"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/utils"
)

var DevenvCmd = &cobra.Command{
	Use:   "devenv",
	Short: "Manage the local development environment (i.e. the K3D management cluster)",

	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()

		if err := configSetup.Prepare(ctx); err != nil {
			return fmt.Errorf("preparing config files: %w", err)
		}
		if err := utils.InitTempDir(ctx); err != nil {
			return fmt.Errorf("initializing temp dir: %w", err)
		}
		return nil
	},
}

var managementClusterName string

func init() {
	// Subcommands.
	DevenvCmd.AddCommand(CreateCmd)

	// Flags.

	DevenvCmd.PersistentFlags().
		StringVar(&managementClusterName,
			constants.FlagNameManagementClusterName,
			"",
			"Name of the local K3D management cluster. When omitted, defaults to "+
				constants.ManagementClusterNamePrefix+"<cluster-name> (from general.yaml)",
		)
}
