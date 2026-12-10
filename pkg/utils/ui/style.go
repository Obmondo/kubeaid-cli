// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// One palette for every screen, each colour with a shade for light and for dark terminals.
var (
	// Accent is the pink the forms draw the focused field in: headings, step numbers, box borders.
	Accent = lipgloss.AdaptiveColor{Light: "#C026D3", Dark: "#F780E2"}
	// Success marks what finished: the tick and border of a done box.
	Success = lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"}
	// CommandColour makes a command stand out from the text around it.
	CommandColour = lipgloss.AdaptiveColor{Light: "#0E7490", Dark: "#67E8F9"}
	// LinkColour is for docs links.
	LinkColour = lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#7AA2F7"}
	// WarningColour is for anything to watch out for.
	WarningColour = lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"}
	// ErrorColour is for what failed.
	ErrorColour = lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#F87171"}
	// LabelColour dims labels, so the values next to them stand out.
	LabelColour = lipgloss.AdaptiveColor{Light: "244", Dark: "245"}
)

var (
	headingStyle = lipgloss.NewStyle().Bold(true).Foreground(Accent)
	commandStyle = lipgloss.NewStyle().Foreground(CommandColour)
	// No underline: lipgloss underlines rune by rune, leaving gaps under the spaces.
	linkStyle    = lipgloss.NewStyle().Foreground(LinkColour)
	warningStyle = lipgloss.NewStyle().Foreground(WarningColour)
	labelStyle   = lipgloss.NewStyle().Foreground(LabelColour)
	faintStyle   = lipgloss.NewStyle().Faint(true)
)

// Heading is a section heading.
func Heading(text string) string { return headingStyle.Render(text) }

// Command is a command line, coloured so it stands out.
func Command(text string) string { return commandStyle.Render(text) }

// Warning is a line to watch out for.
func Warning(text string) string { return warningStyle.Render(text) }

// Label is a field's label, dimmed so its value stands out.
func Label(text string) string { return labelStyle.Render(text) }

// Field is "label  value", the label padded to width and dimmed.
func Field(label string, width int, value string) string {
	return labelStyle.Render(label+strings.Repeat(" ", max(width-len(label), 1))) + value
}

// Link is text that opens url on Ctrl/Cmd+click, as an OSC 8 terminal hyperlink, coloured like a link.
// A terminal without hyperlink support shows just the text. Without colour, stdout isn't a terminal
// (a pipe, a CI log), so it's the text alone: the link codes would land in the output as they are.
func Link(url, text string) string {
	if lipgloss.ColorProfile() == termenv.Ascii {
		return text
	}
	return "\x1b]8;;" + url + "\x1b\\" + linkStyle.Render(text) + "\x1b]8;;\x1b\\"
}
