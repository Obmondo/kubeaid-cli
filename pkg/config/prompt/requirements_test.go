// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"

	"github.com/docker/docker/api/types/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/utils"
)

func TestRequireDocker(t *testing.T) {
	dockerDown := errors.New("docker isn't running")

	for _, provider := range []string{
		constants.CloudProviderLocal, constants.CloudProviderHetzner,
		constants.CloudProviderAWS, constants.CloudProviderAzure,
	} {
		err := requireDocker(provider, dockerDown)
		require.ErrorIs(t, err, dockerDown, provider)
		assert.Contains(t, err.Error(), provider+" clusters need Docker")

		assert.NoError(t, requireDocker(provider, nil), provider)
	}

	// Bare metal with --skip-monitoring-setup works without Docker, and
	// bootstrap checks the flag.
	assert.NoError(t, requireDocker(constants.CloudProviderBareMetal, dockerDown))
}

func TestCheckRequirements(t *testing.T) {
	kubectlFound := func(file string) (string, error) { return "/usr/bin/" + file, nil }
	kubectlMissing := func(string) (string, error) { return "", exec.ErrNotFound }
	dockerDown := &utils.DockerError{
		Fix: "docker isn't running, start it and run the same command again",
		Err: errors.New("Cannot connect to the Docker daemon at unix:///var/run/docker.sock"),
	}
	healthyDocker := system.Info{CgroupVersion: "2", MemTotal: 8 << 30}

	tests := []struct {
		name          string
		pingErr       error
		info          system.Info
		infoErr       error
		lookPath      func(string) (string, error)
		wantErr       string
		wantOutput    []string
		notWantOutput []string
	}{
		{
			name:          "all fine prints nothing",
			info:          healthyDocker,
			lookPath:      kubectlFound,
			notWantOutput: []string{"Warning", "Note"},
		},
		{
			name:     "Docker down shows only the fix",
			pingErr:  dockerDown,
			lookPath: kubectlFound,
			wantErr:  "docker isn't running",
			wantOutput: []string{
				"Warning: Docker isn't running, start it and run the same command again.",
				"except bare-metal with --skip-monitoring-setup",
			},
			notWantOutput: []string{"Cannot connect", "kubectl"},
		},
		{
			name:     "cgroup v1 stops providers that run K3s",
			info:     system.Info{CgroupVersion: "1", MemTotal: 8 << 30},
			lookPath: kubectlFound,
			wantErr:  "cgroup v1",
			wantOutput: []string{
				"Warning: Docker uses cgroup v1",
				"systemd.unified_cgroup_hierarchy=1",
				"Every provider needs this, except bare-metal.",
			},
		},
		{
			name:       "low memory is a warning, not an error",
			info:       system.Info{CgroupVersion: "2", MemTotal: 2 << 30},
			lookPath:   kubectlFound,
			wantOutput: []string{"Warning: Docker has 2.0 GB of memory, and a local install uses about 4 GB."},
		},
		{
			name:          "unreadable Docker info isn't an error",
			infoErr:       errors.New("reading Docker info: EOF"),
			lookPath:      kubectlFound,
			notWantOutput: []string{"Warning"},
		},
		{
			name:       "missing kubectl is a note, not an error",
			info:       healthyDocker,
			lookPath:   kubectlMissing,
			wantOutput: []string{"Note: kubectl isn't installed"},
		},
	}

	originalPingDocker, originalDockerInfo, originalLookPath := pingDocker, dockerInfo, lookPath
	t.Cleanup(func() { pingDocker, dockerInfo, lookPath = originalPingDocker, originalDockerInfo, originalLookPath })

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pingDocker = func(context.Context) error { return tc.pingErr }
			dockerInfo = func(context.Context) (system.Info, error) { return tc.info, tc.infoErr }
			lookPath = tc.lookPath

			var err error
			output := captureStderr(t, func() { err = CheckRequirements(t.Context()) })

			if tc.wantErr == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.wantErr)
			}
			for _, want := range tc.wantOutput {
				assert.Contains(t, output, want)
			}
			for _, notWant := range tc.notWantOutput {
				assert.NotContains(t, output, notWant)
			}
		})
	}
}

func captureStderr(t *testing.T, run func()) string {
	t.Helper()

	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	originalStderr := os.Stderr
	os.Stderr = writer
	defer func() { os.Stderr = originalStderr }()

	run()

	require.NoError(t, writer.Close())
	output, err := io.ReadAll(reader)
	require.NoError(t, err)
	return string(output)
}
