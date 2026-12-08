// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"
	"fmt"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/stretchr/testify/assert"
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
	assert.Contains(t, explainAccessError(errors.New("dial tcp: lookup github.com: no such host"), keyAdvice),
		"couldn't reach")
	assert.Empty(t, explainAccessError(nil, keyAdvice))
}
