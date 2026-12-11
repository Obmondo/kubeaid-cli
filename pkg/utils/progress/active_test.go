// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package progress

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCurrentStep(t *testing.T) {
	t.Cleanup(func() { setActive(nil) })

	setActive(nil)
	assert.Empty(t, CurrentStep(), "no bar is running")

	bar := New("test")
	bar.Pause() // Keep the spinner off the test output.
	bar.Describe("Setting up the management cluster")
	setActive(bar)
	assert.Equal(t, "Setting up the management cluster", CurrentStep())

	release := bar.InProgress("Installing ArgoCD")
	assert.Equal(t, "Setting up the management cluster: Installing ArgoCD", CurrentStep())
	release()
	assert.Equal(t, "Setting up the management cluster: Installing ArgoCD", CurrentStep(),
		"a failure right after the release is still that substep's")

	bar.Substep("Installed ArgoCD")
	assert.Equal(t, "Setting up the management cluster", CurrentStep(), "a finished substep isn't the step")

	bar.finished = true
	assert.Empty(t, CurrentStep(), "a finished bar has no step")
}
