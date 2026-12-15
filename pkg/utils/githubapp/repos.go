// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package githubapp

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/google/go-github/v88/github"
)

// Repo is a repo both the user and the app can reach.
type Repo struct {
	FullName string
	SSHURL   string
	Empty    bool
	PushedAt time.Time
	// NotAdmin is true when GitHub says the user isn't an admin of the repo, so deploy keys can't be
	// added to it. It's false when GitHub doesn't say.
	NotAdmin bool
}

// Account is a user or an organization the app is installed on.
type Account struct {
	Login string
	// AllRepos is true when the app sees every repo of the account, new ones included.
	AllRepos bool
	// SettingsURL is where the account's owner picks the repos the app sees.
	SettingsURL string
}

// Access is what the logged-in user reaches through the app.
type Access struct {
	User     string
	Accounts []Account
	Repos    []Repo
}

// ListAccess lists every repo the user reaches through the app, on all its installations.
func ListAccess(ctx context.Context) (Access, error) {
	var access Access
	_, err := withLogin(ctx, func(client *github.Client) error {
		access = Access{}
		user, _, err := client.Users.Get(ctx, "")
		if err != nil {
			return err
		}
		access.User = user.GetLogin()

		installations, err := allPages(func(opts *github.ListOptions) ([]*github.Installation, *github.Response, error) {
			return client.Apps.ListUserInstallations(ctx, opts)
		})
		if err != nil {
			return err
		}
		for _, installation := range installations {
			access.Accounts = append(access.Accounts, accountOf(installation))
			repos, err := allPages(func(opts *github.ListOptions) ([]*github.Repository, *github.Response, error) {
				list, response, err := client.Apps.ListUserRepos(ctx, installation.GetID(), opts)
				if list == nil {
					return nil, response, err
				}
				return list.Repositories, response, err
			})
			if err != nil {
				return err
			}
			for _, repo := range repos {
				access.Repos = append(access.Repos, Repo{
					FullName: repo.GetFullName(),
					SSHURL:   repo.GetSSHURL(),
					Empty:    repo.GetSize() == 0,
					PushedAt: repo.GetPushedAt().Time,
					NotAdmin: repo.Permissions != nil && !repo.Permissions.GetAdmin(),
				})
			}
		}
		return nil
	})
	if statusOf(err) != 0 {
		return Access{}, fmt.Errorf("GitHub didn't list your repos: %s", reason(err))
	}
	return access, err
}

func accountOf(installation *github.Installation) Account {
	login := installation.GetAccount().GetLogin()
	settingsURL := webURL + "/settings/installations/" + strconv.FormatInt(installation.GetID(), 10)
	if installation.GetAccount().GetType() == "Organization" {
		settingsURL = webURL + "/organizations/" + login + "/settings/installations/" +
			strconv.FormatInt(installation.GetID(), 10)
	}
	return Account{
		Login:       login,
		AllRepos:    installation.GetRepositorySelection() == "all",
		SettingsURL: settingsURL,
	}
}

// allPages calls list for every page, 100 items at a time.
func allPages[T any](list func(*github.ListOptions) ([]T, *github.Response, error)) ([]T, error) {
	var all []T
	opts := &github.ListOptions{PerPage: 100}
	for {
		items, response, err := list(opts)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if response == nil || response.NextPage == 0 {
			return all, nil
		}
		opts.Page = response.NextPage
	}
}

// NewRepoURL is GitHub's new repository page with the owner and name filled in.
func NewRepoURL(owner, name string) string {
	query := url.Values{"owner": {owner}, "name": {name}, "visibility": {"private"}}
	return webURL + "/new?" + query.Encode()
}

// WaitForRepo shows box until the app can see owner/name, for up to 10 minutes.
func WaitForRepo(ctx context.Context, owner, name, box string) error {
	repo := repoRef{owner, name}
	client, err := newClient(ctx)
	if err != nil {
		return err
	}
	return withBox(ctx, box, repo.String()+" is ready, and the "+AppSlug+" app can see it", func(ctx context.Context) error {
		if err := poll(ctx, func(ctx context.Context) bool { return canSee(ctx, client, repo) }); err != nil {
			return fmt.Errorf("the %s GitHub App can't see %s: %w", AppSlug, repo, err)
		}
		return nil
	})
}

// WaitForNewRepo shows box until the user reaches a repo that isn't in known, for up to 10 minutes,
// and returns the new list. It looks for a new name rather than a bigger count, so it also notices a
// repo given to the app while another is taken away.
func WaitForNewRepo(ctx context.Context, known []Repo, box string) (Access, error) {
	seen := map[string]bool{}
	for _, repo := range known {
		seen[repo.FullName] = true
	}
	var access Access
	err := withBox(ctx, box, "The "+AppSlug+" app can see a new repo", func(ctx context.Context) error {
		return poll(ctx, func(ctx context.Context) bool {
			var err error
			if access, err = ListAccess(ctx); err != nil {
				return false
			}
			for _, repo := range access.Repos {
				if !seen[repo.FullName] {
					return true
				}
			}
			return false
		})
	})
	if err != nil {
		return Access{}, fmt.Errorf("no new repo for the %s GitHub App: %w", AppSlug, err)
	}
	return access, nil
}
