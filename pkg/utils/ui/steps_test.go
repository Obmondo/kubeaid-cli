// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/assert"
)

func TestRenderSteps(t *testing.T) {
	out := RenderSteps([]Step{
		{Text: "Add the key."},
		{Text: "Bootstrap:", Commands: []string{"kubeaid-cli cluster bootstrap"}, Notes: []string{"Merge the PR."}},
		{Text: "Status:", Commands: []string{"kubeaid-cli cluster status"}},
	})
	assert.Equal(t, "Next steps\n"+
		"  1. Add the key.\n\n"+
		"  2. Bootstrap:\n\n       kubeaid-cli cluster bootstrap\n\n     Merge the PR.\n\n"+
		"  3. Status:\n\n       kubeaid-cli cluster status\n\n", out)
}

func TestRenderBox(t *testing.T) {
	box := RenderBox("Review your config", Accent, "  Cluster", "    Name:  test")
	assert.Equal(t, "╭────────────────────╮\n"+
		"│ Review your config │\n"+
		"│                    │\n"+
		"│   Cluster          │\n"+
		"│     Name:  test    │\n"+
		"╰────────────────────╯", box)
}

// A long value wraps under itself, not back at the start of the line.
func TestHang(t *testing.T) {
	assert.Equal(t, "Repo: short", Hang("Repo: ", "short", 30))
	assert.Equal(t, "Repo: aaaaaaaaaa \n      bbbbbbbbbb ", Hang("Repo: ", "aaaaaaaaaa bbbbbbbbbb", 17))
	assert.Equal(t, "Repo: aaaaaaaaaa bbbbbbbbbb", Hang("Repo: ", "aaaaaaaaaa bbbbbbbbbb", 0), "unknown width: as it is")
}

// Piped output gets the text alone; a terminal gets the hyperlink.
func TestLink(t *testing.T) {
	orig := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(orig) })

	lipgloss.SetColorProfile(termenv.Ascii)
	assert.Equal(t, "Setup guide", Link("https://example.com/setup", "Setup guide"))

	lipgloss.SetColorProfile(termenv.TrueColor)
	link := Link("https://example.com/setup", "Setup guide")
	assert.True(t, strings.HasPrefix(link, "\x1b]8;;https://example.com/setup\x1b\\"))
	assert.True(t, strings.HasSuffix(link, "\x1b]8;;\x1b\\"))
	assert.Contains(t, link, "Setup guide")
}
