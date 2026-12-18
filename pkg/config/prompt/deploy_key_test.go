// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

func TestCreateDeployKey(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "ssh", "kubeaid-demo-argocd")

	authorizedKey, err := createDeployKey(keyPath, "kubeaid-demo-argocd")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(authorizedKey, "ssh-ed25519 "))
	assert.True(t, strings.HasSuffix(authorizedKey, " kubeaid-demo-argocd"))

	// ArgoCD gets a key without a passphrase, readable by its owner only.
	require.NoError(t, validateDeployKeyPath(keyPath))
	info, err := os.Stat(keyPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	publicKey, err := os.ReadFile(keyPath + ".pub")
	require.NoError(t, err)
	assert.Equal(t, authorizedKey+"\n", string(publicKey))

	// A second run must not overwrite the key.
	privateKeyBefore, err := os.ReadFile(keyPath)
	require.NoError(t, err)
	assert.ErrorContains(t, validateNewKeyPath(keyPath), "already exists")
	_, err = createDeployKey(keyPath, "kubeaid-demo-argocd")
	require.Error(t, err)
	privateKeyAfter, err := os.ReadFile(keyPath)
	require.NoError(t, err)
	assert.Equal(t, privateKeyBefore, privateKeyAfter)
}

func TestFoundKey(t *testing.T) {
	newPath := filepath.Join(t.TempDir(), "kubeaid-demo-push")
	assert.Empty(t, foundKey(newPath, ""))

	_, err := createDeployKey(newPath, "kubeaid-demo-push")
	require.NoError(t, err)
	assert.Equal(t, newPath, foundKey(newPath, ""))

	// The config names its own key, so the earlier run's file isn't offered.
	assert.Empty(t, foundKey(newPath, "/keys/mine"))
}

func TestValidateNewDeployKeyPath(t *testing.T) {
	dir := t.TempDir()
	onlyPublicKey := filepath.Join(dir, "only-pub")
	require.NoError(t, os.WriteFile(onlyPublicKey+".pub", []byte("ssh-ed25519 AAAA\n"), 0o600))

	assert.NoError(t, validateNewKeyPath(filepath.Join(dir, "new")))
	assert.ErrorIs(t, validateNewKeyPath(" "), errRequired)
	assert.ErrorIs(t, validateNewKeyPath("git@github.com:you/kubeaid-config.git"), errRepoURLNotKeyPath)
	assert.ErrorContains(t, validateNewKeyPath(onlyPublicKey), "already exists")
}

func TestPassphraseMessagesNameTheWayOut(t *testing.T) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	encrypted, err := ssh.MarshalPrivateKeyWithPassphrase(privateKey, "", []byte("secret"))
	require.NoError(t, err)
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(encrypted), 0o600))

	assert.ErrorContains(t, validateDeployKeyPath(keyPath), "create a new key")
	assert.ErrorContains(t, validatePushKeyPath(keyPath), "ssh-add "+keyPath)
}

func TestValidateKubeaidConfigRepoURL(t *testing.T) {
	assert.NoError(t, validateKubeaidConfigRepoURL("git@github.com:you/kubeaid-config.git"))
	// On GitHub, the address copied from the browser works too.
	assert.NoError(t, validateKubeaidConfigRepoURL("https://github.com/you/kubeaid-config"))
	// A self-hosted server's SSH port can't be told from its web address.
	assert.Error(t, validateKubeaidConfigRepoURL("https://gitea.example.com/you/kubeaid-config.git"))
	assert.Error(t, validateKubeaidConfigRepoURL(""))
	assert.NoError(t, validateKubeaidConfigRepoURL("ssh://git@gitea.example.com:2223/org/kubeaid-config.git"))
}

func TestDeployKeySettingsURL(t *testing.T) {
	assert.Equal(t, "https://github.com/you/kubeaid-config/settings/keys/new",
		deployKeySettingsURL("git@github.com:you/kubeaid-config.git"))
	assert.Empty(t, deployKeySettingsURL("git@gitea.example.com:you/kubeaid-config.git"))
}

