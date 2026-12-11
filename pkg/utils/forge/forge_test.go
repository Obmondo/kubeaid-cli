// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package forge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeCLIs stands in for gh, glab and tea: installed lists the CLIs on PATH,
// loggedIn the ones logged in, and replies maps a command line prefix to its output.
type fakeCLIs struct {
	installed map[string]bool
	loggedIn  map[string]bool
	teaLogins string
	replies   map[string]string
	failures  map[string]error
	calls     []string
}

func (f *fakeCLIs) install(t *testing.T) {
	t.Helper()
	oldLookPath, oldRun := lookPath, run
	t.Cleanup(func() { lookPath, run = oldLookPath, oldRun })

	lookPath = func(name string) (string, error) {
		if f.installed[name] {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	run = func(_ context.Context, name string, args ...string) (string, error) {
		call := name + " " + strings.Join(args, " ")
		f.calls = append(f.calls, call)
		if len(args) >= 2 && args[0] == "auth" && args[1] == "status" {
			if f.loggedIn[name] {
				return "", nil
			}
			return "", errors.New("not logged in")
		}
		if name == "tea" && len(args) >= 2 && args[0] == "logins" {
			return f.teaLogins, nil
		}
		for prefix, err := range f.failures {
			if strings.HasPrefix(call, prefix) {
				return "", err
			}
		}
		for prefix, reply := range f.replies {
			if strings.HasPrefix(call, prefix) {
				return reply, nil
			}
		}
		return "", nil
	}
}

func TestDetect(t *testing.T) {
	tests := []struct {
		name      string
		repoURL   string
		fake      fakeCLIs
		wantKind  Kind
		wantNil   bool
		wantHost  string
		wantLogin string
	}{
		{
			name:     "github.com with gh logged in",
			repoURL:  "git@github.com:acme/kubeaid-config.git",
			fake:     fakeCLIs{installed: map[string]bool{"gh": true}, loggedIn: map[string]bool{"gh": true}},
			wantKind: GitHub,
			wantHost: "github.com",
		},
		{
			name:    "github.com with gh logged out",
			repoURL: "git@github.com:acme/kubeaid-config.git",
			fake:    fakeCLIs{installed: map[string]bool{"gh": true}},
			wantNil: true,
		},
		{
			name:    "github.com never tries glab",
			repoURL: "https://github.com/acme/kubeaid-config",
			fake:    fakeCLIs{installed: map[string]bool{"glab": true}, loggedIn: map[string]bool{"glab": true}},
			wantNil: true,
		},
		{
			name:     "gitlab.com with glab logged in",
			repoURL:  "git@gitlab.com:acme/kubeaid-config.git",
			fake:     fakeCLIs{installed: map[string]bool{"glab": true, "gh": true}, loggedIn: map[string]bool{"glab": true, "gh": true}},
			wantKind: GitLab,
			wantHost: "gitlab.com",
		},
		{
			name:    "self-hosted Gitea over SSH with a port",
			repoURL: "ssh://git@git.example.com:2222/acme/kubeaid-config.git",
			fake: fakeCLIs{
				installed: map[string]bool{"tea": true},
				teaLogins: `[{"name":"other","url":"https://gitea.com"},{"name":"work","url":"https://git.example.com"}]`,
			},
			wantKind:  Gitea,
			wantHost:  "git.example.com",
			wantLogin: "work",
		},
		{
			name:    "self-hosted with no tea login for the host falls through to glab",
			repoURL: "git@git.example.com:acme/kubeaid-config.git",
			fake: fakeCLIs{
				installed: map[string]bool{"tea": true, "glab": true},
				loggedIn:  map[string]bool{"glab": true},
				teaLogins: `[{"name":"other","url":"https://gitea.com"}]`,
			},
			wantKind: GitLab,
			wantHost: "git.example.com",
		},
		{
			name:    "no CLI installed",
			repoURL: "git@git.example.com:acme/kubeaid-config.git",
			fake:    fakeCLIs{},
			wantNil: true,
		},
		{
			name:    "unparsable URL",
			repoURL: "not a repo",
			fake:    fakeCLIs{installed: map[string]bool{"gh": true}, loggedIn: map[string]bool{"gh": true}},
			wantNil: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.fake.install(t)
			client := Detect(context.Background(), tt.repoURL)
			if tt.wantNil {
				assert.Nil(t, client)
				return
			}
			require.NotNil(t, client)
			assert.Equal(t, tt.wantKind, client.Kind)
			assert.Equal(t, tt.wantHost, client.Host)
			assert.Equal(t, "acme/kubeaid-config", client.RepoName())
			assert.Equal(t, tt.wantLogin, client.login)
		})
	}
}

func TestDetect_GitLabSubgroup(t *testing.T) {
	fake := fakeCLIs{installed: map[string]bool{"glab": true}, loggedIn: map[string]bool{"glab": true}}
	fake.install(t)

	for _, repoURL := range []string{
		"git@gitlab.com:acme/platform/kubeaid-config.git",
		"ssh://git@gitlab.com/acme/platform/kubeaid-config.git",
		"https://gitlab.com/acme/platform/kubeaid-config",
	} {
		client := Detect(context.Background(), repoURL)
		require.NotNil(t, client, repoURL)
		assert.Equal(t, "acme/platform/kubeaid-config", client.RepoName(), repoURL)
		assert.Equal(t, "projects/acme%2Fplatform%2Fkubeaid-config", client.projectPath(), repoURL)
	}
}

func TestDeployKeys(t *testing.T) {
	tests := []struct {
		name     string
		client   Client
		reply    string
		wantCall string
		want     map[string]bool
	}{
		{
			name:     "GitHub, two pages",
			client:   Client{Kind: GitHub, Host: "github.com", Owner: "acme", Repo: "cfg"},
			reply:    `[{"key":"ssh-ed25519 AAAA1","read_only":true}][{"key":"ssh-ed25519 AAAA2 c","read_only":false}]`,
			wantCall: "gh api --hostname github.com --paginate repos/acme/cfg/keys",
			want:     map[string]bool{"ssh-ed25519 AAAA1": false, "ssh-ed25519 AAAA2": true},
		},
		{
			name:     "GitLab",
			client:   Client{Kind: GitLab, Host: "gitlab.com", Owner: "acme", Repo: "cfg"},
			reply:    `[{"key":"ssh-ed25519 AAAA1","can_push":false},{"key":"ssh-ed25519 AAAA2","can_push":true}]`,
			wantCall: "glab api --hostname gitlab.com --paginate projects/acme%2Fcfg/deploy_keys",
			want:     map[string]bool{"ssh-ed25519 AAAA1": false, "ssh-ed25519 AAAA2": true},
		},
		{
			name:     "Gitea",
			client:   Client{Kind: Gitea, Host: "git.example.com", Owner: "acme", Repo: "cfg", login: "work"},
			reply:    `[{"key":"ssh-ed25519 AAAA1","read_only":true}]`,
			wantCall: "tea api --login work repos/acme/cfg/keys?limit=50",
			want:     map[string]bool{"ssh-ed25519 AAAA1": false},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := fakeCLIs{replies: map[string]string{tt.wantCall: tt.reply}}
			fake.install(t)
			got, err := tt.client.DeployKeys(context.Background())
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, []string{tt.wantCall}, fake.calls)
		})
	}
}

