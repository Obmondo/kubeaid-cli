// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/transport"
	gossh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/constants"
	"github.com/Obmondo/clusteraid/pkg/globals"
)

func stubDocker(t *testing.T, reachable, canRunK3s error) *[]string {
	t.Helper()
	origReachable, origK3s := dockerReachableFn, dockerCanRunK3sFn
	t.Cleanup(func() { dockerReachableFn, dockerCanRunK3sFn = origReachable, origK3s })

	var called []string
	dockerReachableFn = func(context.Context) error {
		called = append(called, "reachable")
		return reachable
	}
	dockerCanRunK3sFn = func(context.Context) error {
		called = append(called, "k3s")
		return canRunK3s
	}
	return &called
}

func TestDockerChecks(t *testing.T) {
	dockerDown := errors.New("Docker isn't running. Start it with: sudo systemctl start docker")
	noCgroups := errors.New("Docker can't run K3s: cgroup v1")

	testCases := []struct {
		name           string
		provider       string
		skipMonitoring bool
		reachable      error
		canRunK3s      error
		want           []ConfigCheck
		wantCalled     []string
	}{
		{
			name:     "cloud provider needs both",
			provider: constants.CloudProviderHetzner,
			want: []ConfigCheck{
				{Name: "Docker is reachable"},
				{Name: "Docker can run the K3D cluster"},
			},
			wantCalled: []string{"reachable", "k3s"},
		},
		{
			name:      "K3s check is skipped when Docker is down",
			provider:  constants.CloudProviderLocal,
			reachable: dockerDown,
			want: []ConfigCheck{
				{Name: "Docker is reachable", Err: dockerDown},
				{Name: "Docker can run the K3D cluster", Skipped: "Docker isn't reachable"},
			},
			wantCalled: []string{"reachable"},
		},
		{
			name:      "K3s problem fails",
			provider:  constants.CloudProviderAWS,
			canRunK3s: noCgroups,
			want: []ConfigCheck{
				{Name: "Docker is reachable"},
				{Name: "Docker can run the K3D cluster", Err: noCgroups},
			},
			wantCalled: []string{"reachable", "k3s"},
		},
		{
			name:       "bare metal needs Docker for monitoring, not K3s",
			provider:   constants.CloudProviderBareMetal,
			want:       []ConfigCheck{{Name: "Docker is reachable"}},
			wantCalled: []string{"reachable"},
		},
		{
			name:           "bare metal without monitoring needs no Docker",
			provider:       constants.CloudProviderBareMetal,
			skipMonitoring: true,
			want: []ConfigCheck{{
				Name:    "Docker is reachable",
				Skipped: "bare-metal with --skip-monitoring-setup doesn't need Docker",
			}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			called := stubDocker(t, tc.reachable, tc.canRunK3s)
			got := dockerChecks(t.Context(), tc.provider, tc.skipMonitoring)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.wantCalled, *called)
		})
	}
}

func stubGitAccess(t *testing.T, argoCDCanPush bool, argoCDErr, pushErr error) *[]string {
	t.Helper()
	origAuth, origArgoCD, origPush := gitAuthMethodFn, argoCDDeployKeyAccessFn, pushKeyAccessFn
	origConfig := config.ParsedGeneralConfig
	t.Cleanup(func() {
		gitAuthMethodFn, argoCDDeployKeyAccessFn, pushKeyAccessFn = origAuth, origArgoCD, origPush
		config.ParsedGeneralConfig = origConfig
	})

	config.ParsedGeneralConfig = &config.GeneralConfig{}
	config.ParsedGeneralConfig.Forks.KubeaidConfigFork.URL = "git@github.com:acme/kubeaid-config.git"

	agent := &gossh.PublicKeysCallback{}
	var order []string
	gitAuthMethodFn = func(context.Context) (transport.AuthMethod, error) {
		order = append(order, "auth")
		return agent, nil
	}
	argoCDDeployKeyAccessFn = func(context.Context) (bool, error) {
		order = append(order, "argocd")
		return argoCDCanPush, argoCDErr
	}
	pushKeyAccessFn = func(_ context.Context, auth transport.AuthMethod) error {
		order = append(order, "push")
		assert.Same(t, agent, auth, "the push check uses the git auth method")
		return pushErr
	}
	return &order
}

func TestGitAccessChecks(t *testing.T) {
	t.Run("both keys work", func(t *testing.T) {
		order := stubGitAccess(t, false, nil, nil)
		got := gitAccessChecks(t.Context())
		assert.Equal(t, []ConfigCheck{
			{Name: "ArgoCD's deploy key can read kubeaid-config"},
			{Name: "clusteraid can push to kubeaid-config"},
		}, got)
		assert.Equal(t, []string{"auth", "argocd", "push"}, *order,
			"the auth method writes known_hosts, which the deploy key check reads")
	})

	t.Run("ArgoCD key that can push is a warning", func(t *testing.T) {
		stubGitAccess(t, true, nil, nil)
		got := gitAccessChecks(t.Context())
		require.NoError(t, got[0].Err)
		assert.Equal(t, "ArgoCD's deploy key can read kubeaid-config, but can also push", got[0].Name)
		assert.Contains(t, got[0].Warning, "turn its write access off")
	})

	t.Run("a failing key doesn't stop the other check", func(t *testing.T) {
		argoCDErr := &accessError{message: "ArgoCD's deploy key can't read it. Add its public key", err: transport.ErrAuthorizationFailed}
		pushErr := &accessError{message: "clusteraid can't push to it", err: transport.ErrRepositoryNotFound}
		order := stubGitAccess(t, false, argoCDErr, pushErr)

		got := gitAccessChecks(t.Context())
		require.Len(t, got, 2)
		assert.ErrorIs(t, got[0].Err, transport.ErrAuthorizationFailed)
		assert.ErrorIs(t, got[1].Err, transport.ErrRepositoryNotFound)
		assert.Equal(t, []string{"auth", "argocd", "push"}, *order)
	})
}

