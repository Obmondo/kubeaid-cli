// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package git

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	goGit "github.com/go-git/go-git/v5"
	goGitConfig "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/forge"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
)

// defaultBranchName is the fork's default branch (e.g. "main") — passed
// in by the caller rather than re-discovered inside this function. The
// caller already called GetDefaultBranchName once during its own setup
// (setup_kubeaid_config.go / upgrade_cluster.go); passing the value
// through avoids a second remote.ListContext call right after the push,
// which over SSH triggers a separate "look up default branch on <fork>"
// YubiKey touch on every commit-push cycle.
func AddCommitAndPushChanges(ctx context.Context,
	repo *goGit.Repository,
	workTree *goGit.Worktree,
	branch string,
	authMethod transport.AuthMethod,
	clusterName string,
	commitMessage string,
	defaultBranchName string,
) plumbing.Hash {
	kubeaidConfigFork := config.ParsedGeneralConfig.Forks.KubeaidConfigFork

	err := workTree.AddGlob(fmt.Sprintf("k8s/%s/*", kubeaidConfigFork.Directory))
	assert.AssertErrNil(ctx, err, "Failed adding changes to git")

	status, err := workTree.Status()
	assert.AssertErrNil(ctx, err, "Failed determining git status")
	slog.InfoContext(ctx, "Determined git status", slog.Any("git-status", status))

	// Skip the whole commit-push-prompt-merge dance when nothing
	// actually changed. Without this guard, AllowEmptyCommits: true
	// would create an empty commit, push it, and surface a noop PR
	// for the operator to merge — exactly the diff-less PR they had
	// to manually close every re-run after our SealedSecret
	// idempotency landed. ZeroHash signals "nothing committed" to
	// the caller; SetupKubeAidConfig short-circuits past
	// WaitUntilPRMerged on that.
	if status.IsClean() {
		slog.InfoContext(ctx, "No changes to commit; skipping push + PR merge")
		return plumbing.ZeroHash
	}

	author, attributedMessage := OperatorAttribution(commitMessage)
	commit, err := commitWithGPGRetry(ctx, workTree, attributedMessage, &goGit.CommitOptions{
		Author: author,
		Signer: CommitSigner(ctx),
		// AllowEmptyCommits stays false (the default) — the
		// IsClean() guard above is the user-facing check; this is
		// belt-and-braces in case status reports clean but Commit
		// disagrees on edge cases (mode-only changes, etc.).
		AllowEmptyCommits: false,
	})
	assert.AssertErrNil(ctx, err, "Failed creating git commit")

	commitObject, err := repo.CommitObject(commit)
	assert.AssertErrNil(ctx, err, "Failed getting commit object")

	releasePushTouch := requestTouchIfAuth(ctx,
		"push branch to "+originShortName(repo), authMethod,
	)
	err = retryGitOperation(ctx, "push branch to origin", func() error {
		return repo.PushContext(ctx, &goGit.PushOptions{
			RemoteName: "origin",
			Auth:       authMethod,
			CABundle:   config.ParsedGeneralConfig.Git.CABundle,
			RefSpecs: []goGitConfig.RefSpec{
				goGitConfig.RefSpec("refs/heads/" + branch + ":refs/heads/" + branch),
			},
		})
	})
	releasePushTouch()
	assert.AssertErrNil(ctx, err, "Failed pushing commit to upstream")

	slog.InfoContext(ctx, "Added, committed and pushed changes",
		slog.String("commit-hash", commitObject.Hash.String()),
	)

	// When we didn't push the changes to the default branch, and rather to a feature branch,
	// log the create-PR URL so the operator has it in their bootstrap log. WaitUntilPRMerged
	// also surfaces it at the interactive prompt; the slog line here gives a permanent record.
	if branch != defaultBranchName {
		slog.InfoContext(ctx, "Create and merge PR please",
			slog.String("URL", BuildPRCompareURL(repo, defaultBranchName, branch)))
	}

	return commitObject.Hash
}

