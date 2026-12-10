// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"

	repourl "github.com/Obmondo/kubeaid-cli/pkg/repository/url"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
)

// Swapped in tests, so they don't depend on this machine's gh login or ask on a TTY.
var (
	ghLookPath     = exec.LookPath
	runGH          = runGHCommand
	confirmAddByGH = askAddWithGH
)

const gitHubHost = "github.com"

var (
	keysAddedStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#02BF87"))
	keysFailedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
)

// addDeployKeysWithGH offers to add the key-file keys to a GitHub repo with the
// operator's own gh login, and returns the keys that still need adding by hand.
// Agent keys are always left to the operator: kubeaid-cli can't tell which one
// pushes, and it may already be on their account.
//
// It never fails: whenever gh isn't there, isn't logged in, the operator says
// no or gh refuses a key, that key is printed like before.
func addDeployKeysWithGH(ctx context.Context, w io.Writer, repoURL string, keys []newDeployKey) []newDeployKey {
	repoName, ok := gitHubRepoName(repoURL)
	if !ok {
		return keys
	}

	var fileKeys, rest []newDeployKey
	for _, key := range keys {
		if key.agent {
			rest = append(rest, key)
		} else {
			fileKeys = append(fileKeys, key)
		}
	}
	if len(fileKeys) == 0 || !ghReady(ctx) {
		return keys
	}

	// A re-run finds the keys it added last time: those are done, not refused.
	fileKeys, wrongAccess := skipKeysOnRepo(ctx, w, repoName, fileKeys)
	rest = append(wrongAccess, rest...)
	if len(fileKeys) == 0 {
		return rest
	}

	add, err := confirmAddByGH(repoName, fileKeys)
	if err != nil || !add {
		return append(fileKeys, rest...)
	}

	var notAdded []newDeployKey
	_, _ = fmt.Fprintln(w)
	for _, key := range fileKeys {
		if err := addDeployKeyWithGH(ctx, repoName, key); err != nil {
			_, _ = fmt.Fprintln(w, keysFailedStyle.Render(fmt.Sprintf("  ✗ %s wasn't added: %s", key.name, err)))
			notAdded = append(notAdded, key)
			continue
		}
		_, _ = fmt.Fprintln(w, keysAddedStyle.Render(fmt.Sprintf("  ✓ Added %s to %s, %s", key.name, repoName, accessText(key.write))))
	}
	return append(notAdded, rest...)
}

func accessText(write bool) string {
	if write {
		return "write access"
	}
	return "read-only"
}

// onRepoAccessText reads after "is on owner/repo".
func onRepoAccessText(write bool) string {
	if write {
		return "with write access"
	}
	return "read-only"
}

// skipKeysOnRepo drops the keys already on the repo with the right access, and
// returns apart the ones there with the wrong access: GitHub can't change that,
// so they have to be deleted and added again by hand. When the repo's keys
// can't be read, every key is offered as before.
func skipKeysOnRepo(ctx context.Context, w io.Writer, repoName string, keys []newDeployKey) (toAdd, wrongAccess []newDeployKey) {
	onRepo, err := repoDeployKeys(ctx, repoName)
	if err != nil {
		return keys, nil
	}

	var printed bool
	for _, key := range keys {
		write, found := onRepo[keyMaterial(key.authorizedKey)]
		if !found {
			toAdd = append(toAdd, key)
			continue
		}
		if !printed {
			_, _ = fmt.Fprintln(w)
			printed = true
		}
		if write == key.write {
			_, _ = fmt.Fprintln(w, keysAddedStyle.Render(
				fmt.Sprintf("  ✓ %s is already on %s, %s", key.name, repoName, accessText(write))))
			continue
		}
		_, _ = fmt.Fprintln(w, keysFailedStyle.Render(fmt.Sprintf(
			"  ✗ %s is on %s %s, but needs %s: delete it there and add it again",
			key.name, repoName, onRepoAccessText(write), accessText(key.write))))
		wrongAccess = append(wrongAccess, key)
	}
	return toAdd, wrongAccess
}

