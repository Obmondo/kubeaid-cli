// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func withHostResetTimeout(t *testing.T, timeout time.Duration) {
	t.Helper()
	original := hostResetTimeout
	hostResetTimeout = timeout
	t.Cleanup(func() { hostResetTimeout = original })
}

// `cluster delete` returns as soon as Cluster API lets go of the hosts, while kubeadm reset may still
// be running on one of them : the wait lasts until that host's node is gone.
func TestWaitUntilHostsResetWaitsForSlowResets(t *testing.T) {
	fastPolling(t)
	withBYOHConfig(t, labCluster())

	slow := &fakeSession{agentRunning: true, runsNode: true}
	sessions := map[string]*fakeSession{"10.97.0.11": {agentRunning: true}, "10.97.0.21": slow}
	checks := 0
	provider := &BYOH{dial: func(_ context.Context, h host) (session, error) {
		if h.address == "10.97.0.21" {
			checks++
			if checks == 3 {
				slow.runsNode = false // The reset finished.
			}
		}
		return sessions[h.address], nil
	}}

	require.NoError(t, provider.WaitUntilHostsReset(context.Background()))
	assert.Equal(t, 3, checks)
}

func TestWaitUntilHostsResetNamesHostsStillRunningANode(t *testing.T) {
	fastPolling(t)
	withHostResetTimeout(t, 50*time.Millisecond)
	withBYOHConfig(t, labCluster())

	sessions := map[string]*fakeSession{
		"10.97.0.11": {agentRunning: true},
		"10.97.0.21": {agentRunning: true, runsNode: true},
	}
	err := providerFor(sessions).WaitUntilHostsReset(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "still running a Kubernetes node: 10.97.0.21")
	assert.NotContains(t, err.Error(), "10.97.0.11")
}

// An unreachable host can't be checked, so it doesn't hold the delete up.
func TestWaitUntilHostsResetSkipsUnreachableHosts(t *testing.T) {
	fastPolling(t)
	withBYOHConfig(t, labCluster())

	reset := &fakeSession{agentRunning: true}
	provider := &BYOH{dial: func(_ context.Context, h host) (session, error) {
		if h.address == "10.97.0.21" {
			return nil, errors.New("no route to host")
		}
		return reset, nil
	}}

	require.NoError(t, provider.WaitUntilHostsReset(context.Background()))
}
