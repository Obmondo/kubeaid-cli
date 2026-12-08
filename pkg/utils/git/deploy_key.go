// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package git

import (
	"context"
	"errors"
	"fmt"

	goGit "github.com/go-git/go-git/v5"
	goGitConfig "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"
	gossh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
)

// DeployKeyAuth must run after GetGitAuthMethod, which writes the known hosts file.
func DeployKeyAuth(deployKey *config.SSHKeyPairConfig) (transport.AuthMethod, error) {
	auth, err := gossh.NewPublicKeys(config.ParsedGeneralConfig.Git.SSHUsername, []byte(deployKey.PrivateKey), "")
	if err != nil {
		return nil, fmt.Errorf("loading the deploy key: %w", err)
	}
	auth.HostKeyCallback, err = gossh.NewKnownHostsCallback(constants.OutputPathKnownHostsFile)
	if err != nil {
		return nil, fmt.Errorf("loading known hosts: %w", err)
	}
	return auth, nil
}

func CheckCanRead(ctx context.Context, repoURL string, auth transport.AuthMethod) error {
	remote := goGit.NewRemote(memory.NewStorage(), &goGitConfig.RemoteConfig{
		Name: goGit.DefaultRemoteName,
		URLs: []string{repoURL},
	})
	_, err := retryGitOperationWithResult(ctx, "list refs with the deploy key",
		func() ([]*plumbing.Reference, error) {
			return remote.ListContext(ctx, &goGit.ListOptions{Auth: auth})
		},
	)
	if errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return nil
	}
	return err
}

// CheckCanPush asks for push access without pushing anything, so a read-only deploy key fails here.
func CheckCanPush(ctx context.Context, repoURL string, auth transport.AuthMethod) error {
	endpoint, err := transport.NewEndpoint(repoURL)
	if err != nil {
		return fmt.Errorf("parsing %s: %w", repoURL, err)
	}
	releaseTouch := requestTouchIfAuth(ctx, "check push access to "+repoURL, auth)
	defer releaseTouch()

	return retryGitOperation(ctx, "check push access", func() error {
		session, err := gossh.DefaultClient.NewReceivePackSession(endpoint, auth)
		if err != nil {
			return err
		}
		defer func() { _ = session.Close() }()

		_, err = session.AdvertisedReferencesContext(ctx)
		return err
	})
}