// repoDeployKeys maps each deploy key on the repo, as "type base64", to whether it can push.
func repoDeployKeys(ctx context.Context, repoName string) (map[string]bool, error) {
	out, err := runGH(ctx, "api", "--paginate", "repos/"+repoName+"/keys",
		"--jq", `.[] | "\(.read_only) \(.key)"`)
	if err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		readOnly, key, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		keys[keyMaterial(key)] = readOnly == "false"
	}
	return keys, nil
}

// keyMaterial is the "type base64" part of an authorized_keys line, without the comment.
func keyMaterial(authorizedKey string) string {
	fields := strings.Fields(authorizedKey)
	if len(fields) < 2 {
		return authorizedKey
	}
	return fields[0] + " " + fields[1]
}

// gitHubRepoName returns owner/repo when the repo is on github.com, the only
// host the deploy key commands are offered for.
func gitHubRepoName(repoURL string) (string, bool) {
	parsed, err := repourl.Parse(repoURL)
	if err != nil || parsed.Host != gitHubHost {
		return "", false
	}
	return parsed.Owner + "/" + parsed.Repository, true
}

// ghReady reports whether gh is installed and logged in to github.com.
func ghReady(ctx context.Context) bool {
	if _, err := ghLookPath("gh"); err != nil {
		return false
	}
	_, err := runGH(ctx, "auth", "status", "--hostname", gitHubHost)
	return err == nil
}

// addDeployKeyWithGH writes the public key to a temp file for gh, so it works
// for keys without a .pub file too.
func addDeployKeyWithGH(ctx context.Context, repoName string, key newDeployKey) error {
	dir, err := os.MkdirTemp("", "kubeaid-deploy-key-")
	if err != nil {
		return fmt.Errorf("creating a temp dir for the public key: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	pubFile := filepath.Join(dir, key.name+".pub")
	if err := os.WriteFile(pubFile, []byte(key.authorizedKey+"\n"), 0o600); err != nil {
		return fmt.Errorf("writing the public key: %w", err)
	}

	_, err = runGH(ctx, ghDeployKeyAddArgs(pubFile, repoName, key)...)
	return err
}

func ghDeployKeyAddArgs(pubFile, repoName string, key newDeployKey) []string {
	args := []string{"repo", "deploy-key", "add", pubFile, "--repo", repoName, "--title", key.name}
	if key.write {
		args = append(args, "--allow-write")
	}
	return args
}

// runGHCommand returns gh's last line of stderr as the error: gh prints the
// HTTP status first and GitHub's reason, like "key is already in use", last.
func runGHCommand(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", args...) //nolint:gosec // fixed binary, args built by kubeaid-cli
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if reason := lastLine(stderr.String()); reason != "" {
			return "", errors.New(reason)
		}
		return "", err
	}
	return stdout.String(), nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(s[strings.LastIndex(s, "\n")+1:])
}

func askAddWithGH(repoName string, keys []newDeployKey) (bool, error) {
	add := true
	err := ui.NewForm(huh.NewGroup(
		huh.NewConfirm().
			Title(addWithGHTitle(repoName, keys)).
			Description(addWithGHDescription(keys)).
			Affirmative("Yes").
			Negative(addWithGHNegative(keys)).
			Value(&add),
	)).Run()
	return add, err
}

func addWithGHDescription(keys []newDeployKey) string {
	access := "ArgoCD's key gets read-only access, the push key write access."
	if len(keys) == 1 {
		access = "It gets read-only access."
		if keys[0].write {
			access = "It gets write access."
		}
	}
	return "Uses your gh login, and kubeaid-cli stores nothing. " + access +
		"\nGitHub removes keys added with gh if gh's token is revoked."
}

func addWithGHNegative(keys []newDeployKey) string {
	if len(keys) == 1 {
		return "No, I'll add it myself"
	}
	return "No, I'll add them myself"
}

func addWithGHTitle(repoName string, keys []newDeployKey) string {
	if len(keys) == 1 {
		return fmt.Sprintf("Add %s to %s with gh?", keys[0].name, repoName)
	}
	return fmt.Sprintf("Add both keys to %s with gh?", repoName)
}
