// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"path/filepath"

	"github.com/charmbracelet/lipgloss"

	"github.com/Obmondo/clusteraid/pkg/config/clusterdir"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

// NextSteps is the closing screen of config generate: the files written, then what to do before, for and after bootstrap.
func NextSteps(written PromptResult) string {
	lines := []string{
		"  " + filepath.Join(written.ConfigsDirectory, "general.yaml"),
		"  " + filepath.Join(written.ConfigsDirectory, "secrets.yaml") + "  " +
			lipgloss.NewStyle().Faint(true).Render("holds secrets: keep it private"),
	}
	if len(written.KeysOnRepo) > 0 {
		lines = append(lines, "", "  Deploy keys on "+written.RepoName+":")
		for _, key := range written.KeysOnRepo {
			lines = append(lines, "    "+key)
		}
	}
	if written.AgentNote != "" {
		lines = append(lines, "  "+written.AgentNote)
	}
	box := ui.RenderDoneBox("Config written", lines...)
	command := func(name string) string {
		return clusterdir.Command(name, written.ConfigsDirectory, written.ClusterName)
	}

	var steps []ui.Step
	// Keys added by hand are worth checking before the long run. Keys clusteraid added need no step:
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
	bootstrapNotes := []string{"It shows a link: open the pull request there and merge it, then press ENTER here."}
	if written.GitHubApp {
		bootstrapNotes = []string{
			"It opens and merges its own pull request on GitHub.",
			"If GitHub won't merge it, for example when the branch needs a review, merge it at the link, then press ENTER here.",
		}
	}
	steps = append(steps,
		ui.Step{
			Text:     "Bootstrap the cluster:",
			Commands: []string{command("cluster bootstrap")},
			Notes:    bootstrapNotes,
		},
		ui.Step{Text: "Once it's up, see how it's doing:", Commands: []string{command("cluster status")}},
	)

	return box + "\n\n" + ui.RenderSteps(steps)
}
