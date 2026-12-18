// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	goGit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIsGPGSigningError pins the contract between gpgAgentSigner.Sign
// (which wraps its failures with the "gpg signing failed" prefix) and
// commitWithGPGRetry's gate. A typo on either side would silently
// disable the interactive YubiKey-retry prompt; this test fails loudly
// instead.
func TestIsGPGSigningError(t *testing.T) {
	testCases := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "nil",
			err:  nil,
			want: false,
		},
		{
			name: "card error from yubikey",
			err: fmt.Errorf(
				"gpg signing failed: exit status 2 (gpg stderr: gpg: signing failed: Card error)",
			),
			want: true,
		},
		{
			name: "wrapped gpg signer error",
			err: fmt.Errorf("commit: %w",
				errors.New("gpg signing failed: exit status 2 (gpg stderr: gpg: signing failed: No pinentry)")),
			want: true,
		},
		{
			name: "unrelated commit failure",
			err:  errors.New("worktree: dirty index"),
			want: false,
		},
		{
			name: "ssh push failure should not match",
			err:  errors.New("ssh: handshake failed: agent refused operation"),
			want: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isGPGSigningError(tc.err))
		})
	}
}

// TestIsCommitMergedIntoBranch lands the CLI's commit on the default branch the ways forges do.
// Squash and rebase merges write a new commit, so only the content check can find them.
func TestIsCommitMergedIntoBranch(t *testing.T) {
	const (
		valuesPath = "k8s/demo-cluster/argocd-apps/values-demo.yaml"
		legacyPath = "k8s/demo-cluster/argocd-apps/values-legacy.yaml"
		docsPath   = "docs/demo.md"
		prMessage  = "(cluster/demo-cluster) : created / updated KubeAid config files"
	)

	// Empty content deletes the file.
	updateValues := map[string]string{valuesPath: "replicas: 2\n"}
	deleteLegacy := map[string]string{legacyPath: ""}

	// mergedFiles is what lands on the default branch, nil when the PR isn't merged. mergeCommit
	// makes the PR commit the second parent of that commit.
	testCases := []struct {
		name         string
		prFiles      map[string]string
		mergedFiles  map[string]string
		mergeMessage string
		mergeCommit  bool
		wantMerged   bool
	}{
		{
			name:         "merge commit",
			prFiles:      updateValues,
			mergedFiles:  updateValues,
			mergeMessage: "Merge pull request #1",
			mergeCommit:  true,
			wantMerged:   true,
		},
		{
			name:         "squash merge",
			prFiles:      updateValues,
			mergedFiles:  updateValues,
			mergeMessage: "Update demo-cluster (#1)",
			wantMerged:   true,
		},
		{
			name:         "rebase merge",
			prFiles:      updateValues,
			mergedFiles:  updateValues,
			mergeMessage: prMessage,
			wantMerged:   true,
		},
		{
			name:       "not merged",
			prFiles:    updateValues,
			wantMerged: false,
		},
		{
			name:         "deleted file is gone from the default branch",
			prFiles:      deleteLegacy,
			mergedFiles:  deleteLegacy,
			mergeMessage: "Remove legacy values (#2)",
			wantMerged:   true,
		},
		{
			name:       "deleted file is still on the default branch",
			prFiles:    deleteLegacy,
			wantMerged: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newTestRepo(t)
			workTree, err := repo.Worktree()
			require.NoError(t, err)

			commitFiles(t, workTree, "Add demo-cluster", map[string]string{
				valuesPath: "replicas: 1\n",
				legacyPath: "enabled: true\n",
				docsPath:   "demo\n",
			})

			err = workTree.Checkout(&goGit.CheckoutOptions{
				Branch: plumbing.NewBranchReferenceName("kubeaid-demo-cluster"),
				Create: true,
			})
			require.NoError(t, err)
			prCommit := commitFiles(t, workTree, prMessage, tc.prFiles)

			// The default branch moves on while the PR is open, so a squash or rebase merge gets
			// a different parent from the PR commit.
			require.NoError(t, workTree.Checkout(&goGit.CheckoutOptions{Branch: plumbing.Master}))
			head := commitFiles(t, workTree, "Update docs", map[string]string{docsPath: "demo\nmore\n"})

			if tc.mergedFiles != nil {
				var parents []plumbing.Hash
				if tc.mergeCommit {
					parents = []plumbing.Hash{head, prCommit}
				}
				head = commitFiles(t, workTree, tc.mergeMessage, tc.mergedFiles, parents...)
			}

			merged, err := isCommitMergedIntoBranch(repo, prCommit, head)
			require.NoError(t, err)
			assert.Equal(t, tc.wantMerged, merged)
		})
	}
}

// TestIsCommitMergedIntoBranchRootCommit checks that a commit without a parent counts every file
// it holds as a change, instead of failing.
func TestIsCommitMergedIntoBranchRootCommit(t *testing.T) {
	repo := newTestRepo(t)
	workTree, err := repo.Worktree()
	require.NoError(t, err)

	rootCommit := commitFiles(t, workTree, "Add demo-cluster", map[string]string{
		"k8s/demo-cluster/argocd-apps/values-demo.yaml": "replicas: 1\n",
	})

	// HEAD on a branch that doesn't exist yet makes the next commit a second root, with the same
	// files but none of rootCommit's history.
	err = repo.Storer.SetReference(
		plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName("squashed")),
	)
	require.NoError(t, err)
	squashed := commitFiles(t, workTree, "Squashed demo-cluster", nil)

	merged, err := isCommitMergedIntoBranch(repo, rootCommit, squashed)
	require.NoError(t, err)
	assert.True(t, merged)
}

// commitFiles writes each file, removing it when its content is empty, and commits on top of
// parents, or of HEAD when none are given.
func commitFiles(t *testing.T,
	workTree *goGit.Worktree,
	message string,
	files map[string]string,
	parents ...plumbing.Hash,
) plumbing.Hash {
	t.Helper()

	for path, content := range files {
		if content == "" {
			_, err := workTree.Remove(path)
			require.NoError(t, err)

			continue
		}

		fullPath := filepath.Join(workTree.Filesystem.Root(), path)
		require.NoError(t, os.MkdirAll(filepath.Dir(fullPath), 0o750))
		require.NoError(t, os.WriteFile(fullPath, []byte(content), 0o600))

		_, err := workTree.Add(path)
		require.NoError(t, err)
	}

	hash, err := workTree.Commit(message, &goGit.CommitOptions{
		Author: &object.Signature{
			Name:  "Demo Operator",
			Email: "operator@example.com",
			When:  time.Now(),
		},
		Parents: parents,
	})
	require.NoError(t, err)

	return hash
}
