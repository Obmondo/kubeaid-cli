// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt_test

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeGitHub answers the login and API calls the prompt's GitHub path makes, and records the deploy
// keys it adds.
type fakeGitHub struct {
	t         *testing.T
	mu        sync.Mutex
	addedKeys []map[string]any
	// accountKeys is the JSON list of keys on the user's GitHub account.
	accountKeys string
	// newUser has the app installed nowhere at first, so it sees no repo. The next listing finds the
	// repo the user made and installed the app on.
	newUser bool
	// manyRepos adds repos, so the list shows only the likeliest and a search.
	manyRepos int
}

func startFakeGitHub(t *testing.T) (*fakeGitHub, *httptest.Server) {
	t.Helper()
	fake := &fakeGitHub{t: t}
	var server *httptest.Server
	reply := func(w http.ResponseWriter, status int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Every repo of e2e answers the same, whichever the test picks.
		route := r.Method + " " + r.URL.Path
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/repos/e2e/"); ok {
			_, keys, _ := strings.Cut(rest, "/")
			route = r.Method + " /api/repos/e2e/REPO"
			if keys != "" {
				route += "/" + keys
			}
		}
		switch route {
		case "POST /login/device/code":
			reply(w, http.StatusOK, `{"device_code":"e2e-device","user_code":"WDJB-MJHT","verification_uri":"`+
				server.URL+`/login/device","expires_in":900,"interval":1}`)
		case "POST /login/oauth/access_token":
			reply(w, http.StatusOK, `{"access_token":"e2e-token","token_type":"bearer"}`)
		case "GET /api/user":
			reply(w, http.StatusOK, `{"login":"e2e"}`)
		case "GET /api/users/e2e/keys":
			fake.mu.Lock()
			accountKeys := cmp.Or(fake.accountKeys, "[]")
			fake.mu.Unlock()
			reply(w, http.StatusOK, accountKeys)
		case "GET /api/user/installations":
			fake.mu.Lock()
			newUser := fake.newUser
			fake.newUser = false
			fake.mu.Unlock()
			if newUser {
				reply(w, http.StatusOK, `{"total_count":0,"installations":[]}`)
				return
			}
			reply(w, http.StatusOK, `{"total_count":1,"installations":[
				{"id":1,"account":{"login":"e2e","type":"User"},"repository_selection":"selected"}]}`)
		case "GET /api/user/installations/1/repositories":
			repos := `{"full_name":"e2e/dotfiles","ssh_url":"git@github.com:e2e/dotfiles.git","size":10,"pushed_at":"2026-12-14T10:00:00Z"},
				{"full_name":"e2e/infra","ssh_url":"git@github.com:e2e/infra.git","size":10,"pushed_at":"2026-12-10T10:00:00Z"},
				{"full_name":"e2e/kubeaid-config","ssh_url":"git@github.com:e2e/kubeaid-config.git","size":0}`
			for i := range fake.manyRepos {
				repos += fmt.Sprintf(`,{"full_name":"e2e/kubeaid-old-%02d","ssh_url":"git@github.com:e2e/kubeaid-old-%02d.git","size":10}`, i, i)
			}
			reply(w, http.StatusOK, `{"repositories":[`+repos+`]}`)
		case "GET /api/repos/e2e/REPO":
			// A private repo the app's token can see is one the app is installed on.
			reply(w, http.StatusOK, `{"name":"kubeaid-config","private":true}`)
		case "GET /api/repos/e2e/REPO/keys":
			reply(w, http.StatusOK, `[]`)
		case "POST /api/repos/e2e/REPO/keys":
			var key map[string]any
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&key))
			fake.mu.Lock()
			fake.addedKeys = append(fake.addedKeys, key)
			fake.mu.Unlock()
			reply(w, http.StatusCreated, `{"id":1}`)
		default:
			t.Errorf("fake GitHub got an unexpected %s %s", r.Method, r.URL.Path)
			reply(w, http.StatusNotFound, `{"message":"Not Found"}`)
		}
	}))
	t.Cleanup(server.Close)
	return fake, server
}

func (f *fakeGitHub) keys() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.addedKeys...)
}

