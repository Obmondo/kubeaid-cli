// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log/slog"

	"github.com/spf13/cobra"

	kubeaidCoreRoot "github.com/Obmondo/portlibre/cmd/kubeaid-core/root"
	_ "github.com/Obmondo/portlibre/internal/termsetup"
	"github.com/Obmondo/portlibre/pkg/utils/failure"
)

// buildRootCmd assembles the portlibre command tree: the shared
// kubeaid-core root plus any portlibre-only subcommands.
func buildRootCmd() *cobra.Command {
	rootCmd := kubeaidCoreRoot.RootCmd
	rootCmd.Use = "portlibre"

	return rootCmd
}

func main() {
	//nolint:reassign
	// By default, parent's PersistentPreRun gets overridden by a child's PersistentPreRun.
	// We want to disable this overriding behaviour and chain all the PersistentPreRuns.
	// REFERENCE : https://github.com/spf13/cobra/pull/2044.
	cobra.EnableTraverseRunHooks = true

	err := buildRootCmd().Execute()
	if err != nil {
		slog.Error(err.Error())
		failure.Exit()
	}
}
