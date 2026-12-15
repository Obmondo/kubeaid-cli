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

	"github.com/charmbracelet/lipgloss"
	goGit "github.com/go-git/go-git/v5"
	goGitConfig "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"

	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/utils/assert"
	"github.com/Obmondo/clusteraid/pkg/utils/githubapp"
	"github.com/Obmondo/clusteraid/pkg/utils/progress"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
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

		// Same Pause / erase / Resume as WaitUntilPRMerged, so the spinner can't clobber the
		// prompt and the whole block disappears on retry success.
		bar.PauseForInput()
		block := renderGPGRetryBox(err) + "\n> "
		fmt.Fprint(os.Stderr, block)

		if readErr := readLineCtx(ctx, stdin); readErr != nil {
			return plumbing.ZeroHash, readErr
		}

		// The ENTER moved the cursor down a line.
		progress.EraseBlock(block + "\n")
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

// WaitUntilPRMerged returns once commitHash is on the default branch.
//
// On github.com, with a clusteraid build that has the GitHub App, it opens the PR and merges it
// through the API. When that's not possible, or GitHub won't merge yet (branch protection wants a
// review), the operator gets the PR link, merges it, and presses ENTER. Each ENTER does one fetch and
// one commit check, so a YubiKey asks for one touch per press instead of one every few seconds.
//
// SkipPRWorkflow callers never reach this function: they push straight to the default branch.
func WaitUntilPRMerged(ctx context.Context,
	repo *goGit.Repository,
	defaultBranchName string,
	commitHash plumbing.Hash,
	auth transport.AuthMethod,
	branchToBeMerged string,
) {
	stdin := bufio.NewReader(os.Stdin)
	prURL := BuildPRCompareURL(repo, defaultBranchName, branchToBeMerged)
	bar := progress.FromCtx(ctx)

	slog.InfoContext(ctx, "Waiting for PR merge",
		slog.String("from-branch", branchToBeMerged),
		slog.String("to-branch", defaultBranchName),
	)

	header := "Open this link, create the pull request, then merge it:"
	openedURL, merged, mergeErr := openAndMergeOnGitHub(ctx, repo, defaultBranchName, branchToBeMerged, commitHash)
	switch {
	// Only a merge commit puts clusteraid's own commit on the default branch, which is what it looks
	// for. A squash or rebase merge never ends the wait.
	case mergeErr != nil && strings.Contains(strings.ToLower(mergeErr.Error()), "merge commits are not allowed"):
		prURL = openedURL
		header = "Turn on Allow merge commits in the repo's settings, then merge this pull request with a merge commit:"
	case openedURL != "":
		prURL = openedURL
		header = "Merge this pull request with a merge commit:"
	}
	if merged && isMerged(ctx, repo, defaultBranchName, commitHash, auth) {
		slog.InfoContext(ctx, "Merged the PR on GitHub", slog.String("pr", prURL))
		return
	}

	for {
		// Pause the bar so its 100ms auto-render goroutine can't
		// overwrite the prompt via `\r`.
		bar.PauseForInput()
		block := renderPRMergeBox(header, prURL) + "\n> "
		fmt.Fprint(os.Stderr, block)

		if err := readLineCtx(ctx, stdin); err != nil {
			assert.AssertErrNil(ctx, err, "Stopped waiting for PR merge")
		}

		// Erase the prompt block before the spinner resumes, by the rows it took: the ENTER moved the
		// cursor down a line. That keeps the transcript clean if verify succeeds; if it fails we print
		// an error below and prompt again.
		progress.EraseBlock(block + "\n")
		bar.Resume()

		if isMerged(ctx, repo, defaultBranchName, commitHash, auth) {
			slog.InfoContext(ctx, "Confirmed PR merged")
			return
		}

		fmt.Fprintf(os.Stderr,
			"   ✗ Commit %s isn't on %q yet. Merge the PR and try again.\n",
			commitHash.String()[:8], defaultBranchName,
		)
	}
}

// openAndMergeOnGitHub returns the pull request's URL once it's open, whether GitHub merged it, and
// why not. When it can't do either, it says why above the manual prompt. A repo off GitHub, a build
// without the app, or a run where the GitHub login was skipped just gets the manual prompt.
func openAndMergeOnGitHub(ctx context.Context,
	repo *goGit.Repository,
	defaultBranchName, branch string,
	commitHash plumbing.Hash,
) (string, bool, error) {
	remote, err := repo.Remote(goGit.DefaultRemoteName)
	if err != nil || len(remote.Config().URLs) == 0 {
		return "", false, nil
	}
	title := "kubeaid-config changes"
	if commit, err := repo.CommitObject(commitHash); err == nil {
		title, _, _ = strings.Cut(commit.Message, "\n")
	}

	prURL, err := githubapp.OpenAndMergePR(ctx, remote.Config().URLs[0], defaultBranchName, branch, title)
	switch {
	case err == nil:
		return prURL, true, nil
	case errors.Is(err, githubapp.ErrNotGitHub), errors.Is(err, githubapp.ErrNotConfigured), errors.Is(err, githubapp.ErrNoLogin):
		return prURL, false, nil
	default:
		slog.WarnContext(ctx, "Pull request not merged on GitHub", slog.Any("error", err))
		bar := progress.FromCtx(ctx)
		bar.Pause()
		fmt.Fprintln(os.Stderr, ui.Warning("  ⚠ "+err.Error()))
		bar.Resume()
	}
	return prURL, false, err
}

