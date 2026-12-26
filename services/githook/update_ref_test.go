// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package githook

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	git_model "gitea.dev/models/git"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/git/gitrepo"
	repo_module "gitea.dev/modules/repository"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateRefWithHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the custom hooks are shell scripts")
	}
	unittest.PrepareTestEnv(t)
	require.NoError(t, repo_service.Init(t.Context())) // post-receive queues the push updates
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

	run := func(cmd *gitcmd.Command) string {
		stdout, _, err := cmd.WithRepo(repo).RunStdString(ctx)
		require.NoError(t, err)
		return strings.TrimSpace(stdout)
	}
	branchCommitID := func() string {
		return run(gitcmd.NewCommand("rev-parse", "refs/heads/master"))
	}
	newCommit := func(parentID string) string {
		return run(gitcmd.NewCommand("commit-tree", "-m", "update ref test").AddDynamicArguments(parentID+"^{tree}").AddOptionValues("-p", parentID))
	}
	updateMaster := func(doer *user_model.User, oldCommitID, newCommitID string) error {
		return UpdateRefWithHooks(ctx, &repo_module.UpdateRefOptions{
			Repo:    repo,
			Doer:    doer,
			Env:     repo_module.PushingEnvironment(doer, repo),
			Updates: []repo_module.RefUpdate{{RefName: git.RefNameFromBranch("master"), OldCommitID: oldCommitID, NewCommitID: newCommitID}},
		})
	}
	writeHook := func(hookName, script string) {
		hookPath := filepath.Join(gitrepo.RepoLocalPath(repo), "hooks", hookName+".d", "test")
		require.NoError(t, os.WriteFile(hookPath, []byte("#!/bin/sh\n"+script), 0o755))
		t.Cleanup(func() { _ = os.Remove(hookPath) })
	}

	t.Run("Update", func(t *testing.T) {
		received := filepath.Join(t.TempDir(), "received")
		writeHook("post-receive", `cat > "`+received+`"; echo "$HOME" > "`+received+`.home"`)
		oldCommitID := branchCommitID()
		newCommitID := newCommit(oldCommitID)
		require.NoError(t, updateMaster(owner, oldCommitID, newCommitID))
		assert.Equal(t, newCommitID, branchCommitID())

		branch, err := git_model.GetBranchExisting(ctx, repo.ID, "master")
		require.NoError(t, err)
		assert.Equal(t, newCommitID, branch.CommitID)
		stdin, err := os.ReadFile(received)
		require.NoError(t, err)
		assert.Equal(t, oldCommitID+" "+newCommitID+" refs/heads/master\n", string(stdin))
		home, err := os.ReadFile(received + ".home")
		require.NoError(t, err)
		assert.Equal(t, gitcmd.HomeDir()+"\n", string(home))
		assert.Equal(t, owner.NewGitSig().Name+": push", run(gitcmd.NewCommand("log", "-g", "-1", "--format=%gn: %gs", "refs/heads/master")))
	})

	t.Run("OutOfDate", func(t *testing.T) {
		currentCommitID := branchCommitID()
		staleCommitID := run(gitcmd.NewCommand("rev-parse").AddDynamicArguments(currentCommitID + "~1"))
		err := updateMaster(owner, staleCommitID, newCommit(staleCommitID))
		assert.ErrorAs(t, err, new(*git.ErrPushOutOfDate))
		assert.Equal(t, currentCommitID, branchCommitID())
	})

	t.Run("RejectedByGitea", func(t *testing.T) {
		reader := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
		oldCommitID := branchCommitID()
		err := updateMaster(reader, oldCommitID, newCommit(oldCommitID))
		var errRejected *git.ErrPushRejected
		require.ErrorAs(t, err, &errRejected)
		assert.Equal(t, "User permission denied for writing.", errRejected.Message)
		assert.Equal(t, oldCommitID, branchCommitID())
	})

	t.Run("RejectedByCustomHook", func(t *testing.T) {
		writeHook("update", `echo "custom hook refused $1"; echo "error: see the policy" >&2; exit 1`)
		oldCommitID := branchCommitID()
		err := updateMaster(owner, oldCommitID, newCommit(oldCommitID))
		var errRejected *git.ErrPushRejected
		require.ErrorAs(t, err, &errRejected)
		assert.Equal(t, "custom hook refused refs/heads/master\nsee the policy", errRejected.Message)
		assert.Equal(t, oldCommitID, branchCommitID())
	})
}