// commitWithGPGRetry wraps workTree.Commit so a transient GPG signing
// failure — most often "Card error" when the operator's YubiKey is
// unplugged, locked, or its gpg-agent connection has gone stale —
// becomes an interactive retry instead of an abort. The operator sees
// a prompt with the gpg stderr, re-seats / touches the card, and
// presses ENTER to try again. Any non-signing commit error propagates
// straight back to the caller, so genuine configuration mistakes
// (bad author, dirty index, etc.) still surface via the existing
// assert path.
//
// Infinite retry-on-ENTER mirrors WaitUntilPRMerged's loop: the
// operator is in control, Ctrl+C aborts. No attempt cap, because the
// failure mode this exists for ("I knocked the YubiKey out, plug it
// back in") shouldn't be artificially limited.
func commitWithGPGRetry(ctx context.Context,
	workTree *goGit.Worktree,
	message string,
	opts *goGit.CommitOptions,
) (plumbing.Hash, error) {
	stdin := bufio.NewReader(os.Stdin)
	bar := progress.FromCtx(ctx)

	for {
		hash, err := workTree.Commit(message, opts)
		if err == nil {
			return hash, nil
		}

		if !isGPGSigningError(err) {
			return plumbing.ZeroHash, err
		}

		slog.WarnContext(ctx, "GPG signing failed; prompting operator to retry",
			slog.String("error", err.Error()))

		// Same Pause / save-cursor / Resume / restore-cursor dance as
		// WaitUntilPRMerged so the spinner can't clobber the prompt
		// and the whole block disappears cleanly on retry success.
		bar.PauseForInput()
		fmt.Fprint(os.Stderr, "\033[s")
		fmt.Fprintln(os.Stderr, renderGPGRetryBox(err))
		fmt.Fprint(os.Stderr, "> ")

		if readErr := readLineCtx(ctx, stdin); readErr != nil {
			return plumbing.ZeroHash, readErr
		}

		fmt.Fprint(os.Stderr, "\033[u\033[J")
		bar.Resume()
	}
}

// isGPGSigningError reports whether err originated in our gpgAgentSigner.
// We tag every signer failure with the "gpg signing failed" prefix
// (see gpg_signer.go), so a substring match is a reliable gate without
// coupling this file to the signer's concrete error type.
func isGPGSigningError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "gpg signing failed")
}

// renderGPGRetryBox lays the retry prompt out in the same rounded-border
// style as renderPRMergeBox / the K8s profile picker. The full gpg
// stderr is included verbatim because the recovery action depends on
// it: "Card error" → re-seat the card; "No pinentry" → set up
// pinentry-tty; "Operation cancelled" → don't cancel the PIN prompt
// this time. Hiding the underlying message would force the operator
// to dig through the log file.
func renderGPGRetryBox(err error) string {
	headerStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("3"))
	hintStyle := lipgloss.NewStyle().Faint(true)

	content := lipgloss.JoinVertical(
		lipgloss.Left,
		headerStyle.Render("GPG commit signing failed"),
		err.Error(),
		"",
		hintStyle.Render("Re-insert / touch your YubiKey, then press ENTER to retry  •  Ctrl+C to abort"),
	)
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		Padding(0, 1).
		Render(content)
}

