// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"context"
	"fmt"
	"io"

	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"

	"github.com/Obmondo/kubeaid-cli/pkg/utils/forge"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
)

// deployKeyForge is the part of a forge CLI the deploy key step uses.
type deployKeyForge interface {
	CLI() string
	ForgeName() string
	RepoName() string
	DeployKeys(ctx context.Context) (map[string]bool, error)
	AddDeployKey(ctx context.Context, title, authorizedKey string, write bool) error
}

// Swapped in tests, so they don't depend on this machine's CLIs or ask on a TTY.
var (
	detectForge = func(ctx context.Context, repoURL string) deployKeyForge {
		if client := forge.Detect(ctx, repoURL); client != nil {
			return client
		}
		return nil
	}
	confirmAddWithCLI = askAddWithCLI
)

var (
	keysAddedStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#02BF87"))
	keysFailedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
)

// addDeployKeysWithCLI offers to add the key-file keys to the repo with the
// operator's own gh, glab or tea login, and returns the keys that still need
// adding by hand. Agent keys are always left to the operator: kubeaid-cli can't
// tell which one pushes, and it may already be on their account.
//
// It never fails: whenever no CLI is logged in to the repo's host, the operator
// says no or the forge refuses a key, that key is printed like before.
func addDeployKeysWithCLI(ctx context.Context, w io.Writer, repoURL string, keys []newDeployKey) []newDeployKey {
	var fileKeys, rest []newDeployKey
	for _, key := range keys {
		if key.agent {
			rest = append(rest, key)
		} else {
			fileKeys = append(fileKeys, key)
		}
	}
	if len(fileKeys) == 0 {
		return keys
	}
	cli := detectForge(ctx, repoURL)
	if cli == nil {
		return keys
	}

	// A re-run finds the keys it added last time: those are done, not refused.
	fileKeys, wrongAccess := skipKeysOnRepo(ctx, w, cli, fileKeys)
	rest = append(wrongAccess, rest...)
	if len(fileKeys) == 0 {
		return rest
	}

	add, err := confirmAddWithCLI(cli, fileKeys)
	if err != nil || !add {
		return append(fileKeys, rest...)
	}

	var notAdded []newDeployKey
	_, _ = fmt.Fprintln(w)
	for _, key := range fileKeys {
		if err := cli.AddDeployKey(ctx, key.name, key.authorizedKey, key.write); err != nil {
			_, _ = fmt.Fprintln(w, keysFailedStyle.Render(fmt.Sprintf("  ✗ %s wasn't added: %s", key.name, err)))
			notAdded = append(notAdded, key)
			continue
		}
		_, _ = fmt.Fprintln(w, keysAddedStyle.Render(
			fmt.Sprintf("  ✓ Added %s to %s, %s", key.name, cli.RepoName(), accessText(key.write))))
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
// returns apart the ones there with the wrong access: they have to be deleted
// and added again by hand. When the repo's keys can't be read, every key is
// offered as before.
func skipKeysOnRepo(ctx context.Context, w io.Writer, cli deployKeyForge, keys []newDeployKey) (toAdd, wrongAccess []newDeployKey) {
	onRepo, err := cli.DeployKeys(ctx)
	if err != nil {
		return keys, nil
	}

	var printed bool
	for _, key := range keys {
		write, found := onRepo[forge.KeyMaterial(key.authorizedKey)]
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
				fmt.Sprintf("  ✓ %s is already on %s, %s", key.name, cli.RepoName(), accessText(write))))
			continue
		}
		_, _ = fmt.Fprintln(w, keysFailedStyle.Render(fmt.Sprintf(
			"  ✗ %s is on %s %s, but needs %s: delete it there and add it again",
			key.name, cli.RepoName(), onRepoAccessText(write), accessText(key.write))))
		wrongAccess = append(wrongAccess, key)
	}
	return toAdd, wrongAccess
}

// askAddWithCLI defaults to No: a key added with the CLI hangs off the operator's
// own login, and ArgoCD's key has to outlive it.
func askAddWithCLI(cli deployKeyForge, keys []newDeployKey) (bool, error) {
	add := false
	err := ui.NewForm(huh.NewGroup(
		huh.NewConfirm().
			Title(addWithCLITitle(cli, keys)).
			Description(addWithCLIDescription(cli, keys)).
			Affirmative("Yes").
			Negative(addWithCLINegative(keys)).
			Value(&add),
	)).Run()
	return add, err
}

func addWithCLIDescription(cli deployKeyForge, keys []newDeployKey) string {
	access := "ArgoCD's key gets read-only access, the push key write access."
	if len(keys) == 1 {
		access = "It gets read-only access."
		if keys[0].write {
			access = "It gets write access."
		}
	}
	description := "Uses your " + cli.CLI() + " login, and kubeaid-cli stores nothing. " + access
	if cli.ForgeName() == "GitHub" {
		description += "\nGitHub removes keys added with gh if gh's token is revoked."
	}
	return description
}

func addWithCLINegative(keys []newDeployKey) string {
	if len(keys) == 1 {
		return "No, I'll add it myself"
	}
	return "No, I'll add them myself"
}

func addWithCLITitle(cli deployKeyForge, keys []newDeployKey) string {
	if len(keys) == 1 {
		return fmt.Sprintf("Add %s to %s with %s?", keys[0].name, cli.RepoName(), cli.CLI())
	}
	return fmt.Sprintf("Add both keys to %s with %s?", cli.RepoName(), cli.CLI())
}