func TestSSHRepoURL(t *testing.T) {
	for _, browserURL := range []string{
		"https://github.com/you/kubeaid-config",
		"https://github.com/you/kubeaid-config.git",
		" https://github.com/you/kubeaid-config/tree/main ",
	} {
		assert.Equal(t, "git@github.com:you/kubeaid-config.git", sshRepoURL(browserURL), browserURL)
	}
	assert.Equal(t, "git@github.com:you/kubeaid-config.git", sshRepoURL("git@github.com:you/kubeaid-config.git"))
	// GitLab's subgroups don't fit owner/repo, and a self-hosted server's SSH port is unknown.
	assert.Equal(t, "https://gitlab.com/group/sub/repo", sshRepoURL("https://gitlab.com/group/sub/repo"))
	assert.Equal(t, "https://gitea.example.com/org/repo", sshRepoURL("https://gitea.example.com/org/repo"))
}

func TestNewRepoURL(t *testing.T) {
	assert.Equal(t, "https://github.com/new?name=kubeaid-config&owner=you&visibility=private",
		newRepoURL("git@github.com:you/kubeaid-config.git"))
	assert.Empty(t, newRepoURL("git@gitea.example.com:you/kubeaid-config.git"))
}

// renderKeysStep is the deploy keys step as the operator sees it, "" when there's none.
func renderKeysStep(repoURL string, keys []newDeployKey) string {
	step := deployKeysStep(repoURL, keys)
	if step == nil {
		return ""
	}
	return ui.RenderSteps([]ui.Step{*step})
}

func TestDeployKeysStep(t *testing.T) {
	keys := []newDeployKey{
		{name: "kubeaid-demo-argocd", authorizedKey: "ssh-ed25519 AAAA1 kubeaid-demo-argocd"},
		{name: "kubeaid-demo-push", authorizedKey: "ssh-ed25519 AAAA2 kubeaid-demo-push", write: true},
	}

	out := renderKeysStep("git@github.com:you/kubeaid-config.git", keys)
	assert.NotContains(t, out, "SSH agent")
	assert.NotContains(t, out, "gh ")
	lines := strings.Split(out, "\n")

	// Keys sit alone at column 0, so they copy whole.
	assert.Contains(t, lines, "ssh-ed25519 AAAA1 kubeaid-demo-argocd")
	assert.Contains(t, lines, "ssh-ed25519 AAAA2 kubeaid-demo-push")
	assert.Contains(t, out, "1. Add the deploy keys to you/kubeaid-config. Skip any you've already added.")
	assert.Contains(t, out, "https://github.com/you/kubeaid-config/settings/keys/new")
	// How to add them, in GitHub's own words.
	assert.Contains(t, out, "paste its title and key, tick Allow write access only where it says yes,")
	assert.Contains(t, out, "Title: kubeaid-demo-argocd   Allow write access: no")
	assert.Contains(t, out, "Title: kubeaid-demo-push     Allow write access: yes")

	gitLab := renderKeysStep("git@gitlab.com:acme/kubeaid-config.git", keys)
	assert.Contains(t, gitLab, "Settings → Repository → Deploy keys → Add new key")
	assert.Contains(t, gitLab, "Grant write permissions: yes")
	// The settings page is a 404 until the repo exists.
	assert.Contains(t, out, "No repo yet? Create it first, empty and private:")
	assert.Contains(t, out, "https://github.com/new?name=kubeaid-config&owner=you&visibility=private")

	out = renderKeysStep("ssh://git@gitea.example.com:2223/org/kubeaid-config.git", keys)
	assert.Contains(t, out, "Gitea, Forgejo:  Settings → Deploy Keys → Add Deploy Key")
	assert.Contains(t, out, "Create the repo first if it doesn't exist.")
	assert.Contains(t, out, "Title: kubeaid-demo-push     Write access: yes")
	assert.Contains(t, out, "\nssh-ed25519 AAAA2 kubeaid-demo-push\n")

	agentKey := newDeployKey{name: "kubeaid-demo-push", authorizedKey: "sk-ssh-ed25519@openssh.com AAAA3 yubikey", write: true, agent: true}
	out = renderKeysStep("git@github.com:you/kubeaid-config.git", []newDeployKey{keys[0], agentKey})
	assert.Contains(t, strings.Split(out, "\n"), "sk-ssh-ed25519@openssh.com AAAA3 yubikey")
	assert.Contains(t, out, "The push key is in your SSH agent")
	assert.NotContains(t, out, "add only the one you push with")

	// An agent with more keys: all are listed, and only one is to be added.
	otherAgentKey := newDeployKey{name: "kubeaid-demo-push", authorizedKey: "ssh-ed25519 AAAA4 laptop", write: true, agent: true}
	out = renderKeysStep("git@github.com:you/kubeaid-config.git", []newDeployKey{keys[0], agentKey, otherAgentKey})
	assert.Contains(t, strings.Split(out, "\n"), "ssh-ed25519 AAAA4 laptop")
	assert.Contains(t, out, "add only the one you push with")

	out = renderKeysStep("git@github.com:you/kubeaid-config.git", keys[:1])
	assert.Contains(t, out, "Add the deploy key to you/kubeaid-config, unless you've already added it.")

	assert.Nil(t, deployKeysStep("git@github.com:you/kubeaid-config.git", nil))
}

