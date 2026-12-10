// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package git

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/http"
	gossh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsAgentAuth(t *testing.T) {
	testCases := []struct {
		name string
		auth transport.AuthMethod
		want bool
	}{
		{name: "ssh agent", auth: &gossh.PublicKeysCallback{}, want: true},
		{name: "key file", auth: &gossh.PublicKeys{}, want: false},
		{name: "https", auth: &http.BasicAuth{}, want: false},
		{name: "none", auth: nil, want: false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isAgentAuth(tc.auth))
		})
	}
}

// checks returns a merged func that answers with results in order, then keeps
// returning the last one, and counts the calls.
func checks(results ...checkResult) (func() (bool, error), *atomic.Int32) {
	var calls atomic.Int32
	return func() (bool, error) {
		r := results[min(int(calls.Load()), len(results)-1)]
		calls.Add(1)
		return r.merged, r.err
	}, &calls
}

type checkResult struct {
	merged bool
	err    error
}

func TestPollUntilMerged(t *testing.T) {
	networkErr := errors.New("ssh: handshake failed: connection reset by peer")

	testCases := []struct {
		name      string
		results   []checkResult
		wantCalls int
		wantErr   error
	}{
		{
			name:      "already merged returns on the first check",
			results:   []checkResult{{merged: true}},
			wantCalls: 1,
		},
		{
			name:      "merged on a later tick",
			results:   []checkResult{{}, {}, {merged: true}},
			wantCalls: 3,
		},
		{
			name:      "network error is checked again",
			results:   []checkResult{{err: networkErr}, {merged: true}},
			wantCalls: 2,
		},
		{
			name:      "dropped network or DNS is checked again",
			results:   []checkResult{{err: errors.New("dial tcp: lookup github.com: no such host")}, {err: errors.New("network is unreachable")}, {merged: true}},
			wantCalls: 3,
		},
		{
			name:      "an unknown error is checked again",
			results:   []checkResult{{err: errors.New("gh: HTTP 502")}, {merged: true}},
			wantCalls: 2,
		},
		{
			name:      "missing repo stops the wait",
			results:   []checkResult{{err: transport.ErrRepositoryNotFound}},
			wantCalls: 1,
			wantErr:   transport.ErrRepositoryNotFound,
		},
		{
			name:      "closed PR stops the wait",
			results:   []checkResult{{}, {err: errPRClosed}},
			wantCalls: 2,
			wantErr:   errPRClosed,
		},
		{
			name:      "refused key stops the wait",
			results:   []checkResult{{err: transport.ErrAuthorizationFailed}},
			wantCalls: 1,
			wantErr:   transport.ErrAuthorizationFailed,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			merged, calls := checks(tc.results...)
			err := pollUntilMerged(t.Context(), time.Millisecond, merged)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantCalls, int(calls.Load()))
		})
	}
}

func TestPollUntilMerged_StopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	merged, calls := checks(checkResult{})

	done := make(chan error, 1)
	go func() { done <- pollUntilMerged(ctx, time.Hour, merged) }()

	// The first check runs right away; the next would be an hour later.
	require.Eventually(t, func() bool { return calls.Load() == 1 }, time.Second, time.Millisecond)
	cancel()

	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("pollUntilMerged didn't stop when the context was cancelled")
	}
}

func TestRenderPRMergeBox_ShowsHint(t *testing.T) {
	box := renderPRMergeBox(openAndMergeHeader,
		"https://github.com/acme/kubeaid-config/compare/main...kubeaid-demo", mergePollHint())
	assert.Contains(t, box, "https://github.com/acme/kubeaid-config/compare/main...kubeaid-demo")
	assert.Contains(t, box, "Checking every 10s")
	assert.NotContains(t, box, "ENTER")

	box = renderPRMergeBox(openAndMergeHeader, "https://example.com/pr", mergeEnterHint)
	assert.Contains(t, box, "Press ENTER once merged")
}
