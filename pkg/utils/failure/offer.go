// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package failure

import (
	"errors"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"

	"github.com/Obmondo/clusteraid/pkg/globals"
	"github.com/Obmondo/clusteraid/pkg/utils/failure/webtee"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

const issuesURL = "https://github.com/Obmondo/clusteraid/issues/new"

// noReportPromptEnv turns the question off, for automation that runs clusteraid in a terminal.
const noReportPromptEnv = "KUBEAID_CLI_NO_FAILURE_REPORT"

// isInteractive says whether someone is at a terminal to ask: not in CI, not when the question is
// turned off, and only with a terminal on both input and error output. Tests swap it.
var isInteractive = func() bool {
	if os.Getenv(noReportPromptEnv) != "" || os.Getenv("CI") != "" {
		return false
	}
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}

var (
	successStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	errorStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

type choice int

const (
	dontSend choice = iota
	sendIt
	showReport
)

// offerReport saves this run's failure report and, at a terminal, offers to send it. Nothing is
// sent unless the user picks "Send it".
func offerReport() {
	// Reporting must never get in the way of exiting with the original error.
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "Couldn't build the failure report: %v\n", r)
		}
	}()

	report := buildReport()
	if report == nil {
		return
	}
	reportPath := saveReport(report)

	// A config mistake isn't a bug: the error already says what to fix.
	if configMistake.Load() {
		if reportPath != "" {
			fmt.Fprintf(os.Stderr, "Failure report: %s\n", displayPath(reportPath))
		}
		return
	}

	// Without a terminal there's no one to ask.
	if !isInteractive() {
		if reportPath != "" {
			fmt.Fprintf(os.Stderr, "Failure report: %s\nTo report this failure, open an issue and attach it: %s\n",
				displayPath(reportPath), issuesURL)
		}
		return
	}

	fmt.Fprint(os.Stderr, renderSummary(report, reportPath))

	if !askToSend(report) {
		fmt.Fprintln(os.Stderr, "Not sent.")
		pointToIssues(reportPath)
		return
	}

	email, ok := askEmail()
	if !ok {
		fmt.Fprintln(os.Stderr, "Not sent.")
		pointToIssues(reportPath)
		return
	}
	report.Email = email

	fmt.Fprintln(os.Stderr, "Sending the report...")
	reportID, err := send(report)
	if err != nil {
		fmt.Fprintln(os.Stderr, errorStyle.Render("✗ Couldn't send the report: "+err.Error()+"."))
		pointToIssues(reportPath)
		return
	}
	fmt.Fprintln(os.Stderr, successStyle.Render("✓ Sent. Thank you!")+" Report ID: "+reportID)
	fmt.Fprintf(os.Stderr, "  Mention it if you open an issue: %s\n", issuesURL)
}

// pointToIssues says how to report the failure by hand, when there's a saved report to attach.
func pointToIssues(reportPath string) {
	if reportPath != "" {
		fmt.Fprintf(os.Stderr, "  To report it yourself, open an issue and attach the full report: %s\n", issuesURL)
	}
}

// renderSummary is what's shown before asking: a box with enough to recognise the failure, then
// where the full report is. The path stays out of the box, which would otherwise widen to fit it.
func renderSummary(report *webtee.FailureReport, reportPath string) string {
	lines := []string{
		"Sorry, this run failed. A report helps the KubeAid project",
		"find and fix it. Nothing is sent unless you choose to send it.",
		"",
		row("Version", report.GetVersion()+", "+report.GetOs()+"/"+report.GetArch()),
		row("Command", report.GetCommand()),
	}
	if report.GetProvider() != "" {
		lines = append(lines, row("Provider", report.GetProvider()))
	}
	if report.GetStep() != "" {
		lines = append(lines, row("Step", truncateLine(report.GetStep())))
	}
	lines = append(lines,
		row("Error", truncateLine(report.GetError())),
		"",
		"Secrets we recognise, and your home directory, are left out.",
		"Host names, IPs, repo URLs and cluster names stay in.",
		"To fix it, we may quote it in a public GitHub issue,",
		"without your email. Look at the full report first.",
	)
	for i, line := range lines {
		lines[i] = " " + line
	}

	summary := ui.RenderNextStepsBox("clusteraid failed", lines)
	if reportPath != "" {
		summary += "Full report: " + displayPath(reportPath) + "\n\n"
	}
	return summary
}

func row(name, value string) string {
	return fmt.Sprintf("  %-9s %s", name, value)
}

// truncateLine keeps the first line of text, cut to fit the summary box.
func truncateLine(text string) string {
	const width = 60
	line, _, more := strings.Cut(text, "\n")
	if len([]rune(line)) > width {
		return string([]rune(line)[:width-3]) + "..."
	}
	if more {
		return line + " ..."
	}
	return line
}

// promptTimeout ends an unanswered prompt as "Don't send", so a run on a terminal nobody is
// watching still exits.
const promptTimeout = 5 * time.Minute

// newPrompt is a form drawn on stderr, like the summary box, so it shows even when stdout is
// redirected.
func newPrompt(field huh.Field) *huh.Form {
	return ui.NewForm(huh.NewGroup(field)).WithOutput(os.Stderr).WithTimeout(promptTimeout)
}

// askToSend asks whether to send the report, and shows it in full first if asked to. Cancelling
// or not answering counts as "Don't send".
func askToSend(report *webtee.FailureReport) bool {
	shown := false
	for {
		options := []huh.Option[choice]{huh.NewOption("Send it", sendIt)}
		if !shown {
			options = append(options, huh.NewOption("Show me the full report first", showReport))
		}
		options = append(options, huh.NewOption("Don't send", dontSend))

		// Value before Options: the other way round, huh scrolls the list and hides an option.
		answer := dontSend
		err := newPrompt(
			huh.NewSelect[choice]().
				Title("Send this report to the KubeAid project?").
				Value(&answer).
				Options(options...),
		).Run()
		if err != nil {
			return false
		}
		if answer != showReport {
			return answer == sendIt
		}

		fmt.Fprintln(os.Stderr, "\n"+reportText(report))
		shown = true
	}
}

// askEmail asks for an optional email address. ok is false when the user cancelled, which means
// they no longer want to send the report.
func askEmail() (email string, ok bool) {
	err := newPrompt(
		huh.NewInput().
			Title("Your email, if you'd like to hear back (optional)").
			Description("Only used to ask about this failure and to tell you when it's fixed. " +
				"It's never made public. Leave it empty to stay anonymous.").
			Value(&email).
			Validate(validateEmail),
	).Run()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(email), true
}

func validateEmail(email string) error {
	email = strings.TrimSpace(email)
	if email == "" {
		return nil
	}
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 254 {
		return errors.New("that doesn't look like an email address")
	}
	return nil
}

// saveReport writes the report next to the run's log file, and returns its path, or "" when
// there's no log file or the write fails.
func saveReport(report *webtee.FailureReport) string {
	if globals.LogFilePath == "" {
		return ""
	}
	reportPath := strings.TrimSuffix(globals.LogFilePath, ".log") + "-failure-report.txt"
	if err := os.WriteFile(reportPath, []byte(reportText(report)), 0o600); err != nil {
		return ""
	}
	return reportPath
}

// displayPath shows path with ~ for the home directory.
func displayPath(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || len(home) <= 1 {
		return path
	}
	if rel, err := filepath.Rel(home, path); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.Join("~", rel)
	}
	return path
}
