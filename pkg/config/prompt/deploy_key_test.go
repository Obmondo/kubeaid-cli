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

	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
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

func TestClusterKeyName(t *testing.T) {
	assert.Equal(t, "kubeaid-demo-argocd", clusterKeyName("demo", "argocd"))
	assert.Equal(t, "kubeaid-demo-push", clusterKeyName("kubeaid-demo", "push"))
}

func TestKeyChoice(t *testing.T) {
	dir := t.TempDir()
	newPath := filepath.Join(dir, "kubeaid-demo-push")

	choice, existing := keyChoice(newPath, "")
	assert.Equal(t, keyCreate, choice)
	assert.Empty(t, existing)

	_, err := createDeployKey(newPath, "kubeaid-demo-push")
	require.NoError(t, err)
	choice, existing = keyChoice(newPath, "")
	assert.Equal(t, keyExisting, choice)
	assert.Equal(t, newPath, existing)

	choice, existing = keyChoice(newPath, "/keys/mine")
	assert.Equal(t, keyCreate, choice)
	assert.Equal(t, "/keys/mine", existing)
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
	assert.Error(t, validateKubeaidConfigRepoURL("https://github.com/you/kubeaid-config.git"))
	assert.Error(t, validateKubeaidConfigRepoURL(""))
	assert.NoError(t, validateKubeaidConfigRepoURL("ssh://git@gitea.example.com:2223/org/kubeaid-config.git"))
}

func TestDeployKeySettingsURL(t *testing.T) {
	assert.Equal(t, "https://github.com/you/kubeaid-config/settings/keys/new",
		deployKeySettingsURL("git@github.com:you/kubeaid-config.git"))
	assert.Empty(t, deployKeySettingsURL("git@gitea.example.com:you/kubeaid-config.git"))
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
		{pubFile: "~/.ssh/kubeaid-demo-argocd.pub", name: "kubeaid-demo-argocd", authorizedKey: "ssh-ed25519 AAAA1 kubeaid-demo-argocd"},
		{pubFile: "~/.ssh/kubeaid-demo-push.pub", name: "kubeaid-demo-push", authorizedKey: "ssh-ed25519 AAAA2 kubeaid-demo-push", write: true},
	}

	out := renderKeysStep("git@github.com:you/kubeaid-config.git", keys)
	assert.NotContains(t, out, "SSH agent")
	lines := strings.Split(out, "\n")

	// Keys sit alone at column 0 and commands alone on their lines, so they copy whole.
	assert.Contains(t, lines, "ssh-ed25519 AAAA1 kubeaid-demo-argocd")
	assert.Contains(t, lines, "ssh-ed25519 AAAA2 kubeaid-demo-push")
	assert.Contains(t, lines, "       gh repo deploy-key add ~/.ssh/kubeaid-demo-argocd.pub -R you/kubeaid-config -t kubeaid-demo-argocd")
	assert.Contains(t, lines,
		"       gh repo deploy-key add ~/.ssh/kubeaid-demo-push.pub -R you/kubeaid-config -t kubeaid-demo-push --allow-write")
	assert.Contains(t, out, "1. Add the deploy keys to you/kubeaid-config. Skip any you've already added.")
	assert.Contains(t, out, "https://github.com/you/kubeaid-config/settings/keys/new")
	assert.Contains(t, out, "Or add them with the GitHub CLI:")

	out = renderKeysStep("ssh://git@gitea.example.com:2223/org/kubeaid-config.git", keys)
	assert.NotContains(t, out, "gh repo deploy-key")
	assert.Contains(t, out, "\nssh-ed25519 AAAA2 kubeaid-demo-push\n")

	// Pushing with the agent: its key has no file, so no gh command.
	agentKey := newDeployKey{name: "kubeaid-demo-push", authorizedKey: "sk-ssh-ed25519@openssh.com AAAA3 yubikey", write: true, agent: true}
	out = renderKeysStep("git@github.com:you/kubeaid-config.git", []newDeployKey{keys[0], agentKey})
	assert.Contains(t, strings.Split(out, "\n"), "sk-ssh-ed25519@openssh.com AAAA3 yubikey")
	assert.NotContains(t, out, "kubeaid-demo-push --allow-write")
	assert.Contains(t, out, "Or add it with the GitHub CLI:")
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
	assert.Equal(t, "~/.ssh/kubeaid-demo-argocd.pub", keys[0].pubFile)
	assert.True(t, keys[1].write)
	assert.Equal(t, strings.TrimSpace(string(pubKey)), keys[1].authorizedKey)

	// Without a .pub file the key is still listed, from the private key, but gh has nothing to read.
	require.NoError(t, os.Remove(expandTilde("~/.ssh/kubeaid-demo-push.pub")))
	keys = keysToAdd(cfg)
	assert.Empty(t, keys[1].pubFile)
	assert.Equal(t, strings.TrimSpace(string(pubKey)), keys[1].authorizedKey)

	// Pushing with the agent, the push keys come from the agent: none when it isn't running.
	cfg.UseSSHAgent, cfg.SSHKeyPath = true, ""
	keys = keysToAdd(cfg)
	require.Len(t, keys, 1)
	assert.False(t, keys[0].write)
}

func TestShellPath(t *testing.T) {
	assert.Equal(t, "~/.ssh/kubeaid-demo-push.pub", shellPath("~/.ssh/kubeaid-demo-push.pub"))
	assert.Equal(t, "~/'my keys/kubeaid-demo-push.pub'", shellPath("~/my keys/kubeaid-demo-push.pub"))
	assert.Equal(t, `'/tmp/it'\''s.pub'`, shellPath("/tmp/it's.pub"))
}
