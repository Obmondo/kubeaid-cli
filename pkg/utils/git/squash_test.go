// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package git

import (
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

// squashRepo is a repo whose main has a base commit, and a feature commit on
// top that changes a.yaml, adds b.yaml and deletes old.yaml.
type squashRepo struct {
	t       *testing.T
	repo    *goGit.Repository
	dir     string
	base    plumbing.Hash
	feature plumbing.Hash
}

func newSquashRepo(t *testing.T) *squashRepo {
	t.Helper()
	dir := t.TempDir()
	repo, err := goGit.PlainInit(dir, false)
	require.NoError(t, err)
	r := &squashRepo{t: t, repo: repo, dir: dir}

	r.write("a.yaml", "a: 1\n")
	r.write("old.yaml", "old: true\n")
	r.base = r.commit("base")

	r.write("a.yaml", "a: 2\n")
	r.write("b.yaml", "b: 1\n")
	r.remove("old.yaml")
	r.feature = r.commit("feature")
	return r
}

func (r *squashRepo) write(name, content string) {
	require.NoError(r.t, os.WriteFile(filepath.Join(r.dir, name), []byte(content), 0o600))
}

func (r *squashRepo) remove(name string) {
	require.NoError(r.t, os.Remove(filepath.Join(r.dir, name)))
}

func (r *squashRepo) commit(message string) plumbing.Hash {
	worktree, err := r.repo.Worktree()
	require.NoError(r.t, err)
	require.NoError(r.t, worktree.AddWithOptions(&goGit.AddOptions{All: true}))
	hash, err := worktree.Commit(message, &goGit.CommitOptions{
		Author: &object.Signature{Name: "test", Email: "test@example.com", When: time.Now()},
	})
	require.NoError(r.t, err)
	return hash
}

// resetTo moves the worktree back to hash, like checking out main before the merge.
func (r *squashRepo) resetTo(hash plumbing.Hash) {
	worktree, err := r.repo.Worktree()
	require.NoError(r.t, err)
	require.NoError(r.t, worktree.Reset(&goGit.ResetOptions{Commit: hash, Mode: goGit.HardReset}))
}

func TestIsCommitContentOnBranch(t *testing.T) {
	t.Run("squash merge: same files, new commit", func(t *testing.T) {
		r := newSquashRepo(t)
		r.resetTo(r.base)
		r.write("a.yaml", "a: 2\n")
		r.write("b.yaml", "b: 1\n")
		r.remove("old.yaml")
		squashed := r.commit("squashed")

		merged, err := isCommitContentOnBranch(r.repo, r.feature, squashed)
		require.NoError(t, err)
		assert.True(t, merged)
		assert.False(t, isCommitPresentInBranch(r.repo, r.feature, squashed), "the commit itself isn't on main")
	})

	t.Run("rebase merge on top of someone else's change", func(t *testing.T) {
		r := newSquashRepo(t)
		r.resetTo(r.base)
		r.write("other.yaml", "other: 1\n")
		r.commit("someone else")
		r.write("a.yaml", "a: 2\n")
		r.write("b.yaml", "b: 1\n")
		r.remove("old.yaml")
		rebased := r.commit("rebased")

		merged, err := isCommitContentOnBranch(r.repo, r.feature, rebased)
		require.NoError(t, err)
		assert.True(t, merged)
	})

	t.Run("not merged yet", func(t *testing.T) {
		r := newSquashRepo(t)
		merged, err := isCommitContentOnBranch(r.repo, r.feature, r.base)
		require.NoError(t, err)
		assert.False(t, merged)
	})

	t.Run("deleted file still there", func(t *testing.T) {
		r := newSquashRepo(t)
		r.resetTo(r.base)
		r.write("a.yaml", "a: 2\n")
		r.write("b.yaml", "b: 1\n")
		partial := r.commit("partial")

		merged, err := isCommitContentOnBranch(r.repo, r.feature, partial)
		require.NoError(t, err)
		assert.False(t, merged)
	})

	t.Run("a root commit can't be matched", func(t *testing.T) {
		r := newSquashRepo(t)
		merged, err := isCommitContentOnBranch(r.repo, r.base, r.feature)
		require.NoError(t, err)
		assert.False(t, merged)
	})
}
