// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log/slog"
	"runtime/debug"

	"github.com/spf13/cobra"

	kubeaidCoreRoot "github.com/Obmondo/clusteraid/cmd/kubeaid-core/root"
	_ "github.com/Obmondo/clusteraid/internal/termsetup"
	"github.com/Obmondo/clusteraid/pkg/utils/failure"
)

// buildRootCmd assembles the clusteraid command tree: the shared
// kubeaid-core root plus any clusteraid-only subcommands.
func buildRootCmd() *cobra.Command {
	rootCmd := kubeaidCoreRoot.RootCmd
	rootCmd.Use = "clusteraid"

	return rootCmd
}

func main() {
	//nolint:reassign
	// By default, parent's PersistentPreRun gets overridden by a child's PersistentPreRun.
	// We want to disable this overriding behaviour and chain all the PersistentPreRuns.
	// REFERENCE : https://github.com/spf13/cobra/pull/2044.
	cobra.EnableTraverseRunHooks = true

	// A crash is a bug, so it gets a failure report too. The stack says where it happened.
	defer func() {
		if r := recover(); r != nil {
			slog.Error("clusteraid crashed", slog.Any("panic", r), slog.String("stack", string(debug.Stack())))
			failure.Exit()
		}
	}()

	err := buildRootCmd().Execute()
	if err != nil {
		slog.Error(err.Error())
		failure.Exit()
	}
}
