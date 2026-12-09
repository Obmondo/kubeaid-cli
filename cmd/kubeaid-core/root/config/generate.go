// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package config

import (
	_ "embed"
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"

	"github.com/Obmondo/kubeaid-cli/pkg/config/clusterdir"
	"github.com/Obmondo/kubeaid-cli/pkg/config/parser"
	"github.com/Obmondo/kubeaid-cli/pkg/config/prompt"
	"github.com/Obmondo/kubeaid-cli/pkg/config/setup"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
)

// SampleConfigFileGeneral / SampleConfigFileSecrets stay embedded — they
// power tooling that still wants the hand-edit template shape (docs
// generation, integration tests that need a stable schema example).
// The `generate` command itself no longer writes them.
var (
	//go:embed templates/general.yaml
	SampleConfigFileGeneral string

	//go:embed templates/secrets.yaml
	SampleConfigFileSecrets string
)

var GenerateCmd = &cobra.Command{
	Use:   "generate",
	Short: "Interactively generate general.yaml and secrets.yaml via the config prompt",
	Long: `Walks through an interactive prompt that collects all required values
(cluster basics, cloud-provider credentials, vSwitch / Hetzner Robot
hosts when applicable, Git / KubeAid fork URLs, etc.) and writes the
resulting general.yaml and secrets.yaml under --configs-directory.

cluster bootstrap consumes the files produced here; run config generate
first, review the output, then bootstrap.`,

	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()

		// Before any question, including the cluster picker below.
		dockerErr := prompt.CheckRequirements(ctx)

		clusterName, err := resolveTargetCluster()
		if err != nil {
			return fmt.Errorf("resolving which cluster to configure: %w", err)
		}

		// 0700, matching obmondo.Write: this directory holds secrets.yaml,
		// and the same location should not be group-traversable or not
		// depending on which command happened to create it.
		if err := os.MkdirAll(globals.ConfigsDirectory, 0o700); err != nil {
			return fmt.Errorf("creating configs directory %s: %w", globals.ConfigsDirectory, err)
		}

		// An existing config is not an error: the prompt offers to load it
		// as the pre-filled starting point (or start fresh), and only
		// rewrites the files after the final confirm.
		// Where it actually wrote, which is not necessarily where it started:
		// starting fresh replaces the cluster name, and a replaced name moves
		// the files. Printing the directory we picked would send the operator
		// to the config they chose to leave alone.
		written, err := prompt.ConfigFromPrompt(globals.ConfigsDirectory, clusterName, dockerErr)
		if err != nil {
			return fmt.Errorf("config generation didn't finish: %w", err)
		}

		// The run knows its home now, so the log moves in — judged from
		// where the files actually went, since the prompt may have renamed
		// the cluster and a replaced name moves the files.
		setup.RelocateLogFile(ctx, clusterdir.LogsDirForConfigs(written.ConfigsDirectory))

		printNextStep(written.ConfigsDirectory, written.ClusterName)
		return nil
	},
}

// Indirected so resolveTargetCluster is testable: huh needs a TTY.
var askTargetCluster = promptTargetCluster

// resolveTargetCluster points globals.ConfigsDirectory at where this run's
// config should be written, and returns the cluster name when the per-cluster
// convention was used ("" when it was not).
//
// Precedence: an explicit --configs-directory wins (that directory is also
// where the run's outputs land), then --cluster-name, then the interactive
// cluster picker. Nothing in the working directory is ever picked up
// implicitly.
func resolveTargetCluster() (string, error) {
	if !parser.UsingDefaultConfigsDirectory() {
		return "", nil
	}

	if globals.ClusterName != "" {
		directory, err := clusterdir.For(globals.ClusterName)
		if err != nil {
			return "", err
		}
		globals.ConfigsDirectory = directory
		return globals.ClusterName, nil
	}

	name, err := askTargetCluster()
	if err != nil {
		return "", err
	}

	directory, err := clusterdir.For(name)
	if err != nil {
		return "", err
	}
	globals.ConfigsDirectory = directory

	return name, nil
}