// WaitUntilPRMerged blocks until the feature branch's commit is on the default branch.
//
// With a key file or HTTPS, a check costs nothing, so it checks every
// mergePollInterval and carries on once the PR is merged. With the SSH agent,
// each check can cost a YubiKey touch, so the operator presses ENTER once
// they've merged and it checks once per press.
//
// SkipPRWorkflow callers never reach this function: they push directly to the
// default branch.
func WaitUntilPRMerged(ctx context.Context,
	repo *goGit.Repository,
	defaultBranchName string,
	commitHash plumbing.Hash,
	auth transport.AuthMethod,
	branchToBeMerged string,
) {
	slog.InfoContext(ctx, "Waiting for PR merge",
		slog.String("from-branch", branchToBeMerged),
		slog.String("to-branch", defaultBranchName),
	)

	// A logged-in gh, glab or tea opens the PR, and can merge it too.
	cli := repoPRForge(ctx, repo)
	if cli != nil &&
		waitForPRWithForgeCLI(ctx, cli, defaultBranchName, branchToBeMerged, commitPRTitle(repo, commitHash, branchToBeMerged)) {
		slog.InfoContext(ctx, "Confirmed PR merged")
		return
	}

	// When the CLI couldn't open the PR, it still says which forge this is.
	onGitLab := cli != nil && cli.ForgeName() == "GitLab"
	prURL := buildPRCompareURL(repo, defaultBranchName, branchToBeMerged, onGitLab)
	merged := func() (bool, error) {
		return isBranchMerged(ctx, repo, defaultBranchName, commitHash, auth)
	}

	if isAgentAuth(auth) {
		waitForMergeOnEnter(ctx, repo, prURL, defaultBranchName, commitHash, auth, merged)
	} else {
		waitForMergeByPolling(ctx, prURL, merged)
	}
	slog.InfoContext(ctx, "Confirmed PR merged")
}

// mergePollInterval is a var so tests don't wait 10s.
var mergePollInterval = 10 * time.Second

func waitForMergeByPolling(ctx context.Context, prURL string, merged func() (bool, error)) {
	err := pollWithMergeBox(ctx, openAndMergeHeader, prURL, merged)
	assert.AssertErrNil(ctx, err, "Stopped waiting for PR merge")
}

// pollWithMergeBox shows the merge box while it polls, with the last check's
// problem in it, and erases it by line count once done: a saved cursor position
// goes stale when the box makes the terminal scroll.
func pollWithMergeBox(ctx context.Context, header, prURL string, merged func() (bool, error)) error {
	bar := progress.FromCtx(ctx)
	bar.PauseForInput()
	defer bar.Resume()

	shown, problem := 0, ""
	draw := func() {
		eraseLines(shown)
		box := renderPRMergeBox(header, prURL, mergePollHint(), problem)
		fmt.Fprintln(os.Stderr, box)
		shown = lipgloss.Height(box)
	}
	draw()
	err := pollUntilMerged(ctx, mergePollInterval, merged, func(checkErr error) {
		latest := ""
		if checkErr != nil {
			latest = "Couldn't check: " + oneLine(checkErr.Error()) + ". Trying again."
		}
		if latest != problem {
			problem = latest
			draw()
		}
	})
	eraseLines(shown)
	return err
}

// eraseLines moves up n lines and clears from there down.
func eraseLines(n int) {
	if n > 0 {
		fmt.Fprintf(os.Stderr, "\033[%dF\033[J", n)
	}
}

// oneLine keeps an error's first line, short enough for the box.
func oneLine(message string) string {
	message, _, _ = strings.Cut(strings.TrimSpace(message), "\n")
	if len(message) > maxProblemLength {
		message = message[:maxProblemLength] + "…"
	}
	return message
}

const maxProblemLength = 100

// pollUntilMerged checks right away and then every interval, and tells
// afterCheck how each check went: nil, or the error it's retrying. Only an
// answer that won't change stops the wait: a refused key or login, a missing
// repo or PR, or a closed PR. Anything else, like a dropped network or a laptop
// waking from sleep, is checked again on the next tick.
func pollUntilMerged(ctx context.Context, interval time.Duration, merged func() (bool, error),
	afterCheck func(error),
) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		done, err := merged()
		switch {
		case err == nil && done:
			return nil
		case err != nil && isPermanentMergeCheckError(err):
			return fmt.Errorf("checking whether the PR is merged: %w", err)
		case err != nil:
			slog.WarnContext(ctx, "Couldn't check whether the PR is merged; checking again",
				slog.Duration("in", interval), slog.String("error", err.Error()))
		}
		afterCheck(err)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func isPermanentMergeCheckError(err error) bool {
	switch {
	case errors.Is(err, errPRClosed),
		errors.Is(err, forge.ErrRefused),
		errors.Is(err, context.Canceled),
		errors.Is(err, transport.ErrAuthenticationRequired),
		errors.Is(err, transport.ErrAuthorizationFailed),
		errors.Is(err, transport.ErrRepositoryNotFound):
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "unable to authenticate")
}

