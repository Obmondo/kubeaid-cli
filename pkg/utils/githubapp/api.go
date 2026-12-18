// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package githubapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v88/github"

	repourl "github.com/Obmondo/clusteraid/pkg/repository/url"
)

var (
	// ErrNotGitHub means the repo is on another host, so the caller falls back to the manual steps.
	ErrNotGitHub = errors.New("the repo isn't on github.com")
	// ErrNotMerged means the pull request is open, but GitHub won't merge it yet.
	ErrNotMerged = errors.New("GitHub didn't merge the pull request")
	// ErrNotInstalled means the app isn't installed on the repo, and the wait for it ended.
	ErrNotInstalled = errors.New("the GitHub App isn't installed on the repo")
)

const mergeAttempts = 3

// Tests swap these.
var (
	apiBaseURL   = "https://api.github.com/"
	pollInterval = 3 * time.Second
	waitTimeout  = 10 * time.Minute
)

// notInstalled holds the repos whose install wait ended in this run, so later calls don't wait again.
var (
	notInstalledMu sync.Mutex
	notInstalled   = map[repoRef]bool{}
)

type repoRef struct{ owner, name string }

func (r repoRef) String() string { return r.owner + "/" + r.name }

// Enabled is true when this build has the app and the repo is on github.com, so clusteraid adds the
// deploy keys and merges its pull requests itself.
func Enabled(repoURL string) bool {
	_, err := parseRepo(repoURL)
	return ClientID != "" && err == nil
}

func parseRepo(repoURL string) (repoRef, error) {
	parsed, err := repourl.Parse(repoURL)
	if err != nil || parsed.Host != "github.com" {
		return repoRef{}, ErrNotGitHub
	}
	return repoRef{parsed.Owner, parsed.Repository}, nil
}

// InstallURL is the app's install page, where the user picks the account and repos it can see.
func InstallURL() string {
	return webURL + "/apps/" + AppSlug + "/installations/new"
}

// OpenInBrowser opens url when a browser here can be seen: not over SSH, where it would open on the
// wrong machine. The caller prints the link anyway.
func OpenInBrowser(url string) {
	if browserHere() {
		_ = openBrowser(url)
	}
}

func newClient(ctx context.Context) (*github.Client, error) {
	token, err := Token(ctx)
	if err != nil {
		return nil, err
	}
	return github.NewClient(github.WithAuthToken(token), github.WithURLs(&apiBaseURL, nil))
}

func statusOf(err error) int {
	var apiErr *github.ErrorResponse
	if errors.As(err, &apiErr) && apiErr.Response != nil {
		return apiErr.Response.StatusCode
	}
	return 0
}

// reason is GitHub's own message, like "Merge commits are not allowed on this repository", without
// the request line go-github puts in front of it.
func reason(err error) string {
	var apiErr *github.ErrorResponse
	if !errors.As(err, &apiErr) {
		return err.Error()
	}
	message := apiErr.Message
	for _, detail := range apiErr.Errors {
		if detail.Message != "" {
			message += ": " + detail.Message
		}
	}
	return message
}

// withLogin runs fn with a logged-in client, and logs in again once if GitHub refuses the saved token.
func withLogin(ctx context.Context, fn func(*github.Client) error) (*github.Client, error) {
	client, err := newClient(ctx)
	if err != nil {
		return nil, err
	}
	err = fn(client)
	if statusOf(err) != http.StatusUnauthorized {
		return client, err
	}

	forgetToken()
	if client, err = newClient(ctx); err != nil {
		return nil, err
	}
	return client, fn(client)
}

