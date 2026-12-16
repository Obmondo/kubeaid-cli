// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package githubapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-github/v88/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// useTestApp points the package at a temp token file and resets the token, and undoes it after the test.
func useTestApp(t *testing.T) {
	t.Helper()
	oldID, oldSecret, oldWebURL, oldOpen, oldFile := ClientID, ClientSecret, webURL, openBrowser, tokenFile
	oldBase, oldPoll := apiBaseURL, pollInterval
	t.Cleanup(func() {
		ClientID, ClientSecret, webURL, openBrowser, tokenFile = oldID, oldSecret, oldWebURL, oldOpen, oldFile
		apiBaseURL, pollInterval = oldBase, oldPoll
		current, noLogin = nil, false
	})

	ClientID, ClientSecret = "test-client", "test-secret"
	path := filepath.Join(t.TempDir(), "github-token.json")
	tokenFile = func() (string, error) { return path, nil }
	pollInterval = time.Millisecond
	current, noLogin = nil, false
	// A desktop session, not SSH: the browser login applies.
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	t.Setenv("DISPLAY", ":0")
}

func TestBrowserLogin(t *testing.T) {
	useTestApp(t)

	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "good-code", r.Form.Get("code"))
		assert.NotEmpty(t, r.Form.Get("code_verifier"), "PKCE verifier must reach the token exchange")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"user-token","token_type":"bearer"}`))
	}))
	defer tokenServer.Close()
	webURL = tokenServer.URL

	// Stands in for GitHub redirecting the browser back to the listener.
	openBrowser = func(authURL string) error {
		parsed, err := url.Parse(authURL)
		require.NoError(t, err)
		query := parsed.Query()
		assert.Equal(t, "S256", query.Get("code_challenge_method"))
		callback := query.Get("redirect_uri")

		wrongState, err := http.Get(callback + "?state=forged&code=bad-code")
		require.NoError(t, err)
		_ = wrongState.Body.Close()
		assert.Equal(t, http.StatusNotFound, wrongState.StatusCode)

		go func() {
			response, err := http.Get(callback + "?state=" + url.QueryEscape(query.Get("state")) + "&code=good-code")
			if err == nil {
				_ = response.Body.Close()
			}
		}()
		return nil
	}

	token, err := Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "user-token", token)

	// The next run reads the saved token instead of logging in.
	current = nil
	openBrowser = func(string) error { t.Fatal("logged in again instead of using the saved token"); return nil }
	token, err = Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "user-token", token)
}

func TestTokenWithoutApp(t *testing.T) {
	useTestApp(t)
	ClientID = ""

	_, err := Token(context.Background())
	assert.ErrorIs(t, err, ErrNotConfigured)
}

// fakeAPI serves GitHub's REST API from handlers keyed by "METHOD /path", and fails on anything else.
func fakeAPI(t *testing.T, handlers map[string]http.HandlerFunc) {
	t.Helper()
	current = &oauth2.Token{AccessToken: "user-token"}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer user-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		handler, ok := handlers[r.Method+" "+r.URL.Path]
		if !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(api.Close)
	apiBaseURL = api.URL + "/"
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

const repoURL = "git@github.com:acme/kubeaid-config.git"

func TestOpenAndMergePR(t *testing.T) {
	tests := []struct {
		name        string
		mergeStatus int
		mergeBody   string
		wantErr     string
		wantCalls   int
		// squashed is true when the repo allows no merge commits, so the second try is a squash merge.
		squashed bool
	}{
		{name: "merged", mergeStatus: http.StatusOK, mergeBody: `{"merged":true}`},
		{
			name:        "branch protection wants a review",
			mergeStatus: http.StatusMethodNotAllowed,
			mergeBody:   `{"message":"At least 1 approving review is required by reviewers with write access."}`,
			wantErr:     "GitHub didn't merge the pull request: At least 1 approving review is required by reviewers with write access.",
			// Waiting won't bring the review, so there's no second try.
			wantCalls: 1,
		},
		{name: "no merge commits allowed", squashed: true, mergeStatus: http.StatusOK, mergeBody: `{"merged":true}`},
		{
			name:        "GitHub still working out if it can merge",
			mergeStatus: http.StatusMethodNotAllowed,
			mergeBody:   `{"message":"Pull Request is not mergeable"}`,
			wantErr:     "GitHub didn't merge the pull request: Pull Request is not mergeable",
			wantCalls:   mergeAttempts,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTestApp(t)
			mergeCalls := 0
			fakeAPI(t, map[string]http.HandlerFunc{
				"POST /repos/acme/kubeaid-config/pulls": func(w http.ResponseWriter, r *http.Request) {
					var body map[string]string
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					assert.Equal(t, map[string]string{"title": "add cluster", "head": "kubeaid-demo-1", "base": "main"}, body)
					reply(http.StatusCreated, `{"number":7,"html_url":"https://github.com/acme/kubeaid-config/pull/7"}`)(w, r)
				},
				"PUT /repos/acme/kubeaid-config/pulls/7/merge": func(w http.ResponseWriter, r *http.Request) {
					mergeCalls++
					var body map[string]string
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					if tt.squashed && body["merge_method"] == "merge" {
						reply(http.StatusMethodNotAllowed, `{"message":"Merge commits are not allowed on this repository."}`)(w, r)
						return
					}
					want := map[bool]string{false: "merge", true: "squash"}[tt.squashed]
					assert.Equal(t, want, body["merge_method"])
					reply(tt.mergeStatus, tt.mergeBody)(w, r)
				},
			})

			prURL, err := OpenAndMergePR(context.Background(), repoURL, "main", "kubeaid-demo-1", "add cluster")
			assert.Equal(t, "https://github.com/acme/kubeaid-config/pull/7", prURL)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrNotMerged)
			assert.EqualError(t, err, tt.wantErr)
			assert.Equal(t, tt.wantCalls, mergeCalls)
		})
	}
}

func TestEnsureDeployKey(t *testing.T) {
	const (
		argoCDKey = "ssh-ed25519 AAAA1 kubeaid-demo-argocd"
		otherKey  = `{"id":3,"key":"ssh-ed25519 AAAA9","read_only":true}`
	)
	tests := []struct {
		name        string
		onRepo      string
		addStatus   int
		addBody     string
		want        KeyResult
		wantDeleted bool
		wantAdded   bool
		wantErr     string
	}{
		{name: "added", onRepo: "[" + otherKey + "]", addStatus: http.StatusCreated, addBody: `{"id":1}`, want: KeyAdded, wantAdded: true},
		{
			name: "already on the repo", want: KeyAlreadyThere,
			// GitHub's copy has no comment, so the keys match on the key itself.
			onRepo: `[{"id":2,"key":"ssh-ed25519 AAAA1","read_only":true}]`,
		},
		{
			name: "on the repo with write access", want: KeyReplaced, wantDeleted: true, wantAdded: true,
			onRepo: `[{"id":2,"key":"ssh-ed25519 AAAA1","read_only":false}]`, addStatus: http.StatusCreated, addBody: `{"id":1}`,
		},
		{
			name: "key used elsewhere", onRepo: "[]", addStatus: http.StatusUnprocessableEntity, wantAdded: true,
			addBody: `{"message":"Validation Failed","errors":[{"resource":"PublicKey","code":"custom","message":"key is already in use"}]}`,
			wantErr: "GitHub didn't add kubeaid-demo-argocd, it's on another repo or account already " +
				"(Validation Failed: key is already in use): run config generate again and create a new key, or remove it there",
		},
		{
			name: "not a repo admin", onRepo: "[]", addStatus: http.StatusNotFound, addBody: `{"message":"Not Found"}`, wantAdded: true,
			wantErr: "GitHub didn't add kubeaid-demo-argocd: adding deploy keys needs admin access to acme/kubeaid-config",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTestApp(t)
			deleted, added := false, false
			handlers := map[string]http.HandlerFunc{
				"GET /repos/acme/kubeaid-config/keys": reply(http.StatusOK, tt.onRepo),
				"DELETE /repos/acme/kubeaid-config/keys/2": func(w http.ResponseWriter, r *http.Request) {
					deleted = true
					reply(http.StatusNoContent, "")(w, r)
				},
				"POST /repos/acme/kubeaid-config/keys": func(w http.ResponseWriter, r *http.Request) {
					added = true
					var body map[string]any
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					assert.Equal(t, map[string]any{"title": "kubeaid-demo-argocd", "key": argoCDKey, "read_only": true}, body)
					reply(tt.addStatus, tt.addBody)(w, r)
				},
			}
			// The app is installed on the repo, so a 404 on the key means the user isn't an admin.
			withInstallation(handlers, func() string { return `[{"full_name":"acme/kubeaid-config"}]` })
			fakeAPI(t, handlers)

			result, err := EnsureDeployKey(context.Background(), repoURL, "kubeaid-demo-argocd", argoCDKey, true)
			assert.Equal(t, tt.wantDeleted, deleted, "deleted")
			assert.Equal(t, tt.wantAdded, added, "added")
			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, result)
		})
	}
}

// withInstallation adds the endpoints that list the app's installation, with the repos repos returns.
func withInstallation(handlers map[string]http.HandlerFunc, repos func() string) {
	handlers["GET /user"] = reply(http.StatusOK, `{"login":"shivam"}`)
	handlers["GET /user/installations"] = reply(http.StatusOK, `{"installations":[{"id":1,"account":{"login":"acme","type":"Organization"}}]}`)
	handlers["GET /user/installations/1/repositories"] = func(w http.ResponseWriter, r *http.Request) {
		reply(http.StatusOK, `{"repositories":`+repos()+`}`)(w, r)
	}
}

// When the app isn't installed on the repo, GitHub answers 404 for a private one and 403 for a public
// one. clusteraid waits for the install, then retries.
func TestEnsureDeployKeyWaitsForInstall(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{name: "private repo", status: http.StatusNotFound, body: `{"message":"Not Found"}`},
		{name: "public repo", status: http.StatusForbidden, body: `{"message":"Resource not accessible by integration"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTestApp(t)
			var installed atomic.Bool
			openBrowser = func(string) error { installed.Store(true); return nil }
			refused := func(next http.HandlerFunc) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					if !installed.Load() {
						reply(tt.status, tt.body)(w, r)
						return
					}
					next(w, r)
				}
			}
			handlers := map[string]http.HandlerFunc{
				"GET /repos/acme/kubeaid-config/keys":  refused(reply(http.StatusOK, "[]")),
				"POST /repos/acme/kubeaid-config/keys": refused(reply(http.StatusCreated, `{"id":1}`)),
			}
			withInstallation(handlers, func() string {
				if installed.Load() {
					return `[{"full_name":"acme/kubeaid-config"}]`
				}
				return "[]"
			})
			fakeAPI(t, handlers)

			result, err := EnsureDeployKey(context.Background(), repoURL, "kubeaid-demo-argocd", "ssh-ed25519 AAAA1", true)
			require.NoError(t, err)
			assert.Equal(t, KeyAdded, result)
			assert.True(t, installed.Load(), "the install page was opened")
		})
	}
}