func mergePollHint() string {
	return fmt.Sprintf("Checking every %s, and continuing once it's merged  •  Ctrl+C to abort",
		mergePollInterval)
}

const openAndMergeHeader = "Open this link, create the pull request, then merge it:"

const mergeEnterHint = "Press ENTER once merged  •  Ctrl+C to abort"

// waitForMergeOnEnter checks once per ENTER, so the agent asks for one YubiKey
// touch per check instead of one every few seconds.
func waitForMergeOnEnter(ctx context.Context,
	repo *goGit.Repository,
	prURL, defaultBranchName string,
	commitHash plumbing.Hash,
	auth transport.AuthMethod,
	merged func() (bool, error),
) {
	stdin := bufio.NewReader(os.Stdin)
	bar := progress.FromCtx(ctx)

	for {
		// Pause the bar so its 100ms auto-render goroutine can't overwrite the
		// prompt via `\r`. The block is erased by line count afterwards.
		bar.PauseForInput()
		box := renderPRMergeBox(openAndMergeHeader, prURL, mergeEnterHint, "")
		fmt.Fprintln(os.Stderr, box)
		fmt.Fprint(os.Stderr, "> ")

		if err := readLineCtx(ctx, stdin); err != nil {
			assert.AssertErrNil(ctx, err, "Stopped waiting for PR merge")
		}

		// The box, and the "> " line that ENTER ended.
		eraseLines(lipgloss.Height(box) + 1)
		bar.Resume()

		releaseFetchTouch := requestTouchIfAuth(ctx, "verify PR merge on "+originShortName(repo), auth)
		done, err := merged()
		releaseFetchTouch()
		assert.AssertErrNil(ctx, err, "Failed determining whether branch is merged or not")
		if done {
			return
		}

		fmt.Fprintf(os.Stderr,
			"   ✗ Commit %s isn't on %q yet. Merge the PR and try again.\n",
			commitHash.String()[:8], defaultBranchName,
		)
	}
}

// isBranchMerged fetches the default branch and reports whether commitHash is on
// it, or its changes are: a squash or rebase merge puts new commits on the
// default branch, but leaves every file the commit changed as the commit has it.
func isBranchMerged(ctx context.Context,
	repo *goGit.Repository,
	defaultBranchName string,
	commitHash plumbing.Hash,
	auth transport.AuthMethod,
) (bool, error) {
	// Targeted refspec: only fetch the default branch, force-update it locally.
	// "refs/*:refs/*" also tried to update the feature branch, which the forge
	// may delete on merge, and go-git then failed the whole fetch with "some
	// refs were not updated".
	err := retryGitOperation(ctx, "fetch refs to verify PR merge", func() error {
		return repo.FetchContext(ctx, &goGit.FetchOptions{
			Auth: auth,
			RefSpecs: []goGitConfig.RefSpec{
				goGitConfig.RefSpec("+refs/heads/" + defaultBranchName + ":refs/heads/" + defaultBranchName),
			},
			CABundle: config.ParsedGeneralConfig.Git.CABundle,
		})
	})
	if err != nil && !errors.Is(err, goGit.NoErrAlreadyUpToDate) {
		return false, err
	}

	defaultBranchRef, err := repo.Reference(plumbing.ReferenceName("refs/heads/"+defaultBranchName), true)
	if err != nil {
		return false, fmt.Errorf("reading %s: %w", defaultBranchName, err)
	}
	if isCommitPresentInBranch(repo, commitHash, defaultBranchRef.Hash()) {
		return true, nil
	}
	return isCommitContentOnBranch(repo, commitHash, defaultBranchRef.Hash())
}

