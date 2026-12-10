// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package git

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	goGit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"golang.org/x/term"

	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/forge"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
)

// prForge is the part of a forge CLI the PR wait uses.
type prForge interface {
	CLI() string
	ForgeName() string
	PRWord() string
	OpenPR(ctx context.Context, base, head, title, body string) (*forge.PR, error)
	MergePR(ctx context.Context, pr *forge.PR) error
	PRState(ctx context.Context, pr *forge.PR) (forge.PRState, error)
}

// Swapped in tests, so they don't depend on this machine's CLIs or ask on a TTY.
var (
	detectPRForge = func(ctx context.Context, repoURL string) prForge {
		if client := forge.Detect(ctx, repoURL); client != nil {
			return client
		}
		return nil
	}
	askMergeHere = askMergeHereOnTTY
)

var warningStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))

// errPRClosed stops the wait: a closed pull request never merges by itself.
var errPRClosed = errors.New("closed without merging")

const prBody = "Opened by kubeaid-cli. Merge it, and kubeaid-cli carries on."

// waitForPRWithForgeCLI opens the pull request with the operator's forge CLI,
// then merges it right away or waits while the operator merges it on the forge.
// Asking the forge costs no YubiKey touch, so this polls with the SSH agent too.
//
// It returns false when the CLI can't open the pull request, so the caller falls
// back to the link.
func waitForPRWithForgeCLI(ctx context.Context, cli prForge, base, head, title string) bool {
	bar := progress.FromCtx(ctx)

	pr, err := cli.OpenPR(ctx, base, head, title, prBody)
	if err != nil {
		slog.WarnContext(ctx, "Couldn't open the "+cli.PRWord()+" with "+cli.CLI()+"; showing its link instead",
			slog.String("error", err.Error()))
		return false
	}
	bar.Substep(fmt.Sprintf("Opened %s %s", cli.PRWord(), pr.URL))

	bar.PauseForInput()
	mergeHere, err := askMergeHere(cli, pr)
	bar.Resume()
	assert.AssertErrNil(ctx, err, "Stopped waiting for the "+cli.PRWord())

	if mergeHere {
		err := cli.MergePR(ctx, pr)
		if err == nil {
			bar.Substep(fmt.Sprintf("Merged the %s with %s", cli.PRWord(), cli.CLI()))
			return true
		}
		bar.Pause()
		fmt.Fprintln(os.Stderr, warningStyle.Render(fmt.Sprintf("  ⚠ %s couldn't merge it: %s. Merge it on %s instead.",
			cli.CLI(), err, cli.ForgeName())))
		bar.Resume()
	}

	merged := func() (bool, error) {
		state, err := cli.PRState(ctx, pr)
		if err != nil {
			return false, err
		}
		if state == forge.PRClosed {
			return false, errPRClosed
		}
		return state == forge.PRMerged, nil
	}

	err = pollWithMergeBox(ctx, "Merge the "+cli.PRWord()+" on "+cli.ForgeName()+":", pr.URL, merged)
	switch {
	case errors.Is(err, errPRClosed):
		assert.AssertErrNil(ctx, err, fmt.Sprintf(
			"The %s was closed without merging. Reopen and merge it, or run this again to open a new one: %s",
			cli.PRWord(), pr.URL))
	case errors.Is(err, forge.ErrRefused):
		assert.AssertErrNil(ctx, err, fmt.Sprintf(
			"%s can't read the %s any more. Check its login with `%s`, then run this again: %s",
			cli.CLI(), cli.PRWord(), loginCheckCommand(cli.CLI()), pr.URL))
	}
	assert.AssertErrNil(ctx, err, "Stopped waiting for the "+cli.PRWord())
	return true
}

// loginCheckCommand shows whether the CLI's login still works.
func loginCheckCommand(cli string) string {
	if cli == "tea" {
		return "tea whoami"
	}
	return cli + " auth status"
}

// askMergeHereOnTTY asks whether to merge now. Without a terminal there's no one
// to ask, so it leaves the merge to the operator and waits.
func askMergeHereOnTTY(cli prForge, pr *forge.PR) (bool, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) { //nolint:gosec // a file descriptor fits in an int
		return false, nil
	}
	mergeHere := true
	err := ui.NewForm(huh.NewGroup(mergeHereSelect(cli, pr, &mergeHere))).Run()
	return mergeHere, err
}

// mergeHereSelect sets Value before Options: the other way round, huh scrolls the
// list by one row and hides "Merge it here", the option that's selected.
func mergeHereSelect(cli prForge, pr *forge.PR, mergeHere *bool) *huh.Select[bool] {
	return huh.NewSelect[bool]().
		Title(fmt.Sprintf("Opened %s. Merge it?", pr.URL)).
		Description(fmt.Sprintf("Merging here uses your %s login and a merge commit. "+
			"On %s you can review it first, and this carries on once it's merged.", cli.CLI(), cli.ForgeName())).
		Value(mergeHere).
		Options(
			huh.NewOption("Merge it here with "+cli.CLI(), true),
			huh.NewOption("I'll merge it on "+cli.ForgeName(), false),
		)
}

// repoPRForge is the forge CLI logged in to origin's host, or nil.
func repoPRForge(ctx context.Context, repo *goGit.Repository) prForge {
	originURL, err := originRemoteURL(repo)
	if err != nil {
		return nil
	}
	return detectPRForge(ctx, originURL)
}

// commitPRTitle is the PR title for the commit kubeaid-cli pushed.
func commitPRTitle(repo *goGit.Repository, commitHash plumbing.Hash, branch string) string {
	if commit, err := repo.CommitObject(commitHash); err == nil {
		if title := prTitle(commit.Message); title != "" {
			return title
		}
	}
	return "kubeaid-cli: update " + branch
}

// prTitle is the commit's first line, which says which cluster the change is for.
func prTitle(commitMessage string) string {
	title, _, _ := strings.Cut(strings.TrimSpace(commitMessage), "\n")
	return strings.TrimSpace(title)
}