// buildGitHubTestBinary is the prompt runner with the GitHub App in it, pointed at the fake GitHub.
func buildGitHubTestBinary(t *testing.T, gitHubURL string) string {
	t.Helper()
	const pkg = "github.com/Obmondo/clusteraid/pkg/utils/githubapp"
	binary := filepath.Join(t.TempDir(), "clusteraid-github-testcmd")
	ldflags := fmt.Sprintf("-X %s.ClientID=e2e-client -X %s.webURL=%s -X %s.apiBaseURL=%s/api/",
		pkg, pkg, gitHubURL, pkg, gitHubURL)
	//nolint:gosec // test-only build into t.TempDir().
	cmd := exec.Command("go", "build", "-ldflags", ldflags, "-o", binary, "./e2e/prompt/promptrunner")
	cmd.Dir = repoRoot(t)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "build failed:\n%s", out)
	return binary
}

// On GitHub, the operator logs in, picks the repo from a list, and lets clusteraid make the keys. They
// go on the repo after the review, so the closing screen has no key step.
func TestLocal_PromptFlow_GitHub(t *testing.T) {
	fake, server := startFakeGitHub(t)
	binary := buildGitHubTestBinary(t, server.URL)
	outputDir := t.TempDir()
	// Over SSH, the login is a device code and no browser opens: right for a test.
	c, cmd := newConsole(t, binary, outputDir, "SSH_CONNECTION=e2e")

	c.expectString("K8s version profile:")
	c.acceptDefault()
	c.expectString("Cloud provider:")
	c.selectOption(4)
	c.expectString("Cluster name:")
	c.sendLine("e2e-gh")
	c.expectString("Who should reach the cluster's API?")
	c.acceptDefault()

	c.expectString("Git host for kubeaid-config:")
	c.expectString("GitHub, an existing repo or a new one (recommended)")
	c.acceptDefault()

	// The device code shows, then the fake GitHub answers at once.
	c.expectString("WDJB-MJHT")
	c.expectString("kubeaid-config repo:")
	// The likely repo comes first, and / searches the list: from e2e/infra, the search for kubeaid
	// leaves only e2e/kubeaid-config to pick.
	c.expectString("e2e/kubeaid-config   empty")
	// One key at a time, as a person types: a / right behind arrow keys gets lost in the terminal.
	for _, key := range []string{"\x1b[B", "\x1b[B", "/", "kubeaid"} {
		time.Sleep(300 * time.Millisecond)
		c.send(key)
	}
	c.expectString("┃ /kubeaid")
	c.acceptDefault()

	c.expectString("Deploy keys:")
	c.expectString("Create new keys and add them for me (recommended)")
	c.acceptDefault()

	c.expectString("Looks good?")
	c.acceptDefault()
	c.expectString("Deploy keys on e2e/kubeaid-config:")

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	output := c.output()
	assert.NotContains(t, output, "Your kubeaid-config repo:", "no SSH URL to type")
	assert.NotContains(t, output, "Add the deploy keys", "nothing to add by hand")
	assert.Contains(t, output, "It opens and merges its own pull request on GitHub.")

	general := readGeneratedFile(t, outputDir, "general.yaml")
	assert.Contains(t, general, "url: git@github.com:e2e/kubeaid-config.git")
	assert.Contains(t, general, "/.ssh/kubeaid-e2e-gh-argocd\n")
	assert.Contains(t, general, "/.ssh/kubeaid-e2e-gh-push\n")
	assert.Contains(t, general, "useSSHAgent: false")

	keys := fake.keys()
	require.Len(t, keys, 2)
	assert.Equal(t, "kubeaid-e2e-gh-argocd", keys[0]["title"])
	assert.Equal(t, true, keys[0]["read_only"], "ArgoCD's key is read-only")
	assert.Equal(t, "kubeaid-e2e-gh-push", keys[1]["title"])
	assert.Equal(t, false, keys[1]["read_only"], "the push key can write")
}

