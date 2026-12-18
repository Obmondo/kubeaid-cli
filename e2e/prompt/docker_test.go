// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt_test

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Same name as in promptrunner, which acts as if Docker isn't available when
// it's set.
const dockerErrorEnv = "KUBEAID_PROMPT_TEST_DOCKER_ERROR"

// Without Docker, a provider that needs it stops right after the provider
// question, so nobody answers everything first.
func TestLocal_StopsAfterProviderWithoutDocker(t *testing.T) {
	t.Setenv(dockerErrorEnv, "docker isn't running")
	binary := buildTestBinary(t)
	c, cmd := newConsole(t, binary, t.TempDir())

	// First the Kubernetes version, the same profiles for every provider.
	c.expectString("K8s version profile:")
	c.acceptDefault()

	c.expectString("Cloud provider:")
	c.selectOption(4) // local
	c.expectString("Cluster name:")
	c.sendLine("e2e-no-docker")

	c.expectString("local clusters need Docker: docker isn't running")

	var exitErr *exec.ExitError
	require.ErrorAs(t, cmd.Wait(), &exitErr)
	assert.Equal(t, 1, exitErr.ExitCode())
}

// Bare metal with --skip-monitoring-setup works without Docker, so its
// questions carry on.
func TestBareMetal_ContinuesWithoutDocker(t *testing.T) {
	t.Setenv(dockerErrorEnv, "docker isn't running")
	binary := buildTestBinary(t)
	c, cmd := newConsole(t, binary, t.TempDir())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	// First the Kubernetes version, the same profiles for every provider.
	c.expectString("K8s version profile:")
	c.acceptDefault()

	c.expectString("Cloud provider:")
	c.selectOption(bareMetalOption())
	c.expectString("Cluster name:")
	c.sendLine("e2e-no-docker")

	c.expectString("joining a NetBird mesh")
}

// Local k0s runs no K3D cluster, so like bare metal its questions carry on without Docker.
func TestLocalK0s_ContinuesWithoutDocker(t *testing.T) {
	if !localK0sOffered() {
		t.Skip("local-k0s is offered on Linux only")
	}
	t.Setenv(dockerErrorEnv, "docker isn't running")
	binary := buildTestBinary(t)
	c, cmd := newConsole(t, binary, t.TempDir())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	c.expectString("K8s version profile:")
	c.acceptDefault()
	c.expectString("Cloud provider:")
	c.selectOption(5) // local-k0s
	c.expectString("Cluster name:")
	c.sendLine("e2e-no-docker")

	c.expectString("Who gets a kubeconfig for the cluster?")
}