// OpenPR opens a pull request on GitHub and returns its link. Off GitHub, without the app, or when
// GitHub refuses, it's the compare link the operator opens the pull request from.
func OpenPR(ctx context.Context, repo *goGit.Repository, defaultBranchName, branch, title string) string {
	compareURL := BuildPRCompareURL(repo, defaultBranchName, branch)
	remote, err := repo.Remote(goGit.DefaultRemoteName)
	if err != nil || len(remote.Config().URLs) == 0 {
		return compareURL
	}
	prURL, err := githubapp.OpenPR(ctx, remote.Config().URLs[0], defaultBranchName, branch, title)
	switch {
	case err == nil:
		return prURL
	case errors.Is(err, githubapp.ErrNotGitHub), errors.Is(err, githubapp.ErrNotConfigured), errors.Is(err, githubapp.ErrNoLogin):
	default:
		slog.WarnContext(ctx, "Pull request not opened on GitHub", slog.Any("error", err))
		bar := progress.FromCtx(ctx)
		bar.Pause()
		fmt.Fprintln(os.Stderr, ui.Warning("  ⚠ "+err.Error()))
		bar.Resume()
	}
	return compareURL
}

// isMerged fetches only the default branch and checks commitHash is on it.
func isMerged(ctx context.Context,
	repo *goGit.Repository,
	defaultBranchName string,
	commitHash plumbing.Hash,
	auth transport.AuthMethod,
) bool {
	releaseFetchTouch := requestTouchIfAuth(ctx,
		"verify PR merge on "+originShortName(repo), auth,
	)
	// Targeted refspec: only fetch the default branch, force-update
	// it locally. The previous "refs/*:refs/*" form tried to update
	// every local ref — including refs/heads/<feature-branch>, which
	// gets auto-deleted on the remote when the operator merges with
	// "delete branch after merge" enabled. With no '+' prefix, the
	// can't-update on the now-stale feature-branch ref made go-git
	// flag the WHOLE fetch as failed with "some refs were not
	// updated", even though refs/heads/<defaultBranch> updated fine.
	// Net effect: the operator merges the PR, clusteraid kills
	// itself one second later. The targeted refspec sidesteps this:
	// we only need the default branch ref to check commit presence,
	// not anything else.
	err := retryGitOperation(ctx, "fetch refs to verify PR merge", func() error {
		return repo.FetchContext(ctx, &goGit.FetchOptions{
			Auth: auth,
			RefSpecs: []goGitConfig.RefSpec{
				goGitConfig.RefSpec(
					"+refs/heads/" + defaultBranchName + ":refs/heads/" + defaultBranchName,
				),
			},
			CABundle: config.ParsedGeneralConfig.Git.CABundle,
		})
	})
	releaseFetchTouch()
	if err != nil && !errors.Is(err, goGit.NoErrAlreadyUpToDate) {
		assert.AssertErrNil(ctx, err, "Failed determining whether branch is merged or not")
	}

	defaultBranchRef, err := repo.Reference(
		plumbing.ReferenceName("refs/heads/"+defaultBranchName),
		true,
	)
	assert.AssertErrNil(ctx, err, "Failed to get default branch ref")

	merged, err := isCommitMergedIntoBranch(repo, commitHash, defaultBranchRef.Hash())
	assert.AssertErrNil(ctx, err, "Failed checking whether the PR is merged")
	return merged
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

// isCommitMergedIntoBranch reports whether branchHash holds commitHash's changes: the commit itself
// or, after a squash or rebase merge, the same content at every path it changed, deletions included.
func isCommitMergedIntoBranch(repo *goGit.Repository, commitHash, branchHash plumbing.Hash) (bool, error) {
	if isCommitPresentInBranch(repo, commitHash, branchHash) {
		return true, nil
	}

	commit, err := repo.CommitObject(commitHash)
	if err != nil {
		return false, err
	}
	commitTree, err := commit.Tree()
	if err != nil {
		return false, err
	}

	// A root commit is diffed against the empty tree, which DiffTree takes as nil.
	var parentTree *object.Tree
	if commit.NumParents() > 0 {
		parent, err := commit.Parent(0)
		if err != nil {
			return false, err
		}
		parentTree, err = parent.Tree()
		if err != nil {
			return false, err
		}
	}

	// DiffTree skips rename detection, so a rename's old path is checked as a deletion.
	changes, err := object.DiffTree(parentTree, commitTree)
	if err != nil {
		return false, err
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
		// To is empty when the commit deleted the path.
		deleted := change.To.Name == ""
		path := change.To.Name
		if deleted {
			path = change.From.Name
		}

		file, err := branchTree.File(path)
		switch {
		case errors.Is(err, object.ErrFileNotFound):
			if !deleted {
				return false, nil
			}
		case err != nil:
			return false, err
		case deleted || file.Hash != change.To.TreeEntry.Hash || file.Mode != change.To.TreeEntry.Mode:
			return false, nil
		}
	}

	return true, nil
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
// The caller prints '> ' below the rendered box; that's where the
// operator's ENTER lands. On success the whole block (box + prompt
// row) is erased with progress.EraseBlock.
func renderPRMergeBox(header, prURL string) string {
	headerStyle := lipgloss.NewStyle().Bold(true)
	urlStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("39")). // bright blue
		Underline(true)
	hintStyle := lipgloss.NewStyle().Faint(true)

	content := lipgloss.JoinVertical(
		lipgloss.Left,
		headerStyle.Render(header),
		urlStyle.Render(prURL),
		"",
		hintStyle.Render("Press ENTER once merged  •  Ctrl+C to abort"),
	)
	boxStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		Padding(0, 1)
	return boxStyle.Render(content)
}