// call is withLogin for one repo. When GitHub refuses because the app isn't installed on the repo, it
// waits for the install and runs fn again.
func call(ctx context.Context, repo repoRef, fn func(*github.Client) error) error {
	client, err := withLogin(ctx, fn)
	// The app's token gets a 404 for a private repo it isn't installed on, and a 403 "Resource not
	// accessible by integration" for a public one. Both also come back when it is installed, for
	// example a user who isn't an admin, so those go back to the caller.
	if status := statusOf(err); status != http.StatusNotFound && status != http.StatusForbidden {
		return err
	}
	if ok, checkErr := installed(ctx, client, repo); checkErr != nil || ok {
		return err
	}
	notInstalledMu.Lock()
	gaveUp := notInstalled[repo]
	notInstalledMu.Unlock()
	if gaveUp {
		return fmt.Errorf("%w: %s", ErrNotInstalled, repo)
	}
	if err := waitForInstall(ctx, repo); err != nil {
		notInstalledMu.Lock()
		notInstalled[repo] = true
		notInstalledMu.Unlock()
		return err
	}
	return fn(client)
}

// installed is true when the app is installed on the repo. The app's token sees a private repo only
// through an installation, but sees a public one anyway, so for a public repo the owner's
// installation is checked. A repo that doesn't exist looks the same as a private one without the app.
func installed(ctx context.Context, client *github.Client, repo repoRef) (bool, error) {
	got, _, err := client.Repositories.Get(ctx, repo.owner, repo.name)
	switch {
	case statusOf(err) == http.StatusNotFound:
		return false, nil
	case err != nil:
		return false, err
	case got.GetPrivate():
		return true, nil
	}

	installations, err := allPages(func(opts *github.ListOptions) ([]*github.Installation, *github.Response, error) {
		return client.Apps.ListUserInstallations(ctx, opts)
	})
	if err != nil {
		return false, err
	}
	for _, installation := range installations {
		if !strings.EqualFold(installation.GetAccount().GetLogin(), repo.owner) {
			continue
		}
		if installation.GetRepositorySelection() == "all" {
			return true, nil
		}
		repos, err := allPages(func(opts *github.ListOptions) ([]*github.Repository, *github.Response, error) {
			list, response, err := client.Apps.ListUserRepos(ctx, installation.GetID(), opts)
			if list == nil {
				return nil, response, err
			}
			return list.Repositories, response, err
		})
		if err != nil {
			return false, err
		}
		return slices.ContainsFunc(repos, func(r *github.Repository) bool {
			return strings.EqualFold(r.GetName(), repo.name)
		}), nil
	}
	return false, nil
}

// waitUntilInstalled polls until the app is installed on the repo.
func waitUntilInstalled(ctx context.Context, repo repoRef) error {
	client, err := newClient(ctx)
	if err != nil {
		return err
	}
	err = poll(ctx, func(ctx context.Context) bool {
		ok, _ := installed(ctx, client, repo)
		return ok
	})
	if err != nil {
		return fmt.Errorf("%w: %s, %w", ErrNotInstalled, repo, err)
	}
	return nil
}

// poll runs done every pollInterval until it's true, for up to waitTimeout.
func poll(ctx context.Context, done func(context.Context) bool) error {
	ctx, cancel := context.WithTimeout(ctx, waitTimeout)
	defer cancel()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for !done(ctx) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	return nil
}

// waitForInstall shows the install box until the app can see the repo. Ctrl+C skips the wait, not
// the whole command, so bootstrap goes on with the manual steps.
func waitForInstall(ctx context.Context, repo repoRef) error {
	waitCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	err := withBox(waitCtx, ActionBox("Install the "+AppSlug+" GitHub App", InstallURL(),
		"Install it on "+repo.owner+" at the link below, with access to "+repo.name+".",
		"Not in the list? Create the repo on GitHub first, then come back to this page.",
		"In an organization, an owner may have to approve it first.",
		"",
		hintStyle.Render("clusteraid goes on by itself once the app can see the repo.  •  Ctrl+C to stop"),
	), "The "+AppSlug+" app can see "+repo.String(), func(ctx context.Context) error {
		OpenInBrowser(InstallURL())
		return waitUntilInstalled(ctx, repo)
	})
	if err != nil && waitCtx.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("%w: %s, skipped", ErrNotInstalled, repo)
	}
	return err
}

