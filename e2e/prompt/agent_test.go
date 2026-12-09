// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// startSSHAgent serves an agent that holds the keys, or one new key when none are given.
func startSSHAgent(t *testing.T, keys ...agent.AddedKey) string {
	t.Helper()

	if len(keys) == 0 {
		keys = append(keys, newAgentKey(t, ""))
	}
	keyring := agent.NewKeyring()
	for _, key := range keys {
		require.NoError(t, keyring.Add(key))
	}

	// Short: t.TempDir() on macOS can pass the 104-byte limit on unix socket paths.
	socketDir, err := os.MkdirTemp("", "a")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	socketPath := filepath.Join(socketDir, "agent.sock")
	listener, err := net.Listen("unix", socketPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				_ = agent.ServeAgent(keyring, conn)
				_ = conn.Close()
			}()
		}
	}()
	return socketPath
}

func newAgentKey(t *testing.T, comment string) agent.AddedKey {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return agent.AddedKey{PrivateKey: privateKey, Comment: comment}
}

// authorizedKeyOf is the key's authorized_keys text, without the comment.
func authorizedKeyOf(t *testing.T, key agent.AddedKey) string {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(key.PrivateKey)
	require.NoError(t, err)
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
}

// With an agent, Hetzner's servers take the agent's key while kubeaid-cli pushes with a new deploy key.
func TestHetznerHCloud_PromptFlow_AgentAndPushKey(t *testing.T) {
	binary := buildTestBinary(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir, "SSH_AUTH_SOCK="+startSSHAgent(t))

	c.expectString("K8s version profile:")
	c.acceptDefault()
	c.expectString("Cloud provider:")
	c.selectOption(2)
	c.expectString("Cluster name:")
	c.sendLine("e2e-hetzner")
	c.expectString("What are you setting up?")
	c.acceptDefault()

	c.expectString("joining a NetBird mesh")
	c.send("n\r")

	// No SSH key question: the agent's key goes to the servers.
	c.expectString("Mode:")
	c.acceptDefault()
	c.expectString("Cloud API token:")
	c.sendLine("hetzner-token-abc")
	c.expectString("Enable high availability")
	c.acceptDefault()

	c.expectString("Enable risk exposure monitoring?")
	c.acceptDefault()
	c.expectString("Enable runtime detection?")
	c.acceptDefault()

	c.expectString("Your kubeaid-config repo")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")
	c.expectString("ArgoCD deploy key:")
	c.acceptDefault()
	c.expectString("Use my SSH agent")
	c.acceptDefault()
	c.expectString("Save the new ArgoCD deploy key as:")
	c.acceptDefault()
	c.expectString("Save the new push key as:")
	c.acceptDefault()
	c.expectString("Looks good?")
	c.acceptDefault()
	c.expectString("Do you want Obmondo support?")
	c.acceptDefault()
	c.expectString("-t kubeaid-e2e-hetzner-push --allow-write")

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	general := readGeneratedFile(t, outputDir, "general.yaml")
	assert.Regexp(t, `(?m)^  useSSHAgent: false\n  privateKeyFilePath: .*/\.ssh/kubeaid-e2e-hetzner-push$`, general)
	assert.Regexp(t, `(?m)^      name: e2e-hetzner\n      useSSHAgent: true$`, general)
}

// Picking the agent for pushing writes git.useSSHAgent: true and no key file.
func TestLocal_PromptFlow_PushWithAgent(t *testing.T) {
	binary := buildTestBinary(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir, "SSH_AUTH_SOCK="+startSSHAgent(t))

	c.expectString("K8s version profile:")
	c.acceptDefault()
	c.expectString("Cloud provider:")
	c.selectOption(4)
	c.expectString("Cluster name:")
	c.sendLine("e2e-local")

	c.expectString("joining a NetBird mesh")
	c.send("n\r")

	c.expectString("Who should reach the cluster's API?")
	c.acceptDefault()

	c.expectString("Enable risk exposure monitoring?")
	c.acceptDefault()
	c.expectString("Enable runtime detection?")
	c.acceptDefault()

	c.expectString("Your kubeaid-config repo")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")
	c.expectString("ArgoCD deploy key:")
	c.acceptDefault()
	c.expectString("Use my SSH agent")
	c.selectOption(2)
	c.expectString("Save the new ArgoCD deploy key as:")
	c.acceptDefault()
	c.expectString("Push key:      SSH agent")

	c.expectString("Looks good?")
	c.acceptDefault()
	c.expectString("Do you want Obmondo support?")
	c.acceptDefault()
	c.expectString("-t kubeaid-e2e-local-argocd\r")

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	general := readGeneratedFile(t, outputDir, "general.yaml")
	assert.Regexp(t, `(?m)^  useSSHAgent: true$`, general)
	assert.NotRegexp(t, `(?m)^  privateKeyFilePath:`, general)
	assert.Contains(t, general, "/.ssh/kubeaid-e2e-local-argocd\n")
}

// With two keys in the agent, both are listed, and only one is to be added.
func TestLocal_PromptFlow_PushWithTwoAgentKeys(t *testing.T) {
	first, second := newAgentKey(t, "e2e-first"), newAgentKey(t, "e2e-second")
	binary := buildTestBinary(t)
	outputDir := t.TempDir()
	c, cmd := newConsole(t, binary, outputDir, "SSH_AUTH_SOCK="+startSSHAgent(t, first, second))

	c.expectString("K8s version profile:")
	c.acceptDefault()
	c.expectString("Cloud provider:")
	c.selectOption(4)
	c.expectString("Cluster name:")
	c.sendLine("e2e-local")

	c.expectString("joining a NetBird mesh")
	c.send("n\r")

	c.expectString("Who should reach the cluster's API?")
	c.acceptDefault()

	c.expectString("Enable risk exposure monitoring?")
	c.acceptDefault()
	c.expectString("Enable runtime detection?")
	c.acceptDefault()

	c.expectString("Your kubeaid-config repo")
	c.sendLine("git@github.com:e2e/kubeaid-config.git")
	c.expectString("ArgoCD deploy key:")
	c.acceptDefault()
	c.expectString("Use my SSH agent")
	c.selectOption(2)
	c.expectString("Save the new ArgoCD deploy key as:")
	c.acceptDefault()
	c.expectString("Push key:      SSH agent")

	c.expectString("Looks good?")
	c.acceptDefault()
	c.expectString("Do you want Obmondo support?")
	c.acceptDefault()
	c.expectString("-t kubeaid-e2e-local-argocd\r")

	require.NoError(t, cmd.Wait(), "binary must exit cleanly")

	output := c.output()
	keyScreen := output[strings.LastIndex(output, "Do you want Obmondo support?"):]
	assert.Contains(t, keyScreen, authorizedKeyOf(t, first))
	assert.Contains(t, keyScreen, authorizedKeyOf(t, second))
	assert.Contains(t, keyScreen, "add only the one you push with")
}
