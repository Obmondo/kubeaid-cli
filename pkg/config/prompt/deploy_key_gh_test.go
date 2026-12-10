// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type ghCall struct {
	args   []string
	pubKey string
}

type fakeGH struct {
	installed  bool
	loggedIn   bool
	answer     bool
	confirmErr error
	// refuse maps a key title to the error gh gives for it.
	refuse map[string]error
	// onRepo is what gh api lists as the repo's keys, one "<read_only> <key>" line each.
	onRepo string
	apiErr error

	asked bool
	calls []ghCall
}

func (f *fakeGH) install(t *testing.T) {
	t.Helper()
	origLookPath, origRun, origConfirm := ghLookPath, runGH, confirmAddByGH
	t.Cleanup(func() { ghLookPath, runGH, confirmAddByGH = origLookPath, origRun, origConfirm })

	ghLookPath = func(string) (string, error) {
		if !f.installed {
			return "", errors.New("not found")
		}
		return "/usr/bin/gh", nil
	}
	runGH = func(_ context.Context, args ...string) (string, error) {
		call := ghCall{args: args}
		if slices.Equal(args[:2], []string{"auth", "status"}) {
			f.calls = append(f.calls, call)
			if !f.loggedIn {
				return "", errors.New("You are not logged into any GitHub hosts")
			}
			return "", nil
		}
		if args[0] == "api" {
			f.calls = append(f.calls, call)
			return f.onRepo, f.apiErr
		}
		// The public key file only exists while gh runs.
		pubKey, err := os.ReadFile(args[3])
		require.NoError(t, err)
		call.pubKey = string(pubKey)
		f.calls = append(f.calls, call)

		title := args[slices.Index(args, "--title")+1]
		return "", f.refuse[title]
	}
	confirmAddByGH = func(string, []newDeployKey) (bool, error) {
		f.asked = true
		return f.answer, f.confirmErr
	}
}

