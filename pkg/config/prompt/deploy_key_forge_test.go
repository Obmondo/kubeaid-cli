// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

type addCall struct {
	title, key string
	write      bool
}

// fakeCLI stands in for gh, glab or tea logged in to the repo's host.
type fakeCLI struct {
	// missing is no CLI logged in to the host.
	missing    bool
	cli        string
	answer     bool
	confirmErr error
	// refuse maps a key title to the error the forge gives for it.
	refuse map[string]error
	// onRepo is the repo's deploy keys, by key material, to whether they can push.
	onRepo map[string]bool
	apiErr error

	asked bool
	adds  []addCall
}

func (f *fakeCLI) CLI() string {
	if f.cli == "" {
		return "gh"
	}
	return f.cli
}

func (f *fakeCLI) ForgeName() string {
	switch f.CLI() {
	case "glab":
		return "GitLab"
	case "tea":
		return "Gitea"
	default:
		return "GitHub"
	}
}

func (f *fakeCLI) RepoName() string { return "acme/kubeaid-config" }

func (f *fakeCLI) DeployKeys(context.Context) (map[string]bool, error) { return f.onRepo, f.apiErr }

func (f *fakeCLI) AddDeployKey(_ context.Context, title, authorizedKey string, write bool) error {
	f.adds = append(f.adds, addCall{title: title, key: authorizedKey, write: write})
	return f.refuse[title]
}

func (f *fakeCLI) install(t *testing.T) {
	t.Helper()
	origDetect, origConfirm := detectForge, confirmAddWithCLI
	t.Cleanup(func() { detectForge, confirmAddWithCLI = origDetect, origConfirm })

	detectForge = func(context.Context, string) deployKeyForge {
		if f.missing {
			return nil
		}
		return f
	}
	confirmAddWithCLI = func(deployKeyForge, []newDeployKey) (bool, error) {
		f.asked = true
		return f.answer, f.confirmErr
	}
}

var (
	argocdKey = newDeployKey{name: "kubeaid-demo-argocd", authorizedKey: "ssh-ed25519 AAAAargocd kubeaid-demo-argocd"}
	pushKey   = newDeployKey{
		name: "kubeaid-demo-push", authorizedKey: "ssh-ed25519 AAAApush kubeaid-demo-push", write: true,
	}
	agentKey = newDeployKey{
		name: "kubeaid-demo-push", authorizedKey: "ssh-ed25519 AAAAagent card", write: true, agent: true,
	}
)

const gitHubRepoURL = "git@github.com:acme/kubeaid-config.git"

func TestAddDeployKeysWithCLI_AddsBothKeys(t *testing.T) {
	cli := &fakeCLI{answer: true}
	cli.install(t)

	var out bytes.Buffer
	remaining := addDeployKeysWithCLI(t.Context(), &out, gitHubRepoURL, []newDeployKey{argocdKey, pushKey})

	assert.Empty(t, remaining)
	assert.True(t, cli.asked)
	assert.Equal(t, []addCall{
		{title: "kubeaid-demo-argocd", key: argocdKey.authorizedKey, write: false},
		{title: "kubeaid-demo-push", key: pushKey.authorizedKey, write: true},
	}, cli.adds, "ArgoCD's key must be added read-only")

	assert.Contains(t, out.String(), "Added kubeaid-demo-argocd to acme/kubeaid-config, read-only")
	assert.Contains(t, out.String(), "Added kubeaid-demo-push to acme/kubeaid-config, write access")
}

func TestAddDeployKeysWithCLI_KeepsWhatWasntAdded(t *testing.T) {
	testCases := []struct {
		name      string
		repoURL   string
		gh        fakeCLI
		keys      []newDeployKey
		want      []newDeployKey
		wantAsked bool
	}{
		{
			name:    "no CLI logged in to the repo's host",
			repoURL: gitHubRepoURL,
			gh:      fakeCLI{missing: true, answer: true},
			keys:    []newDeployKey{argocdKey, pushKey},
			want:    []newDeployKey{argocdKey, pushKey},
		},
		{
			name:      "operator says no",
			repoURL:   gitHubRepoURL,
			gh:        fakeCLI{answer: false},
			keys:      []newDeployKey{argocdKey, pushKey},
			want:      []newDeployKey{argocdKey, pushKey},
			wantAsked: true,
		},
		{
			name:      "operator aborts the question",
			repoURL:   gitHubRepoURL,
			gh:        fakeCLI{answer: true, confirmErr: errors.New("user aborted")},
			keys:      []newDeployKey{argocdKey, pushKey},
			want:      []newDeployKey{argocdKey, pushKey},
			wantAsked: true,
		},
		{
			name:    "gh refuses one key",
			repoURL: gitHubRepoURL,
			gh: fakeCLI{
				answer: true,
				refuse: map[string]error{"kubeaid-demo-push": errors.New("key is already in use")},
			},
			keys:      []newDeployKey{argocdKey, pushKey},
			want:      []newDeployKey{pushKey},
			wantAsked: true,
		},
		{
			name:      "agent push key is left to the operator",
			repoURL:   gitHubRepoURL,
			gh:        fakeCLI{answer: true},
			keys:      []newDeployKey{argocdKey, agentKey},
			want:      []newDeployKey{agentKey},
			wantAsked: true,
		},
		{
			name:    "only agent keys: nothing to ask",
			repoURL: gitHubRepoURL,
			gh:      fakeCLI{answer: true},
			keys:    []newDeployKey{agentKey},
			want:    []newDeployKey{agentKey},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cli := tc.gh
			cli.install(t)

			var out bytes.Buffer
			remaining := addDeployKeysWithCLI(t.Context(), &out, tc.repoURL, tc.keys)

			assert.Equal(t, tc.want, remaining)
			assert.Equal(t, tc.wantAsked, cli.asked)
			for _, call := range cli.adds {
				assert.NotContains(t, call.key, "AAAAagent", "agent keys are never added with a CLI")
			}
			if tc.gh.refuse != nil {
				assert.Contains(t, out.String(), "kubeaid-demo-push wasn't added: key is already in use")
			}
		})
	}
}