func TestAddDeployKey(t *testing.T) {
	const key = "ssh-ed25519 AAAA1 comment\n"
	tests := []struct {
		name   string
		client Client
		write  bool
		want   string
	}{
		{
			name:   "GitHub read-only, pinned to github.com",
			client: Client{Kind: GitHub, Host: "github.com", Owner: "acme", Repo: "cfg"},
			want: "gh api --hostname github.com --method POST -f title=argocd -f key=ssh-ed25519 AAAA1 comment " +
				"-F read_only=true repos/acme/cfg/keys",
		},
		{
			name:   "GitLab with push",
			client: Client{Kind: GitLab, Host: "gitlab.com", Owner: "acme", Repo: "cfg"},
			write:  true,
			want: "glab api --hostname gitlab.com --method POST -f title=argocd -f key=ssh-ed25519 AAAA1 comment " +
				"-F can_push=true projects/acme%2Fcfg/deploy_keys",
		},
		{
			name:   "Gitea with push",
			client: Client{Kind: Gitea, Host: "git.example.com", Owner: "acme", Repo: "cfg", login: "work"},
			write:  true,
			want: "tea api --login work --method POST -f title=argocd -f key=ssh-ed25519 AAAA1 comment " +
				"-F read_only=false repos/acme/cfg/keys",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := fakeCLIs{}
			fake.install(t)
			require.NoError(t, tt.client.AddDeployKey(context.Background(), "argocd", key, tt.write))
			assert.Equal(t, []string{tt.want}, fake.calls)
		})
	}
}

