// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"
)

// Step is one entry in a numbered "Next steps" list.
type Step struct {
	Text string
	// Body lines go under the text as they are, with their own indent and colours.
	Body []string
	// Commands each go on their own line, outside any box, so copying one picks up nothing else.
	Commands []string
	// Notes are faint lines under the commands.
	Notes []string
}

// RenderDoneBox is a green-bordered box with a tick, a bold title and the lines under it.
func RenderDoneBox(title string, lines ...string) string {
	return RenderBox(lipgloss.NewStyle().Bold(true).Foreground(Success).Render("✓ "+title), Success, lines...)
}

// RenderBox is a rounded box with border in the given colour, title as its first line and lines
// under it. It's as wide as its content, and wraps lines that wouldn't fit the terminal.
func RenderBox(title string, border lipgloss.TerminalColor, lines ...string) string {
	style := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(border).Padding(0, 1)
	content := lipgloss.JoinVertical(lipgloss.Left, append([]string{title, ""}, lines...)...)
	// The border takes 2 columns and the padding 2 more.
	if width := TerminalWidth(); width > 0 && lipgloss.Width(content)+4 > width {
		style = style.Width(width - 2)
	}
	return style.Render(content)
}

// BoxContentWidth is how wide a box's lines can be in this terminal, 0 when that's unknown.
func BoxContentWidth() int {
	if width := TerminalWidth(); width > 4 {
		return width - 4
	}
	return 0
}

// TerminalWidth is stdout's width in columns, 0 when it isn't a terminal.
func TerminalWidth() int {
	width, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		return 0
	}
	return width
}

// Hang is prefix and text, with text wrapped to fit width and its later lines lined up under its
// first, so a long value stays in its column. A width of 0 or less leaves the line as it is.
func Hang(prefix, text string, width int) string {
	textWidth := width - lipgloss.Width(prefix)
	if width <= 0 || lipgloss.Width(text) <= textWidth || textWidth < 10 {
		return prefix + text
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, prefix, lipgloss.NewStyle().Width(textWidth).Render(text))
}

// RenderSteps is the "Next steps" heading and the numbered steps.
func RenderSteps(steps []Step) string {
	var w strings.Builder
	fmt.Fprintln(&w, Heading("Next steps"))
	for i, step := range steps {
		fmt.Fprintf(&w, "  %s %s\n", Heading(fmt.Sprintf("%d.", i+1)), step.Text)
		if len(step.Body) > 0 {
			fmt.Fprintln(&w)
			for _, line := range step.Body {
				fmt.Fprintln(&w, line)
			}
		}
		if len(step.Commands) > 0 {
			fmt.Fprintln(&w)
			for _, command := range step.Commands {
				fmt.Fprintln(&w, "       "+Command(command))
			}
			fmt.Fprintln(&w)
		}
		for _, note := range step.Notes {
			fmt.Fprintln(&w, "     "+faintStyle.Render(note))
		}
		// Every step ends on a blank line, so a long one without commands doesn't run into the next.
		if len(step.Commands) == 0 || len(step.Notes) > 0 {
			fmt.Fprintln(&w)
		}
	}
	return w.String()
}
