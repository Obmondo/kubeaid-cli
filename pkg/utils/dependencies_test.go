// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"github.com/docker/docker/api/types/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyExecutableInPathUsesInjectedLookPath(t *testing.T) {
	lookedUp := ""
	lookPath := func(file string) (string, error) {
		lookedUp = file
		return "/usr/bin/" + file, nil
	}

	err := verifyExecutableInPath("kubectl", lookPath)

	require.NoError(t, err)
	assert.Equal(t, "kubectl", lookedUp)
}

func TestEnsureRuntimeDependencyInstalledReturnsErrorForMissingExecutable(t *testing.T) {
	err := EnsureRuntimeDependencyInstalled(context.Background(), "definitely-not-a-kubeaid-runtime-dependency")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtime dependency unavailable")
	assert.Contains(t, err.Error(), "definitely-not-a-kubeaid-runtime-dependency")
}

func TestEnsureDockerDaemonReachableReturnsErrorForDeadSocket(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix:///nonexistent-kubeaid-docker.sock")

	err := EnsureDockerDaemonReachable(context.Background())

	var unavailable *DockerError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Fix, "docker isn't")
	assert.Contains(t, err.Error(), unavailable.Fix+": ", "the error keeps Docker's own message after the fix")
}

func TestDockerFixSaysHowToFixIt(t *testing.T) {
	installed := func(file string) (string, error) { return "/usr/bin/" + file, nil }
	missing := func(file string) (string, error) { return "", exec.ErrNotFound }

	tests := []struct {
		name     string
		pingErr  error
		lookPath lookPathFunc
		want     string
	}{
		{
			name:     "not installed",
			pingErr:  errors.New("Cannot connect to the Docker daemon at unix:///var/run/docker.sock"),
			lookPath: missing,
			want:     "docker isn't installed",
		},
		{
			name: "no permission",
			pingErr: errors.New("permission denied while trying to connect to the Docker daemon socket " +
				"at unix:///var/run/docker.sock"),
			lookPath: installed,
			want:     "sudo usermod -aG docker $USER",
		},
		{
			name:     "not running",
			pingErr:  errors.New("Cannot connect to the Docker daemon at unix:///var/run/docker.sock"),
			lookPath: installed,
			want:     "docker isn't running",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Contains(t, dockerFix(tc.pingErr, tc.lookPath), tc.want)
		})
	}
}

func TestK3sProblem(t *testing.T) {
	assert.NoError(t, K3sProblem(system.Info{CgroupVersion: "2"}))

	err := K3sProblem(system.Info{CgroupVersion: "1"})
	var dockerErr *DockerError
	require.ErrorAs(t, err, &dockerErr)
	assert.Contains(t, dockerErr.Fix, "cgroup v2")
}