// "GitLab, Gitea or another server" is today's flow: the SSH URL, and keys added by hand.
func TestLocal_PromptFlow_GitHubAppOtherServer(t *testing.T) {
	_, server := startFakeGitHub(t)
	binary := buildGitHubTestBinary(t, server.URL)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir, "SSH_CONNECTION=e2e")

	c.expectString("K8s version profile:")
	c.acceptDefault()
	c.expectString("Cloud provider:")
	c.selectOption(4)
	c.expectString("Cluster name:")
	c.sendLine("e2e-gitea")
	c.expectString("Who should reach the cluster's API?")
	c.acceptDefault()

	c.expectString("Git host for kubeaid-config:")
	c.selectOption(1)
	c.expectString("Your kubeaid-config repo:")
	c.expectString("Create an empty, private repo there first, then paste its SSH URL.")
	c.sendLine("ssh://git@gitea.example.com:2222/e2e/kubeaid-config.git")
	c.expectString("ArgoCD deploy key:")
	c.acceptDefault()
	c.expectString("Push key:")
	c.acceptDefault()
	c.expectString("Save the new ArgoCD deploy key as:")
	c.acceptDefault()
	c.expectString("Save the new push key as:")
	c.acceptDefault()
	c.expectString("Looks good?")
	c.acceptDefault()
	c.expectString("Add the deploy keys to e2e/kubeaid-config")

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")
	assert.NotContains(t, c.output(), "WDJB-MJHT", "no GitHub login for another server")
}

// Pushing with the SSH agent: a key on the GitHub account can push already, so only ArgoCD's key goes
// on the repo. A key on neither is added to the repo with write access.
func TestLocal_PromptFlow_GitHubAgent(t *testing.T) {
	for _, onAccount := range []bool{true, false} {
		t.Run(fmt.Sprintf("on account %v", onAccount), func(t *testing.T) {
			fake, server := startFakeGitHub(t)
			binary := buildGitHubTestBinary(t, server.URL)
			yubiKey := newAgentKey(t, "cardno:e2e")
			agentKey := authorizedKeyOf(t, yubiKey)
			if onAccount {
				fake.accountKeys = `[{"id":1,"key":"` + agentKey + `"}]`
			}
			outputDir := t.TempDir()
			c, cmd := newConsole(t, binary, outputDir, "SSH_CONNECTION=e2e", "SSH_AUTH_SOCK="+startSSHAgent(t, yubiKey))

			c.expectString("K8s version profile:")
			c.acceptDefault()
			c.expectString("Cloud provider:")
			c.selectOption(4)
			c.expectString("Cluster name:")
			c.sendLine("e2e-gh")
			c.expectString("Who should reach the cluster's API?")
			c.acceptDefault()
			c.expectString("Git host for kubeaid-config:")
			c.acceptDefault()
			c.expectString("kubeaid-config repo:")
			c.expectString("e2e/kubeaid-config   empty")
			c.acceptDefault()

			c.expectString("Push with my SSH agent (YubiKey), and add the rest for me")
			c.selectOption(1)
			if onAccount {
				c.expectString("Your SSH agent's key cardno:e2e can push to e2e/kubeaid-config already.")
			}
			c.expectString("Looks good?")
			c.expectString("Push key:      SSH agent: cardno:e2e")
			c.acceptDefault()
			c.expectString("Deploy keys on e2e/kubeaid-config:")

			require.NoError(t, cmd.Wait(), "binary must exit cleanly")

			general := readGeneratedFile(t, outputDir, "general.yaml")
			assert.Contains(t, general, "useSSHAgent: true")
			assert.Contains(t, general, "/.ssh/kubeaid-e2e-gh-argocd\n")

			keys := fake.keys()
			if onAccount {
				require.Len(t, keys, 1, "only ArgoCD's key")
				assert.Equal(t, "kubeaid-e2e-gh-argocd", keys[0]["title"])
				// The agent's key isn't a deploy key, so it isn't listed as one.
				closing := c.output()[strings.LastIndex(c.output(), "Config written"):]
				assert.Contains(t, closing, "Pushes with your SSH agent's key cardno:e2e, which can push already.")
				assert.NotContains(t, closing, "    your SSH agent's key")
				return
			}
			require.Len(t, keys, 2)
			assert.Equal(t, "kubeaid-e2e-gh-push", keys[1]["title"])
			assert.Equal(t, agentKey+" cardno:e2e", keys[1]["key"])
			assert.Equal(t, false, keys[1]["read_only"])
		})
	}
}

