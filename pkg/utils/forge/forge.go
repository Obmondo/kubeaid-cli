// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

// Package forge does what plain Git can't (deploy keys and pull requests) through
// the forge CLI the operator is already logged in with: gh for GitHub, glab for
// GitLab and tea for Gitea. kubeaid-cli never sees or stores the token.
//
// Every call goes through the CLI's own "api" command, so all three answer in JSON.
package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"

	repourl "github.com/Obmondo/kubeaid-cli/pkg/repository/url"
)

// Kind is the forge software, which decides the CLI and the API paths.
type Kind int

const (
	GitHub Kind = iota
	GitLab
	Gitea
)

const (
	gitHubHost = "github.com"
	gitLabHost = "gitlab.com"
)

// Swapped in tests, so they don't depend on this machine's CLIs and logins.
var (
	lookPath = exec.LookPath
	run      = runCLI
)

// Client is a forge CLI logged in to the repo's host.
type Client struct {
	Kind  Kind
	Host  string
	Owner string
	Repo  string
	// login is the tea login for Host. gh and glab pick theirs by --hostname.
	login string
}

// CLI is the command's name, like "gh".
func (c *Client) CLI() string {
	switch c.Kind {
	case GitLab:
		return "glab"
	case Gitea:
		return "tea"
	case GitHub:
	}
	return "gh"
}

// ForgeName is the forge as operators call it, like "GitHub".
func (c *Client) ForgeName() string {
	switch c.Kind {
	case GitLab:
		return "GitLab"
	case Gitea:
		return "Gitea"
	case GitHub:
	}
	return "GitHub"
}

// RepoName is owner/repo.
func (c *Client) RepoName() string {
	return c.Owner + "/" + c.Repo
}

// PRWord is what the forge calls a pull request.
func (c *Client) PRWord() string {
	if c.Kind == GitLab {
		return "merge request"
	}
	return "pull request"
}

// Detect returns the forge CLI logged in to the repo's host, or nil when there's
// none. github.com only tries gh and gitlab.com only glab. Any other host is
// self-hosted, so it tries tea, then glab, then gh (GitHub Enterprise).
func Detect(ctx context.Context, repoURL string) *Client {
	parsed, err := repourl.Parse(repoURL)
	if err != nil || parsed == nil {
		return nil
	}
	host := parsed.HostName()

	kinds := []Kind{Gitea, GitLab, GitHub}
	switch host {
	case gitHubHost:
		kinds = []Kind{GitHub}
	case gitLabHost:
		kinds = []Kind{GitLab}
	}

	for _, kind := range kinds {
		client := &Client{Kind: kind, Host: host, Owner: parsed.Owner, Repo: parsed.Repository}
		if _, err := lookPath(client.CLI()); err != nil {
			continue
		}
		if client.loggedIn(ctx) {
			return client
		}
	}
	return nil
}

func (c *Client) loggedIn(ctx context.Context) bool {
	if c.Kind == Gitea {
		login, err := c.teaLogin(ctx)
		if err != nil || login == "" {
			return false
		}
		c.login = login
		return true
	}
	_, err := run(ctx, c.CLI(), "auth", "status", "--hostname", c.Host)
	return err == nil
}

// teaLogin finds the tea login whose URL is on the repo's host.
func (c *Client) teaLogin(ctx context.Context) (string, error) {
	out, err := run(ctx, "tea", "logins", "list", "--output", "json")
	if err != nil {
		return "", err
	}
	var logins []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	if err := json.Unmarshal([]byte(out), &logins); err != nil {
		return "", fmt.Errorf("reading tea's logins: %w", err)
	}
	for _, login := range logins {
		parsed, err := url.Parse(login.URL)
		if err == nil && parsed.Hostname() == c.Host {
			return login.Name, nil
		}
	}
	return "", nil
}

// field is one request body field. typed ones (booleans, numbers) go with -F,
// strings verbatim with -f.
type field struct {
	key, value string
	typed      bool
}

func str(key, value string) field { return field{key: key, value: value} }

func boolean(key string, value bool) field {
	return field{key: key, value: fmt.Sprint(value), typed: true}
}

// api runs the CLI's api command against path, with method and body fields.
func (c *Client) api(ctx context.Context, method, path string, fields ...field) (string, error) {
	args := []string{"api", "--hostname", c.Host}
	if c.Kind == Gitea {
		args = []string{"api", "--login", c.login}
	}
	if method != "" {
		args = append(args, "--method", method)
	}
	for _, f := range fields {
		flag := "-f"
		if f.typed {
			flag = "-F"
		}
		args = append(args, flag, f.key+"="+f.value)
	}
	args = append(args, path)
	out, err := run(ctx, c.CLI(), args...)
	if err != nil {
		return "", err
	}
	// tea api exits 0 on an HTTP error, so Gitea's error body is the only sign of one.
	if c.Kind == Gitea {
		if message, failed := giteaError(out); failed {
			return "", errors.New(message)
		}
	}
	return out, nil
}

// giteaError reports whether body is Gitea's error response, which always links
// the API docs: {"message": "...", "url": ".../api/swagger"}.
func giteaError(body string) (string, bool) {
	var parsed struct {
		Message string `json:"message"`
		URL     string `json:"url"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(body)), &parsed) != nil {
		return "", false
	}
	if !strings.HasSuffix(parsed.URL, "/api/swagger") {
		return "", false
	}
	if parsed.Message == "" {
		parsed.Message = "Gitea refused the request"
	}
	return parsed.Message, true
}

// projectPath is GitLab's URL-encoded project id.
func (c *Client) projectPath() string {
	return "projects/" + url.PathEscape(c.RepoName())
}

// runCLI returns the CLI's last line of stderr as the error: the CLIs print the
// HTTP status first and the forge's reason, like "key is already in use", last.
func runCLI(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // fixed binaries, args built by kubeaid-cli
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if reason := apiErrorMessage(stdout.String()); reason != "" {
			return "", errors.New(reason)
		}
		if reason := lastLine(stderr.String()); reason != "" {
			return "", errors.New(reason)
		}
		return "", err
	}
	return stdout.String(), nil
}

// apiErrorMessage digs the forge's reason out of an error body, which gh and glab
// print on stdout. GitHub puts the detail in errors[].message, GitLab and Gitea in message.
func apiErrorMessage(body string) string {
	var parsed struct {
		Message any `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(body)), &parsed) != nil {
		return ""
	}
	for _, e := range parsed.Errors {
		if e.Message != "" {
			return e.Message
		}
	}
	switch message := parsed.Message.(type) {
	case string:
		return message
	case nil:
		return ""
	default:
		// GitLab sends validation errors as {"message": {"field": ["reason"]}}.
		encoded, _ := json.Marshal(message)
		return string(encoded)
	}
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(s[strings.LastIndex(s, "\n")+1:])
}

// decodeArrays reads one or more JSON arrays back to back, which is what
// --paginate prints, into a single slice.
func decodeArrays[T any](out string) ([]T, error) {
	var all []T
	decoder := json.NewDecoder(strings.NewReader(out))
	for decoder.More() {
		var page []T
		if err := decoder.Decode(&page); err != nil {
			return nil, err
		}
		all = append(all, page...)
	}
	return all, nil
}
