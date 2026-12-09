// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"context"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/kubeaid-cli/pkg/config/parser"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
)

// The end-to-end regression lives in cmd/kubeaid-cli/main_test.go, which drives
// the real binary. These cover the wiring that test cannot see: which commands
// the guard answers for, and that no command quietly falls outside it.

// A subcommand of bootstrap reaches bootstrap's hook too, so it inherits
// bootstrap's own preparation. Comparing one pointer instead of walking the
// chain would hand it back the ordering this guard exists to fix.
func TestSubcommandsOfBootstrapArePreparedByBootstrap(t *testing.T) {
	child := &cobra.Command{Use: "child"}
	BootstrapCmd.AddCommand(child)
	t.Cleanup(func() { BootstrapCmd.RemoveCommand(child) })

	assert.True(t, preparedByCommand(child))
	assert.True(t, preparedByCommand(BootstrapCmd))
	assert.False(t, preparedByCommand(ClusterCmd))
}

// Anything the guard does not answer for is prepared by ClusterCmd's hook, so
// it must not also prepare itself — that runs the whole parse, secret-filling
// and bare-metal SSH check twice. Walks the full subtree: `delete` already has
// grandchildren.
func TestCommandsOutsideTheGuardDoNotPrepareThemselves(t *testing.T) {
	var walk func(parent *cobra.Command)
	walk = func(parent *cobra.Command) {
		for _, cmd := range parent.Commands() {
			if !preparedByCommand(cmd) {
				assert.Nil(t, cmd.PersistentPreRun,
					"%s prepares itself but is not covered by preparedByCommand, so it is prepared twice",
					cmd.CommandPath())
				assert.Nil(t, cmd.PersistentPreRunE,
					"%s prepares itself but is not covered by preparedByCommand, so it is prepared twice",
					cmd.CommandPath())
			}

			walk(cmd)
		}
	}

	walk(ClusterCmd)
}

// Only bootstrap refuses an end-of-life K8s version, or one key for both pushing
// and ArgoCD. The other commands act on clusters that may have fallen behind, and
// must still upgrade, recover or delete them.
func TestOnlyBootstrapSetsRejectFlags(t *testing.T) {
	tests := []struct {
		name string
		hook func(*cobra.Command, []string) error
		want bool
	}{
		{name: "bootstrap", hook: BootstrapCmd.PersistentPreRunE, want: true},
		{name: "other cluster commands", hook: ClusterCmd.PersistentPreRunE, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			originalRejectEOL := parser.RejectEOLK8sVersion
			originalRejectShared := parser.RejectSharedGitKey
			originalConfigsDirectory := globals.ConfigsDirectory
			t.Cleanup(func() {
				parser.RejectEOLK8sVersion = originalRejectEOL
				parser.RejectSharedGitKey = originalRejectShared
				globals.ConfigsDirectory = originalConfigsDirectory
			})
			parser.RejectEOLK8sVersion = false
			parser.RejectSharedGitKey = false

			// Empty, so preparing stops at "config files not found" before parsing.
			globals.ConfigsDirectory = t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())

			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())

			require.ErrorContains(t, tc.hook(cmd, nil), "config files not found")
			assert.Equal(t, tc.want, parser.RejectEOLK8sVersion)
			assert.Equal(t, tc.want, parser.RejectSharedGitKey)
		})
	}
}
