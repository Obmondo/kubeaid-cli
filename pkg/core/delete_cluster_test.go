// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testMachineGVK = "cluster.x-k8s.io/v1beta2, Kind=Machine"
	testMachine    = "capi-cluster/acme-control-plane-x7k2p"
)

// Shaped like the errors 'clusterctl move' returns.
var (
	errFailedCallingWebhook = errors.New(`internal error occurred: failed calling webhook "validation.machine.cluster.x-k8s.io"`)

	errMoveCreating = fmt.Errorf("error creating %q %s: %w", testMachineGVK, testMachine, errFailedCallingWebhook)
	errMoveDeleting = fmt.Errorf("error deleting %q %s: %w", testMachineGVK, testMachine, errFailedCallingWebhook)
	errMovePaused   = errors.New("cannot start operation while the following Clusters are paused: capi-cluster/acme")
)

func TestFailedBeforeDeletingFromSource(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "creating in the target cluster",
			err:  errMoveCreating,
			want: true,
		},
		{
			name: "updating what an earlier attempt created",
			err: fmt.Errorf("action failed after 10 attempts: error updating %q %s: %w",
				testMachineGVK, testMachine, errFailedCallingWebhook,
			),
			want: true,
		},
		{
			name: "several objects of a group failing",
			err:  errors.Join(errMoveCreating, errMoveCreating),
			want: true,
		},
		{
			name: "waiting for resources to be ready to move",
			err:  errors.New("error waiting for resources to be ready to move: resource is not ready to move"),
			want: true,
		},
		{
			name: "pausing the source Cluster",
			err:  fmt.Errorf("error setting Cluster.Spec.Paused=true: %w", errFailedCallingWebhook),
			want: true,
		},
		{
			name: "deleting from the source cluster",
			err:  errMoveDeleting,
		},
		{
			name: "removing finalizers in the source cluster",
			err: fmt.Errorf("error removing finalizers from %q %s: %w",
				testMachineGVK, testMachine, errFailedCallingWebhook,
			),
		},
		{
			name: "reading, which happens both while creating and while deleting",
			err:  fmt.Errorf("error reading %q %s: %w", testMachineGVK, testMachine, errFailedCallingWebhook),
		},
		{
			name: "a Cluster paused before the move",
			err:  errMovePaused,
		},
		{
			name: "unpausing the target Cluster, after deleting",
			err:  fmt.Errorf("error setting Cluster.Spec.Paused=false: %w", errFailedCallingWebhook),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, failedBeforeDeletingFromSource(tc.err))
		})
	}
}

func TestRevertPivot(t *testing.T) {
	// Mutates revertPivotRetryDelay, moveToManagementClusterFn and unpauseMainClusterFn — sequential only.
	errUnpause := errors.New("connection refused")

	tests := []struct {
		name         string
		moveErrs     []error // Per attempt, the last one repeating.
		unpauseErrs  []error // Per call, then nil.
		wantErr      bool
		wantMoves    int
		wantUnpauses int
	}{
		{
			name:      "moves at the first attempt",
			moveErrs:  []error{nil},
			wantMoves: 1,
		},
		{
			name:         "undoes the pause of an attempt failing before deleting, then retries",
			moveErrs:     []error{errMoveCreating, nil},
			wantMoves:    2,
			wantUnpauses: 1,
		},
		{
			name:         "retries undoing the pause when that fails",
			moveErrs:     []error{errMoveCreating, nil},
			unpauseErrs:  []error{errUnpause},
			wantMoves:    2,
			wantUnpauses: 2,
		},
		{
			name:         "doesn't leave the main cluster paused when every attempt fails before deleting",
			moveErrs:     []error{errMoveCreating},
			wantErr:      true,
			wantMoves:    revertPivotAttempts,
			wantUnpauses: revertPivotAttempts,
		},
		{
			name:         "undoes the pause once more when undoing the last attempt's fails",
			moveErrs:     []error{errMoveCreating},
			unpauseErrs:  append(make([]error, revertPivotAttempts-1), errUnpause),
			wantErr:      true,
			wantMoves:    revertPivotAttempts,
			wantUnpauses: revertPivotAttempts + 1,
		},
		{
			name:      "keeps the pause of an attempt failing while deleting",
			moveErrs:  []error{errMoveDeleting, errMovePaused},
			wantErr:   true,
			wantMoves: revertPivotAttempts,
		},
		{
			name:      "doesn't unpause a Cluster paused before the move",
			moveErrs:  []error{errMovePaused},
			wantErr:   true,
			wantMoves: revertPivotAttempts,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origDelay, origMove, origUnpause := revertPivotRetryDelay, moveToManagementClusterFn, unpauseMainClusterFn
			t.Cleanup(func() {
				revertPivotRetryDelay, moveToManagementClusterFn, unpauseMainClusterFn = origDelay, origMove, origUnpause
			})
			revertPivotRetryDelay = 0

			moves, unpauses := 0, 0
			moveToManagementClusterFn = func(context.Context) error {
				err := tc.moveErrs[min(moves, len(tc.moveErrs)-1)]
				moves++
				return err
			}
			unpauseMainClusterFn = func(context.Context) error {
				var err error
				if unpauses < len(tc.unpauseErrs) {
					err = tc.unpauseErrs[unpauses]
				}
				unpauses++
				return err
			}

			err := revertPivot(context.Background())
			assert.Equal(t, tc.wantMoves, moves)
			assert.Equal(t, tc.wantUnpauses, unpauses)

			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}