// The list comes from the config, so a resumed prompt that asks no key questions still shows the keys.
func TestKeysToAdd(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	require.NoError(t, createClusterKey("~/.ssh/kubeaid-demo-argocd", "kubeaid-demo-argocd"))
	require.NoError(t, createClusterKey("~/.ssh/kubeaid-demo-push", "kubeaid-demo-push"))
	pubKey, err := os.ReadFile(expandTilde("~/.ssh/kubeaid-demo-push.pub"))
	require.NoError(t, err)

	cfg := &PromptedConfig{
		ClusterName:                "demo",
		KubeaidConfigDeployKeyPath: "~/.ssh/kubeaid-demo-argocd",
		SSHKeyPath:                 "~/.ssh/kubeaid-demo-push",
	}
	keys := keysToAdd(cfg)
	require.Len(t, keys, 2)
	assert.False(t, keys[0].write)
	assert.True(t, keys[1].write)
	assert.Equal(t, strings.TrimSpace(string(pubKey)), keys[1].authorizedKey)

	// Without a .pub file the key is still listed, from the private key.
	require.NoError(t, os.Remove(expandTilde("~/.ssh/kubeaid-demo-push.pub")))
	keys = keysToAdd(cfg)
	assert.Equal(t, strings.TrimSpace(string(pubKey)), keys[1].authorizedKey)

	// A second key made for the same cluster keeps its file's name, so the repo can tell the two apart.
	require.NoError(t, createClusterKey("~/.ssh/kubeaid-demo-argocd-2", "kubeaid-demo-argocd-2"))
	cfg.KubeaidConfigDeployKeyPath = "~/.ssh/kubeaid-demo-argocd-2"
	keys = keysToAdd(cfg)
	assert.Equal(t, "kubeaid-demo-argocd-2", keys[0].name)
	// The title is also the key's comment, the last field of its line.
	fields := strings.Fields(keys[0].authorizedKey)
	assert.Equal(t, keys[0].name, fields[len(fields)-1])

	// Pushing with the agent, the push keys come from the agent: none when it isn't running.
	cfg.UseSSHAgent, cfg.SSHKeyPath = true, ""
	keys = keysToAdd(cfg)
	require.Len(t, keys, 1)
	assert.False(t, keys[0].write)
}