// isCommitContentOnBranch reports whether every file the commit added, changed
// or deleted is the same on the branch: present with the same content, or gone.
func isCommitContentOnBranch(repo *goGit.Repository, commitHash, branchHash plumbing.Hash) (bool, error) {
	commit, err := repo.CommitObject(commitHash)
	if err != nil {
		return false, fmt.Errorf("reading commit %s: %w", commitHash, err)
	}
	if commit.NumParents() == 0 {
		return false, nil
	}
	parent, err := commit.Parent(0)
	if err != nil {
		return false, fmt.Errorf("reading the parent of %s: %w", commitHash, err)
	}
	parentTree, err := parent.Tree()
	if err != nil {
		return false, err
	}
	commitTree, err := commit.Tree()
	if err != nil {
		return false, err
	}
	changes, err := object.DiffTree(parentTree, commitTree)
	if err != nil {
		return false, fmt.Errorf("diffing commit %s: %w", commitHash, err)
	}
	if len(changes) == 0 {
		return false, nil
	}

	branchCommit, err := repo.CommitObject(branchHash)
	if err != nil {
		return false, err
	}
	branchTree, err := branchCommit.Tree()
	if err != nil {
		return false, err
	}

	for _, change := range changes {
		if change.To.Name == "" {
			// Deleted by the commit: it has to be gone on the branch too.
			if _, err := branchTree.FindEntry(change.From.Name); err == nil {
				return false, nil
			}
			continue
		}
		entry, err := branchTree.FindEntry(change.To.Name)
		if err != nil || entry.Hash != change.To.TreeEntry.Hash {
			return false, nil
		}
	}
	return true, nil
}

// readLineCtx reads one line from r, but cancels and returns ctx.Err()
// if ctx is cancelled before the read completes (e.g., operator hit
// Ctrl+C). The blocked stdin read goroutine leaks on cancel — fine,
// the process is exiting.
func readLineCtx(ctx context.Context, r *bufio.Reader) error {
	done := make(chan error, 1)
	go func() {
		_, err := r.ReadString('\n')
		done <- err
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}

func isCommitPresentInBranch(repo *goGit.Repository, commitHash, branchHash plumbing.Hash) bool {
	// Iterate through the commit history of the branch
	commits, err := repo.Log(&goGit.LogOptions{From: branchHash})
	if err != nil {
		log.Fatalf("Failed git logging : %v", err)
	}

	for {
		c, err := commits.Next()
		if err != nil {
			break
		}

		if c.Hash == commitHash {
			return true
		}
	}

	return false
}

// renderPRMergeBox lays the PR-merge prompt out as a lipgloss bordered
// box with the same rounded-border style as the K8s profile picker and
// DNS-wait table — keeps the operator-facing surfaces visually
// consistent.
//
// No explicit Width: the box sizes to its longest content line, which
// keeps the PR URL on a single physical line. The terminal's own
// visual-wrap then takes over when the URL exceeds the viewport width
// — no \n is inserted mid-URL, so terminal-side URL detection sees one
// contiguous link and a mouse-click captures the whole thing. The
// previous Width(termWidth-2) version had lipgloss soft-wrap the URL,
// which inserted a real newline and broke the URL into two unclickable
// halves.
//
// If the operator splits the terminal narrower than the URL, the box
// border itself extends past the viewport — visually ugly but the URL
// stays clickable as a single target, which is what actually matters.
//
// hint says how the wait ends: ENTER for SSH agent users, or the polling
// interval otherwise; problem, when set, is why the last check failed. Either
// way the whole block is erased once merged.
func renderPRMergeBox(header, prURL, hint, problem string) string {
	headerStyle := lipgloss.NewStyle().Bold(true)
	urlStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("39")). // bright blue
		Underline(true)
	hintStyle := lipgloss.NewStyle().Faint(true)

	lines := []string{headerStyle.Render(header), urlStyle.Render(prURL), "", hintStyle.Render(hint)}
	if problem != "" {
		lines = append(lines, warningStyle.Render(problem))
	}
	content := lipgloss.JoinVertical(lipgloss.Left, lines...)
	boxStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		Padding(0, 1)
	return boxStyle.Render(content)
}
