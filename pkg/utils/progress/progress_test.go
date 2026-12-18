// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package progress

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh/agent"
)

// TestNoopBarIsSafe — every method on a zero-value Bar (the
// "no-op" returned by FromCtx for unattached contexts) must
// silently no-op. Guards library callers + unit tests that
// don't stand up a real progressbar.
func TestNoopBarIsSafe(t *testing.T) {
	var b *Bar // nil pointer
	require.NotPanics(t, func() {
		b.Describe("step")
		b.Substep("sub")
		release := b.RequestYubiKeyTouch("test op")
		release()
		b.Finish()
	})

	zero := &Bar{} // non-nil but bar field is nil
	require.NotPanics(t, func() {
		zero.Describe("step")
		zero.Substep("sub")
		release := zero.RequestYubiKeyTouch("test op")
		release()
		zero.Finish()
	})
}

func TestFromCtxRoundtrip(t *testing.T) {
	bar := New("header")
	defer bar.Finish()

	ctx := WithBar(context.Background(), bar)
	got := FromCtx(ctx)
	assert.Same(t, bar, got)
}

func TestFromCtxNoAttachReturnsNoop(t *testing.T) {
	got := FromCtx(context.Background())
	require.NotNil(t, got)
	require.Same(t, noopBar, got)

	require.NotPanics(t, func() {
		got.Substep("nothing happens")
	})
}

func TestSubstepTracksLastForTreeRedraw(t *testing.T) {
	bar := New("header")
	defer bar.Finish()
	bar.Describe("Provisioning")

	bar.Substep("Created Network")
	assert.Equal(t, "Created Network", bar.lastSubstep)

	bar.Substep("Created NAT Gateway")
	assert.Equal(t, "Created NAT Gateway", bar.lastSubstep)
}

func TestStepHeadersAreNumberedOnlyWhenTheTotalIsKnown(t *testing.T) {
	unnumbered := &Bar{}
	assert.Equal(t, "● Creating cluster", unnumbered.nextStepHeader("Creating cluster"))

	numbered := &Bar{}
	numbered.SetTotalSteps(2)
	assert.Equal(t, "● [1/2] Creating cluster", numbered.nextStepHeader("Creating cluster"))
	assert.Equal(t, "● [2/2] Syncing apps", numbered.nextStepHeader("Syncing apps"))

	// An unplanned step grows the total instead of printing [3/2].
	assert.Equal(t, "● [3/3] Backing up", numbered.nextStepHeader("Backing up"))
}

func TestSubstepsShowHowLongTheyTookOnlyWhenSlow(t *testing.T) {
	assert.Equal(t, "Synced root ArgoCD app", withDuration("Synced root ArgoCD app", 9*time.Second))
	assert.Equal(t, "Installed ArgoCD (4m 12s)", withDuration("Installed ArgoCD", 4*time.Minute+12*time.Second))
}

func TestFormatDuration(t *testing.T) {
	assert.Equal(t, "0s", FormatDuration(0))
	assert.Equal(t, "45s", FormatDuration(45*time.Second))
	assert.Equal(t, "2m 0s", FormatDuration(2*time.Minute))
	assert.Equal(t, "1h 0m 5s", FormatDuration(time.Hour+5*time.Second))
}

// Bootstrap finishes the bar before its last prompts, and anything after that
// can still print substeps. They must not restart the finished spinner.
func TestSubstepAfterFinishIsSafe(t *testing.T) {
	bar := New("header")
	bar.SetTotalSteps(1)
	bar.Describe("Step")
	bar.Finish()

	require.NotPanics(t, func() {
		bar.Substep("after finish")
		bar.InProgress("waiting")()
	})
	assert.True(t, bar.bar.IsFinished())
}

// Time spent waiting on the operator, like merging the kubeaid-config PR,
// isn't counted in the next substep's duration. A plain Pause, for work
// that prints its own output, still is.
func TestInputWaitIsLeftOutOfSubstepDurations(t *testing.T) {
	bar := New("header")
	defer bar.Finish()

	workStarted := time.Now().Add(-time.Minute)

	bar.lastProgressAt = workStarted
	bar.PauseForInput()
	bar.inputWaitStarted = bar.inputWaitStarted.Add(-10 * time.Minute)
	bar.Resume()
	assert.Less(t, time.Since(bar.lastProgressAt), 2*time.Minute,
		"the 10 minute wait must not count towards the next substep")
	assert.True(t, bar.inputWaitStarted.IsZero())

	bar.lastProgressAt = workStarted
	bar.Pause()
	bar.Resume()
	assert.Equal(t, workStarted, bar.lastProgressAt)
}

func TestNeedsTouch(t *testing.T) {
	assert.True(t, needsTouch(&agent.Key{Format: "ssh-rsa", Comment: "cardno:000612345678"}))
	assert.True(t, needsTouch(&agent.Key{Format: "sk-ssh-ed25519@openssh.com", Comment: "you@laptop"}))
	assert.False(t, needsTouch(&agent.Key{Format: "ssh-ed25519", Comment: "you@laptop"}))
}

// Each line clears the spinner's row in the same write, so a spinner render can't glue itself to
// the line, and goes to the bar's terminal even when os.Stderr is piped away.
func TestLinesClearTheSpinnerRowInTheSameWrite(t *testing.T) {
	bar := New("header")
	defer bar.Finish()
	var out strings.Builder
	bar.writer.inner = &out

	bar.Substep("Cloned repo")
	bar.Println(nil, "  ⚠ note")
	bar.InProgress("Waiting")()

	assert.Contains(t, out.String(), "\033[2K\r  "+substepTickStyle.Render(substepGlyph))
	assert.Contains(t, out.String(), "\033[2K\r  ⚠ note\n")
	assert.Contains(t, out.String(), "\033[2K\r  ↻ Waiting\n\033[2K\r\033[F\033[2K\r")
}

func TestFitCaption(t *testing.T) {
	assert.Equal(t, "Install k0s binaries on hosts", fitCaption("Install k0s binaries on hosts", 80))
	assert.Equal(t, "Install k…", fitCaption("Install k0s binaries on hosts", 26))
	assert.Equal(t, "Install k0s binaries on hosts", fitCaption("Install k0s binaries on hosts", 20), "too narrow to cut usefully")
}