func TestAgentKeyThatCanPush(t *testing.T) {
	const (
		yubiKey   = "ssh-rsa AAAAyubi cardno:13_819_986"
		laptopKey = "ssh-ed25519 AAAAlaptop you@laptop"
	)
	tests := []struct {
		name        string
		accountKeys string
		repoKeys    string
		want        string
	}{
		{name: "on the account", accountKeys: `[{"id":1,"key":"ssh-rsa AAAAyubi"}]`, repoKeys: "[]", want: yubiKey},
		{name: "deploy key with write access", accountKeys: "[]", repoKeys: `[{"id":2,"key":"ssh-ed25519 AAAAlaptop","read_only":false}]`, want: laptopKey},
		{name: "read-only deploy key can't push", accountKeys: "[]", repoKeys: `[{"id":2,"key":"ssh-ed25519 AAAAlaptop","read_only":true}]`},
		{name: "on neither", accountKeys: `[{"id":1,"key":"ssh-ed25519 AAAAother"}]`, repoKeys: "[]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTestApp(t)
			fakeAPI(t, map[string]http.HandlerFunc{
				"GET /user":                           reply(http.StatusOK, `{"login":"shivam"}`),
				"GET /users/shivam/keys":              reply(http.StatusOK, tt.accountKeys),
				"GET /repos/acme/kubeaid-config/keys": reply(http.StatusOK, tt.repoKeys),
			})

			got, err := AgentKeyThatCanPush(context.Background(), repoURL, []string{yubiKey, laptopKey})
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// Every installation's repos, over every page.
func TestListAccess(t *testing.T) {
	useTestApp(t)
	var apiURL string
	fakeAPI(t, map[string]http.HandlerFunc{
		"GET /user": reply(http.StatusOK, `{"login":"shivam"}`),
		"GET /user/installations": reply(http.StatusOK, `{"installations":[
			{"id":11,"account":{"login":"shivam","type":"User"},"repository_selection":"selected"},
			{"id":22,"account":{"login":"Obmondo","type":"Organization"},"repository_selection":"all"}]}`),
		"GET /user/installations/11/repositories": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				reply(http.StatusOK, `{"repositories":[{"full_name":"shivam/kubeaid-config-e2e","ssh_url":"git@github.com:shivam/kubeaid-config-e2e.git","size":0}]}`)(w, r)
				return
			}
			w.Header().Set("Link", `<`+apiURL+`user/installations/11/repositories?page=2>; rel="next"`)
			reply(http.StatusOK, `{"repositories":[{"full_name":"shivam/dotfiles","ssh_url":"git@github.com:shivam/dotfiles.git","size":12,"pushed_at":"2026-12-01T10:00:00Z"}]}`)(w, r)
		},
		"GET /user/installations/22/repositories": reply(
			http.StatusOK,
			`{"repositories":[{"full_name":"Obmondo/kubeaid-config-enableit","ssh_url":"git@github.com:Obmondo/kubeaid-config-enableit.git","size":40}]}`,
		),
	})
	apiURL = apiBaseURL

	access, err := ListAccess(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "shivam", access.User)
	assert.Equal(t, []Account{
		{Login: "shivam", SettingsURL: webURL + "/settings/installations/11"},
		{Login: "Obmondo", AllRepos: true, SettingsURL: webURL + "/organizations/Obmondo/settings/installations/22"},
	}, access.Accounts)
	names := make([]string, 0, len(access.Repos))
	for _, repo := range access.Repos {
		names = append(names, repo.FullName)
	}
	assert.Equal(t, []string{"shivam/dotfiles", "shivam/kubeaid-config-e2e", "Obmondo/kubeaid-config-enableit"}, names)
	assert.True(t, access.Repos[1].Empty)
	assert.Equal(t, "git@github.com:shivam/kubeaid-config-e2e.git", access.Repos[1].SSHURL)
}

func TestNewRepoURL(t *testing.T) {
	assert.Equal(t, "https://github.com/new?name=kubeaid-config&owner=shivam&visibility=private", NewRepoURL("shivam", "kubeaid-config"))
}

func TestNotOnGitHub(t *testing.T) {
	_, err := OpenAndMergePR(context.Background(), "git@gitea.example.com:acme/kubeaid-config.git", "main", "branch", "title")
	assert.ErrorIs(t, err, ErrNotGitHub)
	assert.False(t, Enabled("git@gitea.example.com:acme/kubeaid-config.git"))
}

// A repo given to the app while another is taken away keeps the count the same, but is still new.
func TestWaitForNewRepoSeesASwap(t *testing.T) {
	useTestApp(t)
	var calls atomic.Int32
	fakeAPI(t, map[string]http.HandlerFunc{
		"GET /user":               reply(http.StatusOK, `{"login":"shivam"}`),
		"GET /user/installations": reply(http.StatusOK, `{"installations":[{"id":1,"account":{"login":"shivam","type":"User"}}]}`),
		"GET /user/installations/1/repositories": func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) < 3 {
				reply(http.StatusOK, `{"repositories":[{"full_name":"shivam/old"}]}`)(w, r)
				return
			}
			reply(http.StatusOK, `{"repositories":[{"full_name":"shivam/kubeaid-config"}]}`)(w, r)
		},
	})

	access, err := WaitForNewRepo(context.Background(), []Repo{{FullName: "shivam/old"}}, "box")
	require.NoError(t, err)
	require.Len(t, access.Repos, 1)
	assert.Equal(t, "shivam/kubeaid-config", access.Repos[0].FullName)
}