// newClusterOptionValue marks the "+ new cluster" entry in the picker.
//
// Deliberately not "": huh's Options() positions the cursor by comparing each
// option's value against whatever the accessor already holds, and an accessor
// with no value yet reads as the zero string. An empty sentinel therefore
// matched this entry, and Options() parks the scroll offset on the match — so
// the saved clusters started off-screen above it, and only appeared once a
// keypress recomputed the offset.
const newClusterOptionValue = "\x00new-cluster"

// promptTargetCluster asks which cluster this config is for.
//
// A picker is appropriate here in a way it is not for the cluster commands:
// `config generate` is already interactive, and choosing wrong pre-fills a
// form the operator then reviews rather than creating cloud infrastructure.
func promptTargetCluster() (string, error) {
	existing := clusterdir.List()
	if len(existing) == 0 {
		return askNewClusterName()
	}

	options := make([]huh.Option[string], 0, len(existing)+1)
	for _, name := range existing {
		options = append(options, huh.NewOption(name, name))
	}
	options = append(options, huh.NewOption("+ new cluster", newClusterOptionValue))

	choice := existing[0]
	err := ui.NewForm(
		huh.NewGroup(
			huh.NewSelect[string]().
				Title("Which cluster is this config for?").
				Description("Configs live under ~/.config/kubeaid-cli/<cluster>/configs.").
				// Value before Options, which is what fixes the first frame:
				// Options() is where the cursor and the scroll offset are both
				// derived from the accessor, so the starting value has to be
				// in place by then. Set afterwards, it moved the cursor and
				// left the offset behind, and the list only straightened out
				// once a keypress recomputed it.
				Value(&choice).
				Options(options...),
		),
	).Run()
	if err != nil {
		return "", err
	}

	if choice == newClusterOptionValue {
		return askNewClusterName()
	}
	return choice, nil
}

func askNewClusterName() (string, error) {
	var name string
	err := ui.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("Cluster name").
				Description("Names the config directory, and is what --cluster-name takes later.").
				Value(&name).
				// The strict new-cluster rule, not clusterdir's looser
				// directory gate: this name is about to become a Kubernetes
				// object name, and the config prompt one screen later
				// validates it with this same rule — accepting more here
				// would walk the operator into a dead end.
				Validate(func(input string) error {
					return prompt.ClusterName(strings.TrimSpace(input))
				}),
		),
	).Run()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(name), nil
}

// printNextStep spells out the command that consumes what was just written.
func printNextStep(configsDirectory, clusterName string) {
	fmt.Fprintln(os.Stderr, lipgloss.NewStyle(). //nolint:forbidigo
							Border(lipgloss.RoundedBorder()).
							Padding(0, 1).
							Render(lipgloss.JoinVertical(
			lipgloss.Left,
			lipgloss.NewStyle().Bold(true).Render("✓ Config written"),
			"",
			"  "+configsDirectory,
			"",
			lipgloss.NewStyle().Faint(true).Render("Next:"),
			"  "+nextStepCommand(configsDirectory, clusterName),
		)))
}

// nextStepCommand is the bootstrap command for the config just written.
// clusterName is "" when the operator chose the directory, which bootstrap
// only finds with --configs-directory. Otherwise --cluster-name is added only
// when several clusters have a config: with just this one, bootstrap picks it.
func nextStepCommand(configsDirectory, clusterName string) string {
	command := "kubeaid-cli cluster bootstrap"
	if clusterName == "" {
		return command + " --" + constants.FlagNameConfigsDirectory + " " + utils.ShellQuote(configsDirectory)
	}
	if len(clusterdir.List()) > 1 {
		return command + " --" + constants.FlagNameClusterName + " " + clusterName
	}
	return command
}