func TestGitAccessChecks_NoSSHAgentStillListsEveryCheck(t *testing.T) {
	order := stubGitAccess(t, false, nil, nil)
	config.ParsedGeneralConfig.Git.SSHKeyPairConfig = &config.SSHKeyPairConfig{UseSSHAgent: true}
	agentErr := errors.New("SSH agent failed: SSH_AUTH_SOCK not-specified")
	gitAuthMethodFn = func(context.Context) (transport.AuthMethod, error) {
		*order = append(*order, "auth")
		return nil, agentErr
	}

	got := gitAccessChecks(t.Context())

	require.Len(t, got, 2, "config check doesn't stop: both checks are listed")
	require.NoError(t, got[0].Err, "ArgoCD's key doesn't need the agent")
	require.ErrorIs(t, got[1].Err, agentErr)
	assert.Contains(t, got[1].Err.Error(), "clusteraid can't use your SSH agent")
	assert.Contains(t, got[1].Err.Error(), "git.privateKeyFilePath")
	assert.Equal(t, []string{"auth", "argocd"}, *order, "no push attempt without a Git login")
}

func TestAccessError(t *testing.T) {
	err := &accessError{message: "Add its public key", err: transport.ErrAuthorizationFailed}
	assert.Equal(t, "Add its public key", err.Error(), "the advice is what config check prints")
	assert.ErrorIs(t, err, transport.ErrAuthorizationFailed)
}

func TestRenderConfigChecks(t *testing.T) {
	report, failed := RenderConfigChecks([]ConfigCheck{
		{Name: "general.yaml and secrets.yaml are valid"},
		{Name: "Docker is reachable", Err: errors.New("Docker isn't running.\nStart it with: systemctl start docker")},
		{Name: "Docker can run the K3D cluster", Skipped: "Docker isn't reachable"},
		{Name: "ArgoCD's deploy key can read kubeaid-config", Warning: "It can push too"},
		{Name: "clusteraid can push to kubeaid-config", Err: errors.New("Add it: ssh-ed25519 AAAA kubeaid-demo-push")},
	})

	assert.Equal(t, 2, failed)
	assert.Contains(t, report, "✓ general.yaml and secrets.yaml are valid")
	assert.Contains(t, report, "✗ Docker is reachable\n    Docker isn't running.\n    Start it with: systemctl start docker\n")
	assert.Contains(t, report, "- Docker can run the K3D cluster (skipped: Docker isn't reachable)")
	assert.Contains(t, report, "⚠ ArgoCD's deploy key can read kubeaid-config\n    It can push too\n")
	assert.Contains(t, report, "\n    Add it: ssh-ed25519 AAAA kubeaid-demo-push\n", "the key stays on one line")

	_, failed = RenderConfigChecks([]ConfigCheck{{Name: "ok"}, {Name: "skipped", Skipped: "why"}, {Name: "warn", Warning: "w"}})
	assert.Zero(t, failed)
}

func TestNeedsDocker(t *testing.T) {
	assert.True(t, needsDocker(constants.CloudProviderLocal, true))
	assert.True(t, needsDocker(constants.CloudProviderBareMetal, false))
	assert.False(t, needsDocker(constants.CloudProviderBareMetal, true))
	assert.True(t, needsK3s(constants.CloudProviderAzure))
	assert.False(t, needsK3s(constants.CloudProviderBareMetal))

	// Local k0s runs on this machine, not in Docker.
	defer func(local *config.LocalConfig) { config.ParsedGeneralConfig.Cloud.Local = local }(config.ParsedGeneralConfig.Cloud.Local)
	config.ParsedGeneralConfig.Cloud.Local = &config.LocalConfig{Distribution: constants.LocalDistributionK0s}
	assert.False(t, needsK3s(constants.CloudProviderLocal))
	assert.False(t, needsDocker(constants.CloudProviderLocal, true))
	assert.True(t, needsDocker(constants.CloudProviderLocal, false))
}

// BYOH bootstraps check every host before creating anything, so config check does too.
func TestCheckConfig_BYOHHosts(t *testing.T) {
	stubDocker(t, nil, nil)
	stubGitAccess(t, false, nil, nil)
	origProvider, origHosts := globals.CloudProviderName, byohHostsCheckFn
	t.Cleanup(func() { globals.CloudProviderName, byohHostsCheckFn = origProvider, origHosts })
	byohHostsCheckFn = func(context.Context) error {
		return errors.New("10.0.0.5: the control-plane virtual IP answers already")
	}

	globals.CloudProviderName = constants.CloudProviderBYOH
	checks := CheckConfig(t.Context(), CheckConfigArgs{})
	last := checks[len(checks)-1]
	assert.Equal(t, "The BYOH hosts are ready", last.Name)
	assert.EqualError(t, last.Err, "10.0.0.5: the control-plane virtual IP answers already")

	globals.CloudProviderName = constants.CloudProviderLocal
	for _, check := range CheckConfig(t.Context(), CheckConfigArgs{}) {
		assert.NotEqual(t, "The BYOH hosts are ready", check.Name)
	}
}
