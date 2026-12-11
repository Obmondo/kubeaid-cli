// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package git

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path"
	"strings"

	goGit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"
	gossh "github.com/go-git/go-git/v5/plumbing/transport/ssh"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	repourl "github.com/Obmondo/kubeaid-cli/pkg/repository/url"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/progress"
)

const (
	remoteHEADRefName  = "refs/remotes/" + goGit.DefaultRemoteName + "/HEAD"
	remoteBranchPrefix = "refs/remotes/" + goGit.DefaultRemoteName + "/"
)

// GetRepoDir returns the local on-disk path where the given repository
// will be cloned: <TempDir>/<host>/<owner>/<repo>. Uses HostName so
// non-default SSH ports (e.g. ":2223") don't leak the colon into the
// path — tools like docker's -v <src>:<dst> volume spec choke on it.
func GetRepoDir(parsedURL *repourl.Parsed) string {
	return path.Join(constants.TempDirectory,
		parsedURL.HostName(), parsedURL.Owner, parsedURL.Repository,
	)
}

// requestTouchIfAuth returns a touch-release closure that surfaces a
// "👉 Tap YubiKey to <reason>" sub-step while a git transport op is
// in flight — but only on the agent-backed SSH path, which is the
// only path that actually reaches a hardware token.
//
// No-op closures returned for:
//   - HTTPS-routed ops (authMethod nil; CloneRepo nullifies it for
//     HTTPS URLs in clone.go). The operator's tap can't satisfy a
//     TLS request, so the prompt would be a lie.
//   - File-backed SSH (authMethod is *gossh.PublicKeys, constructed
//     by gossh.NewPublicKeysFromFile when the operator configured
//     git.privateKeyFilePath). The library signs in-process from the
//     unencrypted private-key bytes; nothing reaches the smartcard.
//
// We can't rely on RequestYubiKeyTouch's own hasYubiKey gate to
// suppress these cases: that gate fires on "any hardware-backed identity
// loaded in $SSH_AUTH_SOCK", which is true whenever the operator has
// a YubiKey plugged in for unrelated uses (GPG signing, ad-hoc gitea
// SSH outside this bootstrap).
//
// Pair via `defer requestTouchIfAuth(ctx, "...", authMethod)()` around
// the actual transport call.
func requestTouchIfAuth(ctx context.Context, reason string, authMethod transport.AuthMethod) func() {
	if authMethod == nil {
		return func() {}
	}
	if !isAgentAuth(authMethod) {
		return func() {}
	}
	return progress.FromCtx(ctx).RequestYubiKeyTouch(reason)
}

// isAgentAuth reports whether authMethod signs with the SSH agent, where each
// git operation can cost a YubiKey touch. Agent-backed auth comes through
// gossh.NewSSHAgentAuth as a *PublicKeysCallback. Anything else (PublicKeys,
// HTTP BasicAuth) is file-backed or non-SSH and doesn't touch the card.
func isAgentAuth(authMethod transport.AuthMethod) bool {
	_, isAgent := authMethod.(*gossh.PublicKeysCallback)
	return isAgent
}

// originShortName returns "owner/repo" for the given repo's origin
// remote. Used in YubiKey-touch prompts so the operator sees which
// repository they're authorizing the SSH op against. Falls back to
// "repo" when the URL can't be parsed — the prompt is informational,
// best-effort is fine.
func originShortName(repo *goGit.Repository) string {
	remote, err := repo.Remote(goGit.DefaultRemoteName)
	if err != nil || remote == nil || len(remote.Config().URLs) == 0 {
		return "repo"
	}
	parsed, err := repourl.Parse(remote.Config().URLs[0])
	if err != nil {
		return "repo"
	}
	return parsed.Owner + "/" + parsed.Repository
}

// BuildPRCompareURL returns a clickable "create PR" URL for the given
// repo's origin, comparing defaultBranch (base) against featureBranch
// (head). Format is `<https-base>/compare/<base>...<head>`, which is
// what GitHub, Gitea, and most other forges accept for a same-repo
// compare page. kubeaid-cli always pushes the feature branch to the
// operator's own config repo (head == base repo), so we never need
// the cross-fork URL form.
//
// Panics on internal errors (origin remote unreadable, malformed URL).
// In practice these are unreachable: callers always invoke this after
// successfully pushing to origin, so origin must be readable and well-
// formed. A panic surfaces the bug fast instead of silently degrading
// to an empty URL the operator can't click.
//
// (Aside: some forges support push options like
// `git push -o merge_request.create` (GitLab) to open the PR
// automatically, but GitHub doesn't, so we just print the URL and let
// the operator click it.)
func BuildPRCompareURL(repo *goGit.Repository, defaultBranch, featureBranch string) string {
	return buildPRCompareURL(repo, defaultBranch, featureBranch, false)
}

// buildPRCompareURL is BuildPRCompareURL that also takes the GitLab page when
// onGitLab: glab was found logged in to the host, which a self-hosted GitLab's
// name may not show.
func buildPRCompareURL(repo *goGit.Repository, defaultBranch, featureBranch string, onGitLab bool) string {
	originURL, err := originRemoteURL(repo)
	if err != nil {
		panic("BuildPRCompareURL: " + err.Error())
	}
	parsed, err := repourl.Parse(originURL)
	if err != nil {
		panic("BuildPRCompareURL: parse origin URL " + originURL + ": " + err.Error())
	}
	return prCompareURL(parsed, defaultBranch, featureBranch, onGitLab)
}

