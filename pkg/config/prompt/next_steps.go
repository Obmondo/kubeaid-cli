// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"path/filepath"

	"github.com/charmbracelet/lipgloss"

	"github.com/Obmondo/kubeaid-cli/pkg/config/clusterdir"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
)

// NextSteps is the closing screen of config generate: the files written, then what to do before, for and after bootstrap.
func NextSteps(written PromptResult) string {
	box := ui.RenderDoneBox("Config written",
		"  "+filepath.Join(written.ConfigsDirectory, "general.yaml"),
		"  "+filepath.Join(written.ConfigsDirectory, "secrets.yaml")+"  "+
			lipgloss.NewStyle().Faint(true).Render("holds secrets: keep it private"),
	)
	command := func(name string) string {
		return clusterdir.Command(name, written.ConfigsDirectory, written.ClusterName)
	}

	var steps []ui.Step
	// Keys added by hand are worth checking before the long run. Keys a CLI added need no step:
	// bootstrap checks them first anyway, before it creates anything.
	if written.DeployKeysStep != nil {
		them := "they work"
		if written.DeployKeysToAdd == 1 {
			them = "it works"
		}
		steps = append(steps,
			*written.DeployKeysStep,
			ui.Step{Text: "Check " + them + ", without creating anything:", Commands: []string{command("config check")}},
		)
	}
	if written.NetBirdStep != nil {
		steps = append(steps, *written.NetBirdStep)
	}
	// A logged-in gh, tea or glab opens and merges the pull request. Without one, the operator merges it;
	// pushing with the agent, each merge check can need a YubiKey touch, so bootstrap checks on ENTER.
	fallback := "Otherwise it shows a link: merge the pull request there."
	if written.PushWithAgent {
		fallback += " Then press ENTER here."
	}
	steps = append(steps,
		ui.Step{
			Text:     "Bootstrap the cluster:",
			Commands: []string{command("cluster bootstrap")},
			Notes:    []string{"Opens and merges its pull request itself when gh, tea or glab is logged in.", fallback},
		},
		ui.Step{Text: "Once it's up, see how it's doing:", Commands: []string{command("cluster status")}},
	)

	return box + "\n\n" + ui.RenderSteps(steps)
}
