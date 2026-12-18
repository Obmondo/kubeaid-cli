// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/file"
	gossh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/Obmondo/clusteraid/pkg/config"
)

func TestExplainAccessError(t *testing.T) {
	const keyAdvice = "Add its public key"

	assert.Equal(t, keyAdvice, explainAccessError(
		errors.New("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey]"), keyAdvice))
	assert.Equal(t, keyAdvice, explainAccessError(
		errors.New("unknown error: ERROR: The key you are authenticating with has been marked as read only."), keyAdvice))
	assert.Contains(t, explainAccessError(fmt.Errorf("listing: %w", transport.ErrRepositoryNotFound), keyAdvice),
		"Check forkURLs.kubeaidConfig.url")
	assert.Contains(t, explainAccessError(errors.New("ssh: handshake failed: knownhosts: key mismatch"), keyAdvice),
		"git.knownHosts")
	dnsFailure := &net.OpError{
		Op: "dial", Net: "tcp",
		Err: &net.DNSError{Err: "no such host", Name: "acme.com", IsNotFound: true},
	}
	assert.Contains(t, explainAccessError(dnsFailure, keyAdvice), "couldn't reach")
	assert.Contains(t, explainAccessError(errors.New("ssh: handshake failed: EOF"), keyAdvice), "couldn't reach")
	assert.Empty(t, explainAccessError(nil, keyAdvice))
}

// Only a refused key gets a new deploy key on GitHub. A host key or network problem doesn't.
func TestKeyRefused(t *testing.T) {
	dnsFailure := &net.OpError{
		Op: "dial", Net: "tcp",
		Err: &net.DNSError{Err: "no such host", Name: "acme.com", IsNotFound: true},
	}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "no error", err: nil, want: false},
		{name: "unknown host key", err: errors.New("ssh: handshake failed: knownhosts: key is unknown"), want: false},
		{name: "host key mismatch", err: errors.New("ssh: handshake failed: host key mismatch"), want: false},
		{name: "key refused", err: errors.New("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey]"), want: true},
		{name: "no network", err: dnsFailure, want: false},
		{name: "connection dropped", err: errors.New("ssh: handshake failed: EOF"), want: false},
		{name: "read-only key", err: errors.New("ERROR: The key you are authenticating with has been marked as read only."), want: true},
		{name: "inside an access error", err: &accessError{message: "advice", err: dnsFailure}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, keyRefused(tt.err))
		})
	}
}

// The errors go-git returns for what servers really send, not hand-typed ones.
func TestExplainAccessErrorFromServers(t *testing.T) {
	const keyAdvice = "Add its public key"

	t.Run("Gitea refuses the key", func(t *testing.T) {
		// Gitea prints an empty line on stdout and the reason on stderr, which go-git doesn't read.
		err := pushCheckAgainst(t, "\n",
			"Gitea: Deploy key 7:kubeaid-acme-push is not authorized to write to acme/kubeaid-config.\n")
		explained := explainAccessError(err, keyAdvice)
		assert.Contains(t, explained, keyAdvice)
		assert.NotContains(t, explained, "couldn't reach")
	})

	t.Run("GitLab refuses the key", func(t *testing.T) {
		err := pushCheckAgainst(t, "",
			"remote: \nremote: ====\nremote: \nremote: ERROR: This deploy key does not have write access to this project.\n")
		explained := explainAccessError(err, keyAdvice)
		assert.Contains(t, explained, keyAdvice)
		assert.NotContains(t, explained, "couldn't reach")
	})

	t.Run("nothing listens on the port", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		address := listener.Addr().String()
		require.NoError(t, listener.Close())

		endpoint, err := transport.NewEndpoint("ssh://git@" + address + "/acme/kubeaid-config.git")
		require.NoError(t, err)
		auth := &gossh.Password{User: "git", HostKeyCallbackHelper: gossh.HostKeyCallbackHelper{
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // Nothing is reached.
		}}
		_, err = gossh.DefaultClient.NewReceivePackSession(endpoint, auth)
		require.Error(t, err)

		assert.Contains(t, explainAccessError(err, keyAdvice), "couldn't reach")
	})
}

// pushCheckAgainst asks a fake receive-pack for its refs. It prints stdout and stderr, then exits 1.
func pushCheckAgainst(t *testing.T, stdout, stderr string) error {
	t.Helper()
	server := filepath.Join(t.TempDir(), "receive-pack")
	require.NoError(t, os.WriteFile(server+".out", []byte(stdout), 0o600))
	require.NoError(t, os.WriteFile(server+".err", []byte(stderr), 0o600))
	script := []byte("#!/bin/sh\ncat \"$0.out\"\ncat \"$0.err\" >&2\nexit 1\n")
	require.NoError(t, os.WriteFile(server, script, 0o700)) //nolint:gosec // The fake server has to run.

	endpoint, err := transport.NewEndpoint("file:///acme/kubeaid-config.git")
	require.NoError(t, err)
	session, err := file.NewClient(server, server).NewReceivePackSession(endpoint, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })

	_, err = session.AdvertisedReferences()
	require.Error(t, err)
	return err
}

// Making ArgoCD's key read-only would stop clusteraid's own pushes when it pushes with the same key.
func TestArgoCDKeyIsPushKey(t *testing.T) {
	const argoCDKey = "ssh-ed25519 AAAAargocd kubeaid-demo-argocd\n"
	deployKey := &config.SSHKeyPairConfig{PublicKey: argoCDKey}
	oldGit, oldAgent := config.ParsedGeneralConfig.Git, agentPublicKeysFn
	t.Cleanup(func() { config.ParsedGeneralConfig.Git, agentPublicKeysFn = oldGit, oldAgent })

	pushWith := func(keyPair *config.SSHKeyPairConfig, agentKeys ...string) bool {
		config.ParsedGeneralConfig.Git.SSHKeyPairConfig = keyPair
		agentPublicKeysFn = func() []string { return agentKeys }
		return argoCDKeyIsPushKey(deployKey)
	}
	keyFile := func(publicKey string) *config.SSHKeyPairConfig {
		return &config.SSHKeyPairConfig{PrivateKeyFilePath: "/keys/push", PublicKey: publicKey}
	}
	agentOnly := &config.SSHKeyPairConfig{UseSSHAgent: true}

	assert.True(t, pushWith(keyFile("ssh-ed25519 AAAAargocd other-comment")), "the push key file is the same key")
	assert.False(t, pushWith(keyFile("ssh-ed25519 AAAApush kubeaid-demo-push")), "a separate push key")
	assert.True(t, pushWith(agentOnly, "ssh-rsa AAAAyubi cardno:1", "ssh-ed25519 AAAAargocd"), "the agent holds it")
	assert.False(t, pushWith(agentOnly, "ssh-rsa AAAAyubi cardno:1"), "the agent holds other keys only")
}
