// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"fmt"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/clusteraid/pkg/utils/githubapp"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

// With 98 repos, the likely ones come first: kubeaid, then config, then empty, newest first.
func TestSortRepos(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	repos := []githubapp.Repo{
		{FullName: "you/dotfiles", PushedAt: now.Add(-time.Hour)},
		{FullName: "you/new-thing", Empty: true},
		{FullName: "you/app-config", PushedAt: now.Add(-48 * time.Hour)},
		{FullName: "you/kubeaid-config-old", PushedAt: now.Add(-90 * 24 * time.Hour)},
		{FullName: "acme/KubeAid-config", PushedAt: now.Add(-24 * time.Hour)},
	}
	sortRepos(repos)

	names := make([]string, 0, len(repos))
	for _, repo := range repos {
		names = append(names, repo.FullName)
	}
	assert.Equal(t, []string{
		"acme/KubeAid-config", "you/kubeaid-config-old", "you/app-config", "you/new-thing", "you/dotfiles",
	}, names)
}

func TestRepoOptions(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	options := repoOptions([]githubapp.Repo{
		{FullName: "you/kubeaid-config", Empty: true},
		{FullName: "acme/infra", PushedAt: now.Add(-3 * 24 * time.Hour)},
	}, now)

	// Names line up, and the value is the repo's name, not its label.
	assert.Equal(t, "you/kubeaid-config   empty", options[0].Key)
	assert.Equal(t, "you/kubeaid-config", options[0].Value)
	assert.Equal(t, "acme/infra           updated 3 days ago", options[1].Key)
	assert.Equal(t, "Create a new private repo…", options[2].Key)
	assert.Equal(t, pickCreate, options[2].Value)
	assert.Equal(t, pickNotListed, options[3].Value)

	// A new user has no repo the app can see: creating one comes first.
	options = repoOptions(nil, now)
	assert.Equal(t, "Create a new private repo…", options[0].Key)
	assert.Equal(t, "A repo I already have…", options[1].Key)
}

func TestRepoHint(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	assert.Equal(t, "empty", repoHint(githubapp.Repo{Empty: true}, now))
	assert.Equal(t, "updated today", repoHint(githubapp.Repo{PushedAt: now.Add(-time.Hour)}, now))
	assert.Equal(t, "updated yesterday", repoHint(githubapp.Repo{PushedAt: now.Add(-30 * time.Hour)}, now))
	assert.Equal(t, "updated 4 months ago", repoHint(githubapp.Repo{PushedAt: now.Add(-125 * 24 * time.Hour)}, now))
	// GitHub sends no push time for a repo nobody pushed to.
	assert.Empty(t, repoHint(githubapp.Repo{}, now))
}

func TestKeyLabel(t *testing.T) {
	assert.Equal(t, "cardno:13_819_986", keyLabel("ssh-rsa AAAAB3NzaC1yc2EAAAADAQAB cardno:13_819_986"))
	assert.Equal(t, "you@laptop work", keyLabel("ssh-ed25519 AAAAC3Nz you@laptop work"))
	assert.Equal(t, "ssh-ed25519 …5P9bxyz1", keyLabel("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJL9G5P9bxyz1"))
}

// With many repos, the list shows the likeliest few and a search for the rest.
func TestRepoOptionsLongList(t *testing.T) {
	repos := make([]githubapp.Repo, 98)
	for i := range repos {
		repos[i] = githubapp.Repo{FullName: fmt.Sprintf("you/repo-%02d", i), Empty: true}
	}
	options := repoOptions(repos, time.Now())

	require.Len(t, options, repoListShown+3)
	assert.Equal(t, "you/repo-00", options[0].Value)
	assert.Equal(t, "Search all 98 repos…", options[repoListShown].Key)
	assert.Equal(t, pickSearch, options[repoListShown].Value)
	assert.Equal(t, pickCreate, options[repoListShown+1].Value)
}

func TestFindRepo(t *testing.T) {
	repos := []githubapp.Repo{
		{FullName: "you/kubeaid-config"}, {FullName: "acme/kubeaid-config"}, {FullName: "you/infra"}, {FullName: "you/infra-old"},
	}
	tests := []struct {
		typed, want, wantErr string
	}{
		{typed: "  You/Infra ", want: "you/infra"},
		{typed: "infra", want: "you/infra"},
		{typed: "infra-o", want: "you/infra-old"},
		{typed: "acme", want: "acme/kubeaid-config"},
		{typed: "kubeaid-config", wantErr: "you/kubeaid-config, acme/kubeaid-config match: type more of the name"},
		{typed: "nope", wantErr: `can't see a repo with "nope" in its name`},
		{typed: " ", wantErr: errRequired.Error()},
	}
	for _, tt := range tests {
		got, err := findRepo(repos, tt.typed)
		if tt.wantErr != "" {
			assert.ErrorContains(t, err, tt.wantErr, tt.typed)
			continue
		}
		require.NoError(t, err, tt.typed)
		assert.Equal(t, tt.want, got, tt.typed)
	}
}

// Moving down the list keeps every repo on screen. With a height set, huh pinned the cursor to the
// top row and hid the rows above it.
func TestRepoListKeepsAllRowsWhenMoving(t *testing.T) {
	var picked string
	repos := []githubapp.Repo{{FullName: "you/kubeaid-config", Empty: true}, {FullName: "you/dotfiles"}, {FullName: "you/infra"}}
	var model tea.Model = ui.NewForm(huh.NewGroup(
		huh.NewSelect[string]().Title("kubeaid-config repo:").Options(repoOptions(repos, time.Now())...).Value(&picked),
	))
	model.Init()
	model, _ = model.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyDown})
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyDown})

	view := model.View()
	for _, repo := range repos {
		assert.Contains(t, view, repo.FullName)
	}
	assert.Contains(t, view, "> you/infra")
	assert.Equal(t, "you/infra", picked)
}

func TestGitHubRepoName(t *testing.T) {
	for _, name := range []string{"kubeaid-config", "kubeaid.config_2"} {
		assert.True(t, gitHubRepoName.MatchString(name), name)
	}
	for _, name := range []string{"my config", "a/b", "ümlaut", ""} {
		assert.False(t, gitHubRepoName.MatchString(name), name)
	}
}
