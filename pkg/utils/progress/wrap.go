// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package progress

import (
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"
)

// RenderedLineCount returns the number of terminal rows the rendered
// block currently occupies, accounting for line wrapping at the
// detected terminal width. Use it as the argument to "\033[<N>F" (cursor
// up + clear) so the wipe lands exactly on the start of what was
// printed last time, even after the operator has resized (e.g. tmux
// split, font-size change, full-window resize) mid-render.
//
// `strings.Count(block, "\n")` alone is wrong on resize: the count is
// the number of logical newlines in the printed string, but the
// terminal may have wrapped each long line to 2+ rows. Cursor-up by
// the logical count then lands inside the previous block — the next
// render appends below it, accumulating ghost headers each tick
// (visible signature: empty "Resource | Phase | Status" rows stacking
// under a footer that keeps moving).
//
// Width detection falls back to logical-newline counting when stdout
// isn't a terminal or term.GetSize fails — same behaviour as before
// in non-interactive contexts (CI logs, redirected output).
func RenderedLineCount(block string) int {
	return renderedLineCount(block, os.Stdout)
}

// renderedLineCount is RenderedLineCount for the terminal on file.
func renderedLineCount(block string, file *os.File) int {
	width, _, err := term.GetSize(int(file.Fd()))
	if err != nil || width <= 0 {
		return strings.Count(block, "\n")
	}

	lines := strings.Split(block, "\n")
	// Strip the trailing empty element when block ends with "\n" so
	// the count reflects rows printed, not split fragments.
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}

	rows := 0
	for _, line := range lines {
		visible := lipgloss.Width(line)
		if visible == 0 {
			rows++
			continue
		}
		// Ceiling division — a line whose visible width exceeds the
		// terminal width wraps to ceil(visible/width) rows.
		rows += (visible + width - 1) / width
	}
	return rows
}

// EraseBlock clears block, which was just printed to stderr, by moving the cursor up the rows it took.
// A saved cursor position (\033[s) is lost when the block scrolls the screen, which leaves half a box
// behind. It does nothing when stderr isn't a terminal.
func EraseBlock(block string) {
	if !term.IsTerminal(int(os.Stderr.Fd())) {
		return
	}
	// Measured on stderr, where the block went: stdout may be redirected.
	if rows := renderedLineCount(block, os.Stderr); rows > 0 {
		fmt.Fprintf(os.Stderr, "\033[%dF\033[J", rows)
	}
}