// A new user has no repo, and the app isn't installed anywhere. The list offers to create the repo
// first, then says to install the app on it, and goes on once the app can see it.
func TestLocal_PromptFlow_GitHubNewUser(t *testing.T) {
	fake, server := startFakeGitHub(t)
	fake.newUser = true
	binary := buildGitHubTestBinary(t, server.URL)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir, "SSH_CONNECTION=e2e")

	c.expectString("K8s version profile:")
	c.acceptDefault()
	c.expectString("Cloud provider:")
	c.selectOption(4)
	c.expectString("Cluster name:")
	c.sendLine("e2e-new")
	c.expectString("Who should reach the cluster's API?")
	c.acceptDefault()
	c.expectString("Git host for kubeaid-config:")
	c.acceptDefault()

	c.expectString("kubeaid-config repo:")
	c.expectString("The clusteraid app can't see any of your repos yet.")
	c.expectString("> Create a new private repo…")
	c.acceptDefault()
	c.expectString("Name of the new repo:")
	c.acceptDefault()

	// The fake has the repo at once, so the box shows and goes.
	c.expectString("1. Create e2e/kubeaid-config at the first link below. Keep it private and empty.")
	c.expectString("2. Then install the clusteraid app on it, with only this repo, at the second.")
	c.expectString("Deploy keys:")
	c.acceptDefault()
	c.expectString("Looks good?")
	c.acceptDefault()
	c.expectString("Deploy keys on e2e/kubeaid-config:")

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")
	general := readGeneratedFile(t, outputDir, "general.yaml")
	assert.Contains(t, general, "url: git@github.com:e2e/kubeaid-config.git")
	assert.Len(t, fake.keys(), 2)
}

// With many repos, the list shows the likeliest and a search, which completes names with Tab.
func TestLocal_PromptFlow_GitHubManyRepos(t *testing.T) {
	fake, server := startFakeGitHub(t)
	fake.manyRepos = 12
	binary := buildGitHubTestBinary(t, server.URL)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir, "SSH_CONNECTION=e2e")

	c.expectString("K8s version profile:")
	c.acceptDefault()
	c.expectString("Cloud provider:")
	c.selectOption(4)
	c.expectString("Cluster name:")
	c.sendLine("e2e-many")
	c.expectString("Who should reach the cluster's API?")
	c.acceptDefault()
	c.expectString("Git host for kubeaid-config:")
	c.acceptDefault()

	c.expectString("The 8 likeliest of your 15 repos, or create a new one.")
	c.expectString("Search all 15 repos…")
	c.selectOption(8)
	c.expectString("Repo name:")
	// Part of the name is enough when only one repo has it.
	time.Sleep(300 * time.Millisecond)
	c.send("infr")
	c.acceptDefault()

	c.expectString("Deploy keys:")
	c.acceptDefault()
	c.expectString("Looks good?")
	c.acceptDefault()
	c.expectString("Deploy keys on e2e/infra:")
	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	general := readGeneratedFile(t, outputDir, "general.yaml")
	assert.Contains(t, general, "url: git@github.com:e2e/infra.git")
}

// Choosing another server, then typing a github.com URL, keeps to the manual steps: no login, and the
// keys are listed to add by hand.
func TestLocal_PromptFlow_GitHubAppOtherServerWithGitHubURL(t *testing.T) {
	fake, server := startFakeGitHub(t)
	binary := buildGitHubTestBinary(t, server.URL)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir, "SSH_CONNECTION=e2e")

	c.expectString("K8s version profile:")
	c.acceptDefault()
	c.expectString("Cloud provider:")
	c.selectOption(4)
	c.expectString("Cluster name:")
	c.sendLine("e2e-by-hand")
	c.expectString("Who should reach the cluster's API?")
	c.acceptDefault()
	c.expectString("Git host for kubeaid-config:")
	c.selectOption(1)
	c.expectString("Your kubeaid-config repo:")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")
	c.expectString("ArgoCD deploy key:")
	c.acceptDefault()
	c.expectString("Push key:")
	c.acceptDefault()
	c.expectString("Save the new ArgoCD deploy key as:")
	c.acceptDefault()
	c.expectString("Save the new push key as:")
	c.acceptDefault()
	c.expectString("Looks good?")
	c.acceptDefault()
	c.expectString("Add the deploy keys to e2e/kubeaid-config")

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")
	output := c.output()
	assert.NotContains(t, output, "WDJB-MJHT", "no GitHub login")
	assert.Contains(t, output, "Title: kubeaid-e2e-by-hand-push")
	assert.Empty(t, fake.keys(), "nothing added through the app")
}
