// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package githubapp

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/go-github/v88/github"
)

// KeyResult is what EnsureDeployKey did.
type KeyResult int

const (
	// KeyAdded means the key wasn't on the repo, and now is.
	KeyAdded KeyResult = iota
	// KeyAlreadyThere means the key was on the repo, with the right access.
	KeyAlreadyThere
	// KeyReplaced means the key was on the repo with the wrong access, and was added again with the
	// right one. GitHub can't change a deploy key's access in place.
	KeyReplaced
)

// KeyBlob is the base64 part of an authorized_keys line, the part that tells two keys apart.
func KeyBlob(authorizedKey string) string {
	fields := strings.Fields(authorizedKey)
	if len(fields) < 2 {
		return authorizedKey
	}
	return fields[1]
}

// EnsureDeployKey makes sure publicKey is a deploy key of the repo, read-only or with write access.
// It's safe to repeat: a key that's there already is left alone, or replaced when its access is wrong.
func EnsureDeployKey(ctx context.Context, repoURL, title, publicKey string, readOnly bool) (KeyResult, error) {
	repo, err := parseRepo(repoURL)
	if err != nil {
		return 0, err
	}
	result := KeyAdded
	err = call(ctx, repo, func(client *github.Client) error {
		keys, err := allPages(func(opts *github.ListOptions) ([]*github.Key, *github.Response, error) {
			return client.Repositories.ListKeys(ctx, repo.owner, repo.name, opts)
		})
		if err != nil {
			return err
		}
		var old *github.Key
		for _, key := range keys {
			if KeyBlob(key.GetKey()) == KeyBlob(publicKey) {
				old = key
				break
			}
		}
		switch {
		case old == nil:
			result = KeyAdded
		case old.GetReadOnly() == readOnly:
			result = KeyAlreadyThere
			return nil
		default:
			result = KeyReplaced
			if _, err := client.Repositories.DeleteKey(ctx, repo.owner, repo.name, old.GetID()); err != nil {
				return err
			}
		}

		_, _, err = client.Repositories.CreateKey(ctx, repo.owner, repo.name, &github.Key{
			Title: &title, Key: &publicKey, ReadOnly: &readOnly,
		})
		if err != nil && old != nil {
			restoreKey(ctx, client, repo, old)
		}
		return err
	})

	switch statusOf(err) {
	case 0:
		return result, err
	case http.StatusNotFound, http.StatusForbidden:
		return 0, fmt.Errorf("GitHub didn't add %s: adding deploy keys needs admin access to %s", title, repo)
	case http.StatusUnprocessableEntity:
		return 0, fmt.Errorf("GitHub didn't add %s, it's on another repo or account already (%s): "+
			"run config generate again and create a new key, or remove it there", title, reason(err))
	default:
		return 0, fmt.Errorf("GitHub didn't add %s: %s", title, reason(err))
	}
}

// restoreKey adds a deleted key back with its old title and access, after GitHub refused its
// replacement, so the repo keeps the access it had.
func restoreKey(ctx context.Context, client *github.Client, repo repoRef, old *github.Key) {
	title, key, readOnly := old.GetTitle(), old.GetKey(), old.GetReadOnly()
	_, _, err := client.Repositories.CreateKey(ctx, repo.owner, repo.name, &github.Key{
		Title: &title, Key: &key, ReadOnly: &readOnly,
	})
	if err != nil {
		slog.WarnContext(ctx, "Couldn't put the old deploy key back", slog.String("key", title), slog.Any("error", err))
	}
}

// AgentKeyThatCanPush returns the first of the SSH agent's keys that can push to the repo already:
// one on the user's GitHub account, or a deploy key of the repo with write access. "" when none can.
func AgentKeyThatCanPush(ctx context.Context, repoURL string, agentKeys []string) (string, error) {
	repo, err := parseRepo(repoURL)
	if err != nil {
		return "", err
	}
	canPush := map[string]bool{}
	err = call(ctx, repo, func(client *github.Client) error {
		user, _, err := client.Users.Get(ctx, "")
		if err != nil {
			return err
		}
		accountKeys, err := allPages(func(opts *github.ListOptions) ([]*github.Key, *github.Response, error) {
			return client.Users.ListKeys(ctx, user.GetLogin(), opts)
		})
		if err != nil {
			return err
		}
		repoKeys, err := allPages(func(opts *github.ListOptions) ([]*github.Key, *github.Response, error) {
			return client.Repositories.ListKeys(ctx, repo.owner, repo.name, opts)
		})
		if err != nil {
			return err
		}
		for _, key := range accountKeys {
			canPush[KeyBlob(key.GetKey())] = true
		}
		for _, key := range repoKeys {
			if !key.GetReadOnly() {
				canPush[KeyBlob(key.GetKey())] = true
			}
		}
		return nil
	})
	if statusOf(err) != 0 {
		return "", fmt.Errorf("GitHub didn't list the keys: %s", reason(err))
	}
	if err != nil {
		return "", err
	}
	for _, agentKey := range agentKeys {
		if canPush[KeyBlob(agentKey)] {
			return agentKey, nil
		}
	}
	return "", nil
}