func TestOpenPR(t *testing.T) {
	t.Run("GitHub opens a new one", func(t *testing.T) {
		fake := fakeCLIs{replies: map[string]string{
			"gh api --hostname github.com repos/acme/cfg/pulls?state=open&head=acme%3Akubeaid-x&base=main": `[]`,
			"gh api --hostname github.com --method POST":                                                   `{"number":7,"html_url":"https://github.com/acme/cfg/pull/7"}`,
		}}
		fake.install(t)
		client := Client{Kind: GitHub, Host: "github.com", Owner: "acme", Repo: "cfg"}

		pr, err := client.OpenPR(context.Background(), "main", "kubeaid-x", "title", "body")
		require.NoError(t, err)
		assert.Equal(t, &PR{Number: 7, URL: "https://github.com/acme/cfg/pull/7"}, pr)
		require.Len(t, fake.calls, 2)
		assert.Equal(t, "gh api --hostname github.com --method POST -f head=kubeaid-x -f base=main "+
			"-f title=title -f body=body repos/acme/cfg/pulls", fake.calls[1])
	})

	t.Run("GitLab reuses the open one", func(t *testing.T) {
		fake := fakeCLIs{replies: map[string]string{
			"glab api --hostname gitlab.com projects/acme%2Fcfg/merge_requests?state=opened&source_branch=kubeaid-x&target_branch=main": `[{"iid":3,"web_url":"https://gitlab.com/acme/cfg/-/merge_requests/3"}]`,
		}}
		fake.install(t)
		client := Client{Kind: GitLab, Host: "gitlab.com", Owner: "acme", Repo: "cfg"}

		pr, err := client.OpenPR(context.Background(), "main", "kubeaid-x", "title", "body")
		require.NoError(t, err)
		assert.Equal(t, &PR{Number: 3, URL: "https://gitlab.com/acme/cfg/-/merge_requests/3"}, pr)
		assert.Len(t, fake.calls, 1, "no new merge request")
	})

	t.Run("Gitea skips open PRs of other branches", func(t *testing.T) {
		fake := fakeCLIs{replies: map[string]string{
			"tea api --login work repos/acme/cfg/pulls?state=open&limit=50": `[{"number":1,"html_url":"u1","head":{"ref":"other"},"base":{"ref":"main"}}]`,
			"tea api --login work --method POST":                            `{"number":2,"html_url":"https://git.example.com/acme/cfg/pulls/2"}`,
		}}
		fake.install(t)
		client := Client{Kind: Gitea, Host: "git.example.com", Owner: "acme", Repo: "cfg", login: "work"}

		pr, err := client.OpenPR(context.Background(), "main", "kubeaid-x", "title", "body")
		require.NoError(t, err)
		assert.Equal(t, 2, pr.Number)
	})

	t.Run("a refusal comes back as the forge's reason", func(t *testing.T) {
		fake := fakeCLIs{
			replies:  map[string]string{"gh api --hostname github.com repos/": `[]`},
			failures: map[string]error{"gh api --hostname github.com --method POST": errors.New("No commits between main and kubeaid-x")},
		}
		fake.install(t)
		client := Client{Kind: GitHub, Host: "github.com", Owner: "acme", Repo: "cfg"}

		_, err := client.OpenPR(context.Background(), "main", "kubeaid-x", "title", "body")
		assert.EqualError(t, err, "No commits between main and kubeaid-x")
	})
}