// A saved token GitHub refuses is dropped: clusteraid logs in again once and retries.
func TestCallLogsInAgainAfter401(t *testing.T) {
	useTestApp(t)
	current = &oauth2.Token{AccessToken: "revoked"}
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"fresh","token_type":"bearer"}`))
	}))
	defer tokenServer.Close()
	webURL = tokenServer.URL
	openBrowser = loginAs(t, "code")
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer api.Close()
	apiBaseURL = api.URL + "/"

	called := 0
	err := call(context.Background(), repoRef{"acme", "kubeaid-config"}, func(client *github.Client) error {
		called++
		_, _, err := client.Repositories.ListKeys(context.Background(), "acme", "kubeaid-config", nil)
		return err
	})
	require.NoError(t, err)
	assert.Equal(t, 2, called)
	assert.Equal(t, "fresh", current.AccessToken)
}

// loginAs stands in for the browser: it answers the login with code, the way GitHub redirects.
func loginAs(t *testing.T, code string) func(string) error {
	t.Helper()
	return func(authURL string) error {
		parsed, err := url.Parse(authURL)
		require.NoError(t, err)
		query := parsed.Query()
		target := query.Get("redirect_uri") + "?state=" + url.QueryEscape(query.Get("state"))
		if code != "" {
			target += "&code=" + code
		} else {
			target += "&error=access_denied&error_description=The+user+said+no"
		}
		go func() {
			if response, err := http.Get(target); err == nil {
				_ = response.Body.Close()
			}
		}()
		return nil
	}
}

// A login the user refuses fails once, and the run doesn't ask again.
func TestRefusedLoginAsksOnce(t *testing.T) {
	useTestApp(t)
	opened := 0
	refuse := loginAs(t, "")
	openBrowser = func(authURL string) error {
		opened++
		return refuse(authURL)
	}

	_, err := Token(context.Background())
	require.ErrorContains(t, err, "GitHub didn't log in clusteraid: access_denied The user said no")
	_, err = Token(context.Background())
	require.ErrorIs(t, err, ErrNoLogin)
	assert.Equal(t, 1, opened, "one login box per run")
}

// An open pull request for the branch, from an earlier run, is used instead of failing.
func TestOpenPRFindsTheOpenOne(t *testing.T) {
	useTestApp(t)
	fakeAPI(t, map[string]http.HandlerFunc{
		"POST /repos/acme/kubeaid-config/pulls": reply(http.StatusUnprocessableEntity,
			`{"message":"Validation Failed","errors":[{"message":"A pull request already exists for acme:enable-host-firewall-demo."}]}`),
		"GET /repos/acme/kubeaid-config/pulls": func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "acme:enable-host-firewall-demo", r.URL.Query().Get("head"))
			reply(http.StatusOK, `[{"number":3,"html_url":"https://github.com/acme/kubeaid-config/pull/3"}]`)(w, r)
		},
	})

	prURL, err := OpenPR(context.Background(), repoURL, "main", "enable-host-firewall-demo", "lockdown")
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/acme/kubeaid-config/pull/3", prURL)
}

// A token file left readable by others gets 0600 when it's written again.
func TestWriteTokenFixesTheMode(t *testing.T) {
	useTestApp(t)
	path, err := tokenFile()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte("{}"), 0o644)) //nolint:gosec // the test makes it readable on purpose.

	require.NoError(t, writeToken(&oauth2.Token{AccessToken: "t"}))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}
