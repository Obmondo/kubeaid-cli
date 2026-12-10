// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package forge

import (
	"context"
	"strings"
)

// DeployKeys maps each deploy key on the repo, by KeyMaterial, to whether it can push.
func (c *Client) DeployKeys(ctx context.Context) (map[string]bool, error) {
	type deployKey struct {
		Key      string `json:"key"`
		ReadOnly *bool  `json:"read_only"` // GitHub, Gitea
		CanPush  *bool  `json:"can_push"`  // GitLab
	}

	var (
		out string
		err error
	)
	switch c.Kind {
	case GitLab:
		out, err = c.apiPaginated(ctx, c.projectPath()+"/deploy_keys")
	case Gitea:
		// tea api can't paginate; a config repo has a handful of keys.
		out, err = c.api(ctx, "", "repos/"+c.RepoName()+"/keys?limit=50")
	case GitHub:
		out, err = c.apiPaginated(ctx, "repos/"+c.RepoName()+"/keys")
	}
	if err != nil {
		return nil, err
	}

	keys, err := decodeArrays[deployKey](out)
	if err != nil {
		return nil, err
	}
	onRepo := make(map[string]bool, len(keys))
	for _, key := range keys {
		canPush := false
		switch {
		case key.CanPush != nil:
			canPush = *key.CanPush
		case key.ReadOnly != nil:
			canPush = !*key.ReadOnly
		}
		onRepo[KeyMaterial(key.Key)] = canPush
	}
	return onRepo, nil
}

// AddDeployKey adds authorizedKey to the repo as a deploy key named title.
func (c *Client) AddDeployKey(ctx context.Context, title, authorizedKey string, write bool) error {
	key := strings.TrimSpace(authorizedKey)
	if c.Kind == GitLab {
		_, err := c.api(ctx, "POST", c.projectPath()+"/deploy_keys",
			str("title", title), str("key", key), boolean("can_push", write))
		return err
	}
	_, err := c.api(ctx, "POST", "repos/"+c.RepoName()+"/keys",
		str("title", title), str("key", key), boolean("read_only", !write))
	return err
}

// apiPaginated is a GET of every page: gh and glab print the pages back to back.
func (c *Client) apiPaginated(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	out, err := run(ctx, c.CLI(), "api", "--hostname", c.Host, "--paginate", path)
	return out, classify(err)
}

// KeyMaterial is the "type base64" part of an authorized_keys line, without the comment.
func KeyMaterial(authorizedKey string) string {
	fields := strings.Fields(authorizedKey)
	if len(fields) < 2 {
		return authorizedKey
	}
	return fields[0] + " " + fields[1]
}
