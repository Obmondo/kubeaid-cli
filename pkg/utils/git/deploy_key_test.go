// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package git

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

func TestCheckDeployKeyCanRead(t *testing.T) {
	ctx := t.Context()
	repoURL := "git@github.com:you/kubeaid-config.git"

	err := CheckDeployKeyCanRead(ctx, repoURL, &config.SSHKeyPairConfig{PrivateKey: "not a key"})
	assert.ErrorContains(t, err, "loading the deploy key")

	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	block, err := ssh.MarshalPrivateKey(privateKey, "")
	require.NoError(t, err)

	knownHosts := constants.OutputPathKnownHostsFile
	t.Cleanup(func() { constants.OutputPathKnownHostsFile = knownHosts })
	constants.OutputPathKnownHostsFile = filepath.Join(t.TempDir(), "missing")

	err = CheckDeployKeyCanRead(ctx, repoURL,
		&config.SSHKeyPairConfig{PrivateKey: string(pem.EncodeToMemory(block))})
	assert.ErrorContains(t, err, "loading known hosts")
}

func TestCheckCanPushRefusesABadURL(t *testing.T) {
	assert.ErrorContains(t, CheckCanPush(t.Context(), "ssh://[::1", nil), "parsing")
}
