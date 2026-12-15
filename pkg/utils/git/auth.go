// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package git

import (
	"context"
	"errors"
	"log/slog"

	"github.com/go-git/go-git/v5/plumbing/transport"
	gossh "github.com/go-git/go-git/v5/plumbing/transport/ssh"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/assert"
)

// gitAuthMode reports which transport-auth construction path
// GetGitAuthMethod should take for the operator's git config.
type gitAuthMode int

const (
	// gitAuthModeAgent: dial $SSH_AUTH_SOCK; the agent owns the
	// private key (YubiKey-backed in our typical case). Default
	// when no private-key-file is configured, or when UseSSHAgent
	// is explicitly set.
	gitAuthModeAgent gitAuthMode = iota

	// gitAuthModePrivateKeyFile: read an unencrypted private key
	// from disk and use it directly. Selected only when the
	// operator gave a non-empty PrivateKeyFilePath AND did not opt
	// into the agent.
	gitAuthModePrivateKeyFile
)

// gitAuthModeFor selects the auth path based on the operator's git
// config. Pure function — split out from GetGitAuthMethod so the
// routing logic can be unit-tested without touching the filesystem,
// the SSH agent, or known-hosts files.
//
// The SSHKeyPairConfig is non-nil whenever ANY of its fields are set
// (including UseSSHAgent=true alone), so a nil-only check would mis-
// route YubiKey/agent operators into the file path with an empty path.
// The full predicate guards against that: pointer non-nil, UseSSHAgent
// false, AND PrivateKeyFilePath non-empty.
func gitAuthModeFor(gitConfig config.GitConfig) gitAuthMode {
	if gitConfig.SSHKeyPairConfig != nil &&
		!gitConfig.UseSSHAgent &&
		gitConfig.PrivateKeyFilePath != "" {
		return gitAuthModePrivateKeyFile
	}
	return gitAuthModeAgent
}

// UsesSSHAgent reports whether kubeaid-cli pushes with the SSH agent rather than a key file.
func UsesSSHAgent(gitConfig config.GitConfig) bool {
	return gitAuthModeFor(gitConfig) == gitAuthModeAgent
}

// Returns the Git authentication method which KubeAid CLI will use to interact with the
// KubeAid Config and / or KubeAid repositories. It stops the run when that fails.
//
// The config parser refuses a key file with a passphrase; such keys go through the SSH agent.
func GetGitAuthMethod(ctx context.Context) transport.AuthMethod {
	authMethod, err := GitAuthMethod(ctx)
	var setupErr *authSetupError
	if errors.As(err, &setupErr) {
		assert.AssertErrNil(ctx, setupErr.err, setupErr.message)
	}
	assert.AssertErrNil(ctx, err, "Failed setting up Git authentication")
	return authMethod
}

// GitAuthMethod is GetGitAuthMethod returning the error, for config check, which
// reports it with every other check instead of stopping.
func GitAuthMethod(ctx context.Context) (transport.AuthMethod, error) {
	slog.InfoContext(ctx, "Determining Git auth method")

	gitConfig := config.ParsedGeneralConfig.Git

	// Create the known hosts file, which contains
	// known hosts of common Git repo hosting providers (like Azure DevOps, GitLab etc.), and
	// any extra known hosts specified by the user.
	createKnownHostsFile(ctx)

	knownHostsCallback, err := gossh.NewKnownHostsCallback(constants.OutputPathKnownHostsFile)
	if err != nil {
		return nil, &authSetupError{message: "Failed creating known hosts callback", err: err}
	}

	if gitAuthModeFor(gitConfig) == gitAuthModePrivateKeyFile {
		publicKeysAuthMethod, err := gossh.NewPublicKeysFromFile(
			gitConfig.SSHUsername,
			gitConfig.PrivateKeyFilePath,
			"",
		)
		if err != nil {
			return nil, &authSetupError{message: "Failed generating SSH public key from SSH private key", err: err}
		}
		publicKeysAuthMethod.HostKeyCallback = knownHostsCallback

		slog.InfoContext(ctx, "Using SSH private key")
		return publicKeysAuthMethod, nil
	}

	// The other mode: the SSH agent.

	sshAgentAuthMethod, err := gossh.NewSSHAgentAuth(gitConfig.SSHUsername)
	if err != nil {
		return nil, &authSetupError{message: "SSH agent failed", err: err}
	}
	sshAgentAuthMethod.HostKeyCallback = knownHostsCallback

	slog.InfoContext(ctx, "Using SSH agent")
	return sshAgentAuthMethod, nil
}

// authSetupError reads as what failed, and keeps the cause for the log and errors.Is.
type authSetupError struct {
	message string
	err     error
}

func (e *authSetupError) Error() string { return e.message + ": " + e.err.Error() }
func (e *authSetupError) Unwrap() error { return e.err }
