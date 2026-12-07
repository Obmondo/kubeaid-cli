// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/docker/docker/api/types/system"
	dockerClientLib "github.com/docker/docker/client"
)

type lookPathFunc func(file string) (string, error)

func verifyExecutableInPath(name string, lookPath lookPathFunc) error {
	if _, err := lookPath(name); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Returns an error if the given runtime dependency / executable isn't found in PATH.
func EnsureRuntimeDependencyInstalled(_ context.Context, name string) error {
	if err := verifyExecutableInPath(name, exec.LookPath); err != nil {
		return fmt.Errorf("runtime dependency unavailable: %w", err)
	}
	return nil
}

// Returns an error if the Docker daemon isn't reachable. K3D and the containerized
// KubePrometheus build talk to the daemon via its API - a binary in PATH isn't enough.
func EnsureDockerDaemonReachable(ctx context.Context) error {
	dockerClient, err := newDockerClient()
	if err != nil {
		return err
	}
	defer func() { _ = dockerClient.Close() }()

	if _, err := dockerClient.Ping(ctx); err != nil {
		return &DockerError{Fix: dockerFix(err, exec.LookPath), Err: err}
	}
	return nil
}

// EnsureDockerCanRunK3s returns an error when the K3s clusters that k3d
// creates can't run on this Docker host. Check EnsureDockerDaemonReachable first.
func EnsureDockerCanRunK3s(ctx context.Context) error {
	info, err := DockerInfo(ctx)
	if err != nil {
		return err
	}
	return K3sProblem(info)
}

// DockerInfo describes the Docker host. With Docker Desktop, that's its VM,
// not this machine.
func DockerInfo(ctx context.Context) (system.Info, error) {
	dockerClient, err := newDockerClient()
	if err != nil {
		return system.Info{}, err
	}
	defer func() { _ = dockerClient.Close() }()

	info, err := dockerClient.Info(ctx)
	if err != nil {
		return system.Info{}, fmt.Errorf("reading Docker info: %w", err)
	}
	return info, nil
}

// K3sProblem returns why K3s can't run on a Docker host, or nil.
func K3sProblem(info system.Info) error {
	// The kubelet refuses to start on cgroup v1 from Kubernetes v1.35, and
	// K3s comes with the kubelet.
	if info.CgroupVersion == "1" {
		return &DockerError{
			Fix: "docker uses cgroup v1, which Kubernetes v1.35 and later don't run on, switch the host to" +
				" cgroup v2 (boot with systemd.unified_cgroup_hierarchy=1), then run the same command again",
			Err: errors.New("docker cgroup version is 1"),
		}
	}
	return nil
}

func newDockerClient() (*dockerClientLib.Client, error) {
	dockerClient, err := dockerClientLib.NewClientWithOpts(
		dockerClientLib.FromEnv,
		dockerClientLib.WithAPIVersionNegotiation(),
	)
	if err != nil {
		return nil, fmt.Errorf("creating Docker client: %w", err)
	}
	return dockerClient, nil
}

// DockerError keeps the fix apart from Docker's own error, so the prompt can
// show just the fix and leave the details to the log file.
type DockerError struct {
	Fix string
	Err error
}

func (e *DockerError) Error() string { return e.Fix + ": " + e.Err.Error() }
func (e *DockerError) Unwrap() error { return e.Err }

// dockerFix says what's wrong with Docker and how to fix it, in words a new
// user can follow.
func dockerFix(pingErr error, lookPath lookPathFunc) string {
	switch {
	case verifyExecutableInPath("docker", lookPath) != nil:
		return "docker isn't installed, install it from https://docs.docker.com/get-docker/"
	case strings.Contains(pingErr.Error(), "permission denied"):
		return "your user can't use docker, run `sudo usermod -aG docker $USER`, then log out and back in"
	default:
		return "docker isn't running, start it and run the same command again"
	}
}