// prCompareURL is the forge's "new pull request" page. GitLab's lives under
// /-/merge_requests/new; GitHub and Gitea take /compare/base...head. Without a
// CLI to say which forge it is, a host with "gitlab" in its name is GitLab.
func prCompareURL(parsed *repourl.Parsed, defaultBranch, featureBranch string, onGitLab bool) string {
	base := strings.TrimSuffix(parsed.AsHTTPsURL(), ".git")
	if onGitLab || strings.Contains(parsed.HostName(), "gitlab") {
		return base + "/-/merge_requests/new?" + url.Values{
			"merge_request[source_branch]": {featureBranch},
			"merge_request[target_branch]": {defaultBranch},
		}.Encode()
	}
	return base + "/compare/" + defaultBranch + "..." + featureBranch
}

// originRemoteURL is the first URL of the origin remote.
func originRemoteURL(repo *goGit.Repository) (string, error) {
	remote, err := repo.Remote(goGit.DefaultRemoteName)
	if err != nil {
		return "", fmt.Errorf("get origin remote: %w", err)
	}
	if len(remote.Config().URLs) == 0 {
		return "", errors.New("origin remote has no URLs")
	}
	return remote.Config().URLs[0], nil
}

// ParseURL is a thin wrapper over repourl.NewURL, kept here so callers
// in the git package can use the shorter `git.ParseURL` name and to
// preserve the previous package layout.
func ParseURL(url string) (*repourl.Parsed, error) {
	return repourl.Parse(url)
}

// GetDefaultBranchName returns the default branch of the 'origin' remote.
//
// Reads refs/remotes/origin/HEAD locally first (no network) — set by
// SetRemoteHEADRef after clone, or lazily cached by this function after
// a network fallback. Falls back to remote.ListContext only when the
// symbolic ref is missing — a legacy clone made before the eager-write
// landed, or one produced by a tool that didn't set the ref. The
// fallback caches its result so subsequent calls hit the local path.
//
// go-git's PlainCloneContext doesn't write refs/remotes/origin/HEAD
// (still missing as of v5.x — verified on disk under
// /tmp/kubeaid-core/...kubeaid-config/.git/refs/remotes/origin/), so
// the local lookup only succeeds for clones we've cached one way or
// another. Each successful network fallback writes the cache, so a
// pre-eager-write legacy clone pays one list-refs touch on first call
// and zero thereafter.
func GetDefaultBranchName(ctx context.Context,
	authMethod transport.AuthMethod,
	repo *goGit.Repository,
) string {
	if ref, err := repo.Reference(plumbing.ReferenceName(remoteHEADRefName), false); err == nil {
		target := ref.Target().String()
		if strings.HasPrefix(target, remoteBranchPrefix) {
			return strings.TrimPrefix(target, remoteBranchPrefix)
		}
	}

	remote, err := repo.Remote(goGit.DefaultRemoteName)
	assert.AssertErrNil(ctx, err, "Failed getting repo 'origin' remote")

	releaseListTouch := requestTouchIfAuth(ctx,
		"look up default branch on "+originShortName(repo), authMethod,
	)
	refs, err := retryGitOperationWithResult(
		ctx,
		"list refs for origin remote",
		func() ([]*plumbing.Reference, error) {
			return remote.ListContext(ctx, &goGit.ListOptions{
				Auth:     authMethod,
				CABundle: config.ParsedGeneralConfig.Git.CABundle,
			})
		},
	)
	releaseListTouch()
	assert.AssertErrNil(ctx, err, "Failed listing refs for 'origin' remote")

	for _, ref := range refs {
		if ref.Name() != plumbing.HEAD {
			continue
		}
		target := ref.Target().String()
		defaultBranchName := target[11:] // strip "refs/heads/"

		slog.InfoContext(ctx,
			"Detected default branch name",
			slog.String("branch", defaultBranchName),
		)

		SetRemoteHEADRef(ctx, repo, defaultBranchName)
		return defaultBranchName
	}

	panic("Failed detecting default branch name")
}

// SetRemoteHEADRef writes refs/remotes/origin/HEAD as a symbolic ref
// pointing to refs/remotes/origin/<branch>. Lets GetDefaultBranchName
// answer locally on subsequent calls, skipping the remote list-refs
// round-trip (and the YubiKey touch that goes with it). Best-effort —
// any write failure logs a warning; GetDefaultBranchName's fallback
// path is the safety net.
func SetRemoteHEADRef(ctx context.Context, repo *goGit.Repository, branch string) {
	symbolicRef := plumbing.NewSymbolicReference(
		plumbing.ReferenceName(remoteHEADRefName),
		plumbing.ReferenceName(remoteBranchPrefix+branch),
	)
	if err := repo.Storer.SetReference(symbolicRef); err != nil {
		slog.WarnContext(ctx, "Couldn't cache refs/remotes/origin/HEAD locally",
			slog.Any("err", err))
	}
}