func (f *fakeGH) addCalls() []ghCall {
	var calls []ghCall
	for _, call := range f.calls {
		if call.args[0] == "repo" {
			calls = append(calls, call)
		}
	}
	return calls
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

func TestAddDeployKeysWithGH_AddsBothKeys(t *testing.T) {
	gh := &fakeGH{installed: true, loggedIn: true, answer: true}
	gh.install(t)

	var out bytes.Buffer
	remaining := addDeployKeysWithGH(t.Context(), &out, gitHubRepoURL, []newDeployKey{argocdKey, pushKey})

	assert.Empty(t, remaining)
	assert.True(t, gh.asked)

	calls := gh.addCalls()
	require.Len(t, calls, 2)
	assert.Equal(t,
		[]string{
			"repo", "deploy-key", "add", calls[0].args[3], "--repo", "acme/kubeaid-config",
			"--title", "kubeaid-demo-argocd",
		},
		calls[0].args, "ArgoCD's key must be added read-only")
	assert.Equal(t, argocdKey.authorizedKey+"\n", calls[0].pubKey)
	assert.Equal(t,
		[]string{
			"repo", "deploy-key", "add", calls[1].args[3], "--repo", "acme/kubeaid-config",
			"--title", "kubeaid-demo-push", "--allow-write",
		},
		calls[1].args)
	assert.Equal(t, pushKey.authorizedKey+"\n", calls[1].pubKey)

	_, err := os.Stat(calls[0].args[3])
	assert.True(t, os.IsNotExist(err), "the temp public key file is removed")

	assert.Contains(t, out.String(), "Added kubeaid-demo-argocd to acme/kubeaid-config, read-only")
	assert.Contains(t, out.String(), "Added kubeaid-demo-push to acme/kubeaid-config, write access")
}

func TestAddDeployKeysWithGH_KeepsWhatWasntAdded(t *testing.T) {
	testCases := []struct {
		name      string
		repoURL   string
		gh        fakeGH
		keys      []newDeployKey
		want      []newDeployKey
		wantAsked bool
	}{
		{
			name:    "repo not on GitHub",
			repoURL: "git@gitea.example.com:acme/kubeaid-config.git",
			gh:      fakeGH{installed: true, loggedIn: true, answer: true},
			keys:    []newDeployKey{argocdKey, pushKey},
			want:    []newDeployKey{argocdKey, pushKey},
		},
		{
			name:    "gh not installed",
			repoURL: gitHubRepoURL,
			gh:      fakeGH{installed: false},
			keys:    []newDeployKey{argocdKey, pushKey},
			want:    []newDeployKey{argocdKey, pushKey},
		},
		{
			name:    "gh not logged in",
			repoURL: gitHubRepoURL,
			gh:      fakeGH{installed: true, loggedIn: false},
			keys:    []newDeployKey{argocdKey, pushKey},
			want:    []newDeployKey{argocdKey, pushKey},
		},
		{
			name:      "operator says no",
			repoURL:   gitHubRepoURL,
			gh:        fakeGH{installed: true, loggedIn: true, answer: false},
			keys:      []newDeployKey{argocdKey, pushKey},
			want:      []newDeployKey{argocdKey, pushKey},
			wantAsked: true,
		},
		{
			name:      "operator aborts the question",
			repoURL:   gitHubRepoURL,
			gh:        fakeGH{installed: true, loggedIn: true, answer: true, confirmErr: errors.New("user aborted")},
			keys:      []newDeployKey{argocdKey, pushKey},
			want:      []newDeployKey{argocdKey, pushKey},
			wantAsked: true,
		},
		{
			name:    "gh refuses one key",
			repoURL: gitHubRepoURL,
			gh: fakeGH{
				installed: true, loggedIn: true, answer: true,
				refuse: map[string]error{"kubeaid-demo-push": errors.New("key is already in use")},
			},
			keys:      []newDeployKey{argocdKey, pushKey},
			want:      []newDeployKey{pushKey},
			wantAsked: true,
		},
		{
			name:      "agent push key is left to the operator",
			repoURL:   gitHubRepoURL,
			gh:        fakeGH{installed: true, loggedIn: true, answer: true},
			keys:      []newDeployKey{argocdKey, agentKey},
			want:      []newDeployKey{agentKey},
			wantAsked: true,
		},
		{
			name:    "only agent keys: nothing to ask",
			repoURL: gitHubRepoURL,
			gh:      fakeGH{installed: true, loggedIn: true, answer: true},
			keys:    []newDeployKey{agentKey},
			want:    []newDeployKey{agentKey},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gh := tc.gh
			gh.install(t)

			var out bytes.Buffer
			remaining := addDeployKeysWithGH(t.Context(), &out, tc.repoURL, tc.keys)

			assert.Equal(t, tc.want, remaining)
			assert.Equal(t, tc.wantAsked, gh.asked)
			for _, call := range gh.addCalls() {
				assert.NotContains(t, call.pubKey, "AAAAagent", "agent keys are never added with gh")
			}
			if tc.gh.refuse != nil {
				assert.Contains(t, out.String(), "kubeaid-demo-push wasn't added: key is already in use")
			}
		})
	}
}

func TestAddWithGHTitle(t *testing.T) {
	assert.Equal(t, "Add both keys to acme/kubeaid-config with gh?",
		addWithGHTitle("acme/kubeaid-config", []newDeployKey{argocdKey, pushKey}))
	assert.Equal(t, "Add kubeaid-demo-argocd to acme/kubeaid-config with gh?",
		addWithGHTitle("acme/kubeaid-config", []newDeployKey{argocdKey}))
}

func TestAddWithGHWording(t *testing.T) {
	both := []newDeployKey{argocdKey, pushKey}
	assert.Equal(t, "No, I'll add them myself", addWithGHNegative(both))
	assert.Contains(t, addWithGHDescription(both), "ArgoCD's key gets read-only access, the push key write access.")

	assert.Equal(t, "No, I'll add it myself", addWithGHNegative([]newDeployKey{pushKey}))
	assert.Contains(t, addWithGHDescription([]newDeployKey{pushKey}), "It gets write access.")
	assert.Contains(t, addWithGHDescription([]newDeployKey{argocdKey}), "It gets read-only access.")
}