func TestMergePR(t *testing.T) {
	tests := []struct {
		name   string
		client Client
		want   string
	}{
		{
			"GitHub",
			Client{Kind: GitHub, Host: "github.com", Owner: "acme", Repo: "cfg"},
			"gh api --hostname github.com --method PUT -f merge_method=merge repos/acme/cfg/pulls/7/merge",
		},
		{
			"GitLab",
			Client{Kind: GitLab, Host: "gitlab.com", Owner: "acme", Repo: "cfg"},
			"glab api --hostname gitlab.com --method PUT projects/acme%2Fcfg/merge_requests/7/merge",
		},
		{
			"Gitea",
			Client{Kind: Gitea, Host: "git.example.com", Owner: "acme", Repo: "cfg", login: "work"},
			"tea api --login work --method POST -f Do=merge repos/acme/cfg/pulls/7/merge",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := fakeCLIs{}
			fake.install(t)
			require.NoError(t, tt.client.MergePR(context.Background(), &PR{Number: 7}))
			assert.Equal(t, []string{tt.want}, fake.calls)
		})
	}
}

func TestMergePR_GitLabRetriesOnlyWhileChecking(t *testing.T) {
	oldDelay := mergeRetryDelay
	mergeRetryDelay = time.Millisecond
	t.Cleanup(func() { mergeRetryDelay = oldDelay })

	const mergeCall = "glab api --hostname gitlab.com --method PUT"
	tests := []struct {
		name       string
		status     string
		wantMerges int
	}{
		{"still checking: waits it out", `{"detailed_merge_status":"checking","merge_status":"checking"}`, mergeRetries},
		{"conflict: says no straight away", `{"detailed_merge_status":"conflict","merge_status":"cannot_be_merged"}`, 1},
		{"no permission: says no straight away", `{"detailed_merge_status":"not_approved"}`, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := fakeCLIs{
				failures: map[string]error{mergeCall: errors.New("405 Method Not Allowed")},
				replies:  map[string]string{"glab api --hostname gitlab.com projects/": tt.status},
			}
			fake.install(t)
			client := Client{Kind: GitLab, Host: "gitlab.com", Owner: "acme", Repo: "cfg"}

			err := client.MergePR(context.Background(), &PR{Number: 7})

			assert.EqualError(t, err, "405 Method Not Allowed")
			merges := 0
			for _, call := range fake.calls {
				if strings.HasPrefix(call, mergeCall) {
					merges++
				}
			}
			assert.Equal(t, tt.wantMerges, merges)
		})
	}
}

func TestRefusalsAreErrRefused(t *testing.T) {
	for _, reason := range []string{
		"Bad credentials (HTTP 401)", "401 Unauthorized", "HTTP 403: Resource not accessible by integration",
		"404 Not Found", "not found", "user does not exist [uid: 0, name: ]",
	} {
		fake := fakeCLIs{failures: map[string]error{"gh api": errors.New(reason)}}
		fake.install(t)
		client := Client{Kind: GitHub, Host: "github.com", Owner: "acme", Repo: "cfg"}

		_, err := client.PRState(context.Background(), &PR{Number: 7})
		require.ErrorIs(t, err, ErrRefused, reason)
		assert.EqualError(t, err, reason, "the forge's reason reads as is")
	}

	fake := fakeCLIs{failures: map[string]error{"gh api": errors.New("error connecting to api.github.com")}}
	fake.install(t)
	client := Client{Kind: GitHub, Host: "github.com", Owner: "acme", Repo: "cfg"}
	_, err := client.PRState(context.Background(), &PR{Number: 7})
	assert.NotErrorIs(t, err, ErrRefused, "a network error is worth asking again")
}