func TestAddWithCLITitle(t *testing.T) {
	gh := &fakeCLI{}
	assert.Equal(t, "Add both keys to acme/kubeaid-config with gh?",
		addWithCLITitle(gh, []newDeployKey{argocdKey, pushKey}))
	assert.Equal(t, "Add kubeaid-demo-argocd to acme/kubeaid-config with glab?",
		addWithCLITitle(&fakeCLI{cli: "glab"}, []newDeployKey{argocdKey}))
}

func TestAddWithCLIWording(t *testing.T) {
	gh := &fakeCLI{}
	both := []newDeployKey{argocdKey, pushKey}
	assert.Equal(t, "No, I'll add them myself", addWithCLINegative(both))
	assert.Contains(t, addWithCLIDescription(gh, both), "ArgoCD's key gets read-only access, the push key write access.")
	assert.Contains(t, addWithCLIDescription(gh, both), "GitHub removes keys added with gh")

	assert.Equal(t, "No, I'll add it myself", addWithCLINegative([]newDeployKey{pushKey}))
	assert.Contains(t, addWithCLIDescription(gh, []newDeployKey{pushKey}), "It gets write access.")
	assert.Contains(t, addWithCLIDescription(gh, []newDeployKey{argocdKey}), "It gets read-only access.")

	tea := &fakeCLI{cli: "tea"}
	assert.Contains(t, addWithCLIDescription(tea, both), "Uses your tea login")
	assert.NotContains(t, addWithCLIDescription(tea, both), "GitHub")
}

func TestAddDeployKeysWithCLI_KeysAlreadyOnRepo(t *testing.T) {
	testCases := []struct {
		name       string
		onRepo     map[string]bool
		apiErr     error
		wantAsked  bool
		wantAdded  []string
		wantRemain []newDeployKey
		wantOut    []string
	}{
		{
			name:       "both already there: nothing to ask",
			onRepo:     map[string]bool{"ssh-ed25519 AAAAargocd": false, "ssh-ed25519 AAAApush": true},
			wantRemain: nil,
			wantOut: []string{
				"kubeaid-demo-argocd is already on acme/kubeaid-config, read-only",
				"kubeaid-demo-push is already on acme/kubeaid-config, write access",
			},
		},
		{
			name:       "one there: only the other is offered",
			onRepo:     map[string]bool{"ssh-ed25519 AAAAargocd": false},
			wantAsked:  true,
			wantAdded:  []string{"kubeaid-demo-push"},
			wantRemain: nil,
			wantOut:    []string{"kubeaid-demo-argocd is already on", "Added kubeaid-demo-push"},
		},
		{
			name:       "push key there read-only: printed to fix by hand",
			onRepo:     map[string]bool{"ssh-ed25519 AAAAargocd": false, "ssh-ed25519 AAAApush": false},
			wantRemain: []newDeployKey{pushKey},
			wantOut: []string{
				"kubeaid-demo-push is on acme/kubeaid-config read-only, but needs write access: delete it there and add it again",
			},
		},
		{
			name:       "ArgoCD key there with write access: printed to fix by hand",
			onRepo:     map[string]bool{"ssh-ed25519 AAAAargocd": true},
			wantAsked:  true,
			wantAdded:  []string{"kubeaid-demo-push"},
			wantRemain: []newDeployKey{argocdKey},
			wantOut: []string{
				"kubeaid-demo-argocd is on acme/kubeaid-config with write access, but needs read-only: delete it there and add it again",
			},
		},
		{
			name:       "keys can't be read: both offered",
			apiErr:     errors.New("HTTP 404"),
			wantAsked:  true,
			wantAdded:  []string{"kubeaid-demo-argocd", "kubeaid-demo-push"},
			wantRemain: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gh := &fakeCLI{answer: true, onRepo: tc.onRepo, apiErr: tc.apiErr}
			gh.install(t)

			var out bytes.Buffer
			remaining := addDeployKeysWithCLI(t.Context(), &out, gitHubRepoURL, []newDeployKey{argocdKey, pushKey})

			assert.Equal(t, tc.wantRemain, remaining)
			assert.Equal(t, tc.wantAsked, gh.asked)
			var added []string
			for _, call := range gh.adds {
				added = append(added, call.title)
			}
			assert.Equal(t, tc.wantAdded, added)
			for _, want := range tc.wantOut {
				assert.Contains(t, out.String(), want)
			}
		})
	}
}