func TestLastLine(t *testing.T) {
	assert.Equal(t, "key is already in use", lastLine(
		"HTTP 422: Validation Failed (https://api.github.com/repos/acme/kubeaid-config/keys)\nkey is already in use\n"))
	assert.Equal(t, "not found", lastLine("not found"))
	assert.Empty(t, lastLine("  \n"))
}

func TestAddDeployKeysWithGH_KeysAlreadyOnRepo(t *testing.T) {
	testCases := []struct {
		name       string
		onRepo     string
		apiErr     error
		wantAsked  bool
		wantAdded  []string
		wantRemain []newDeployKey
		wantOut    []string
	}{
		{
			name:       "both already there: nothing to ask",
			onRepo:     "true ssh-ed25519 AAAAargocd\nfalse ssh-ed25519 AAAApush\n",
			wantRemain: nil,
			wantOut: []string{
				"kubeaid-demo-argocd is already on acme/kubeaid-config, read-only",
				"kubeaid-demo-push is already on acme/kubeaid-config, write access",
			},
		},
		{
			name:       "one there: only the other is offered",
			onRepo:     "true ssh-ed25519 AAAAargocd\n",
			wantAsked:  true,
			wantAdded:  []string{"kubeaid-demo-push"},
			wantRemain: nil,
			wantOut:    []string{"kubeaid-demo-argocd is already on", "Added kubeaid-demo-push"},
		},
		{
			name:       "push key there read-only: printed to fix by hand",
			onRepo:     "true ssh-ed25519 AAAAargocd\ntrue ssh-ed25519 AAAApush\n",
			wantRemain: []newDeployKey{pushKey},
			wantOut: []string{
				"kubeaid-demo-push is on acme/kubeaid-config read-only, but needs write access: delete it there and add it again",
			},
		},
		{
			name:       "ArgoCD key there with write access: printed to fix by hand",
			onRepo:     "false ssh-ed25519 AAAAargocd\n",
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
			gh := &fakeGH{installed: true, loggedIn: true, answer: true, onRepo: tc.onRepo, apiErr: tc.apiErr}
			gh.install(t)

			var out bytes.Buffer
			remaining := addDeployKeysWithGH(t.Context(), &out, gitHubRepoURL, []newDeployKey{argocdKey, pushKey})

			assert.Equal(t, tc.wantRemain, remaining)
			assert.Equal(t, tc.wantAsked, gh.asked)
			var added []string
			for _, call := range gh.addCalls() {
				added = append(added, call.args[slices.Index(call.args, "--title")+1])
			}
			assert.Equal(t, tc.wantAdded, added)
			for _, want := range tc.wantOut {
				assert.Contains(t, out.String(), want)
			}
		})
	}
}

func TestRepoDeployKeys_AsksGHForTheRepoKeys(t *testing.T) {
	gh := &fakeGH{installed: true, loggedIn: true, onRepo: "true ssh-ed25519 AAAA one\n"}
	gh.install(t)

	keys, err := repoDeployKeys(t.Context(), "acme/kubeaid-config")
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"ssh-ed25519 AAAA": false}, keys)
	require.Len(t, gh.calls, 1)
	assert.Equal(t, []string{"api", "--paginate", "repos/acme/kubeaid-config/keys", "--jq", `.[] | "\(.read_only) \(.key)"`},
		gh.calls[0].args)
}

func TestKeyMaterial(t *testing.T) {
	assert.Equal(t, "ssh-ed25519 AAAA", keyMaterial("ssh-ed25519 AAAA kubeaid-demo-push"))
	assert.Equal(t, "ssh-ed25519 AAAA", keyMaterial("ssh-ed25519 AAAA"))
}
