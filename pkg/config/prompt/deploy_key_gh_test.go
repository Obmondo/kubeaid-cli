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

func TestFirstLine(t *testing.T) {
	assert.Equal(t, "HTTP 422: key is already in use", firstLine("\nHTTP 422: key is already in use\nmore\n"))
	assert.Empty(t, firstLine("  \n"))
}
