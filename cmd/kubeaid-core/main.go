// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log/slog"

	"github.com/spf13/cobra"

	"github.com/Obmondo/kubeaid-cli/cmd/kubeaid-core/root"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/failure"
)

func main() {
	//nolint:reassign
	// By default, parent's PersistentPreRun gets overridden by a child's PersistentPreRun.
	// We want to disable this overriding behaviour and chain all the PersistentPreRuns.
	// REFERENCE : https://github.com/spf13/cobra/pull/2044.
	cobra.EnableTraverseRunHooks = true

	err := root.RootCmd.Execute()
	if err != nil {
		slog.Error(err.Error())
		failure.Exit()
	}
}