// OpenPR opens a pull request from head into base and returns its URL.
func OpenPR(ctx context.Context, repoURL, base, head, title string) (string, error) {
	repo, err := parseRepo(repoURL)
	if err != nil {
		return "", err
	}
	pr, err := openPR(ctx, repo, base, head, title)
	if err != nil {
		return "", err
	}
	return pr.GetHTMLURL(), nil
}

func openPR(ctx context.Context, repo repoRef, base, head, title string) (*github.PullRequest, error) {
	var pr *github.PullRequest
	err := call(ctx, repo, func(client *github.Client) error {
		var err error
		pr, _, err = client.PullRequests.Create(ctx, repo.owner, repo.name, &github.NewPullRequest{
			Title: &title, Head: &head, Base: &base,
		})
		// A re-run, like cluster lockdown's fixed branch, finds its pull request open already.
		if statusOf(err) == http.StatusUnprocessableEntity {
			open, _, listErr := client.PullRequests.List(ctx, repo.owner, repo.name, &github.PullRequestListOptions{
				Head: repo.owner + ":" + head, Base: base, State: "open",
			})
			if listErr == nil && len(open) > 0 {
				pr, err = open[0], nil
			}
		}
		return err
	})
	if statusOf(err) != 0 {
		return nil, fmt.Errorf("GitHub didn't open the pull request: %s", reason(err))
	}
	return pr, err
}

// OpenAndMergePR opens a pull request from head into base and merges it. prURL is set once the pull
// request exists. The error is ErrNotMerged, with GitHub's reason, when it's open but GitHub won't
// merge it, for example when branch protection wants a review.
func OpenAndMergePR(ctx context.Context, repoURL, base, head, title string) (prURL string, err error) {
	repo, err := parseRepo(repoURL)
	if err != nil {
		return "", err
	}
	pr, err := openPR(ctx, repo, base, head, title)
	if err != nil {
		return "", err
	}
	prURL = pr.GetHTMLURL()

	client, err := newClient(ctx)
	if err != nil {
		return prURL, err
	}
	// A merge commit keeps clusteraid's own commit on base. A repo that allows none gets a squash
	// merge, which WaitUntilPRMerged finds by content.
	options := &github.PullRequestOptions{MergeMethod: "merge"}
	// Right after the pull request opens, GitHub may still be working out if it can merge it: its state
	// is unknown, or a merge says it isn't mergeable. Anything else, like a required review, won't
	// change by waiting.
	for attempt := 1; ; attempt++ {
		pull, _, err := client.PullRequests.Get(ctx, repo.owner, repo.name, pr.GetNumber())
		if err != nil {
			return prURL, fmt.Errorf("%w: %s", ErrNotMerged, reason(err))
		}
		if why, ok := waitsForPeople[pull.GetMergeableState()]; ok {
			return prURL, fmt.Errorf("%w: %s", ErrNotMerged, why)
		}
		if pull.GetMergeableState() == "unknown" && attempt < mergeAttempts {
			if err := pause(ctx); err != nil {
				return prURL, err
			}
			continue
		}

		_, _, err = client.PullRequests.Merge(ctx, repo.owner, repo.name, pr.GetNumber(), "", options)
		switch {
		case err == nil:
			return prURL, nil
		case ctx.Err() != nil:
			return prURL, ctx.Err()
		case options.MergeMethod == "merge" &&
			strings.Contains(strings.ToLower(reason(err)), "merge commits are not allowed"):
			options.MergeMethod = "squash"
			continue
		case attempt == mergeAttempts || !strings.Contains(strings.ToLower(reason(err)), "not mergeable"):
			return prURL, fmt.Errorf("%w: %s", ErrNotMerged, reason(err))
		}
		if err := pause(ctx); err != nil {
			return prURL, err
		}
	}
}

// waitsForPeople says why a pull request in each of these states waits for a person. A repo admin's
// token bypasses classic branch protection, so clusteraid checks the state rather than letting the
// merge go through.
var waitsForPeople = map[string]string{
	"blocked": "branch protection wants a review or passing checks first",
	"behind":  "branch protection wants the branch up to date with the base first",
	"dirty":   "it has merge conflicts",
	"draft":   "it's a draft",
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(pollInterval):
		return nil
	}
}