func TestDetect_HasADeadline(t *testing.T) {
	fake := fakeCLIs{installed: map[string]bool{"gh": true}}
	fake.install(t)
	var deadlineSet bool
	run = func(ctx context.Context, _ string, _ ...string) (string, error) {
		_, deadlineSet = ctx.Deadline()
		return "", nil
	}

	Detect(context.Background(), "git@github.com:acme/cfg.git")
	assert.True(t, deadlineSet, "gh auth status goes over the network, so it can't wait forever")
}

func TestPRState(t *testing.T) {
	tests := []struct {
		name  string
		kind  Kind
		reply string
		want  PRState
	}{
		{"GitHub open", GitHub, `{"state":"open","merged":false}`, PROpen},
		{"GitHub merged", GitHub, `{"state":"closed","merged":true}`, PRMerged},
		{"GitHub closed", GitHub, `{"state":"closed","merged":false}`, PRClosed},
		{"GitLab merged", GitLab, `{"state":"merged"}`, PRMerged},
		{"GitLab closed", GitLab, `{"state":"closed"}`, PRClosed},
		{"GitLab locked is still open", GitLab, `{"state":"locked"}`, PROpen},
		{"Gitea merged", Gitea, `{"state":"closed","merged":true}`, PRMerged},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := Client{Kind: tt.kind, Host: "h", Owner: "acme", Repo: "cfg", login: "work"}
			fake := fakeCLIs{replies: map[string]string{client.CLI() + " api": tt.reply}}
			fake.install(t)
			got, err := client.PRState(context.Background(), &PR{Number: 7})
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAPIErrorMessage(t *testing.T) {
	assert.Equal(t, "key is already in use",
		apiErrorMessage(`{"message":"Validation Failed","errors":[{"message":"key is already in use"}]}`))
	assert.Equal(t, "405 Method Not Allowed", apiErrorMessage(`{"message":"405 Method Not Allowed"}`))
	assert.Equal(t, `{"key":["has already been taken"]}`, apiErrorMessage(`{"message":{"key":["has already been taken"]}}`))
	assert.Empty(t, apiErrorMessage("not json"))
}

func TestKeyMaterial(t *testing.T) {
	assert.Equal(t, "ssh-ed25519 AAAA", KeyMaterial("ssh-ed25519 AAAA me@host"))
	assert.Equal(t, "garbage", KeyMaterial("garbage"))
}

func TestGiteaErrorsAreErrors(t *testing.T) {
	// tea api exits 0 on HTTP errors; the body is the only sign.
	fake := fakeCLIs{replies: map[string]string{
		"tea api": `{"errors":null,"message":"Key content has been used as non-deploy key","url":"http://localhost:3168/api/swagger"}`,
	}}
	fake.install(t)
	client := Client{Kind: Gitea, Host: "localhost", Owner: "acme", Repo: "cfg", login: "work"}

	err := client.AddDeployKey(context.Background(), "push", "ssh-ed25519 AAAA", true)
	assert.EqualError(t, err, "Key content has been used as non-deploy key")

	_, err = client.PRState(context.Background(), &PR{Number: 7})
	assert.Error(t, err)
}

func TestGiteaError(t *testing.T) {
	message, failed := giteaError(`{"message":"not found","url":"https://git.example.com/api/swagger"}`)
	assert.True(t, failed)
	assert.Equal(t, "not found", message)

	_, failed = giteaError(`{"number":2,"html_url":"https://git.example.com/acme/cfg/pulls/2","url":"https://git.example.com/api/v1/repos/acme/cfg/pulls/2"}`)
	assert.False(t, failed, "a PR has a url too, but not the docs link")

	_, failed = giteaError(`[{"key":"ssh-ed25519 AAAA"}]`)
	assert.False(t, failed)
}
