// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	api "gitea.dev/modules/structs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGitPushWhileRepositoryIsRenamed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows can't rename a repository directory that git has open")
	}
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		ctx := NewAPITestContext(t, "user2", "push-rename", auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteUser)
		doAPICreateRepository(ctx, false)(t)
		withKeyFile(t, "push-rename", func(keyFile string) {
			doAPICreateUserKey(ctx, "push-rename", keyFile)(t)
			clone, sync := t.TempDir(), t.TempDir()
			doGitClone(clone, createSSHUrl("user2/push-rename.git", u))(t)
			doGitCheckoutWriteFileCommit(localGitAddCommitOptions{LocalRepoPath: clone, CheckoutBranch: "master", TreeFilePath: "pushed", TreeFileContent: "pushed"})(t)

			// git runs this hook when it is connected, the server has already opened the repository then
			connected, resume := filepath.Join(sync, "connected"), filepath.Join(sync, "resume")
			hook := "#!/bin/sh\ntouch '" + connected + "'\nwhile [ ! -e '" + resume + "' ]; do sleep 0.1; done\n"
			require.NoError(t, os.WriteFile(filepath.Join(clone, ".git/hooks/pre-push"), []byte(hook), 0o755))
			pushed := make(chan error, 1)
			go func() {
				_, _, err := gitcmd.NewCommand("push", "origin", "master").WithDir(clone).RunStdString(t.Context())
				pushed <- err
			}()
			require.Eventually(t, func() bool { _, err := os.Stat(connected); return err == nil }, 30*time.Second, 50*time.Millisecond)

			newName := "push-renamed"
			doAPIEditRepository(ctx, &api.EditRepoOption{Name: &newName})(t)
			doAPICreateRepository(ctx, true)(t) // takes the old name
			renamed := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerName: "user2", Name: newName})
			before, err := git.GetBranchCommitID(t.Context(), renamed, "master")
			require.NoError(t, err)

			require.NoError(t, os.WriteFile(resume, nil, 0o644))
			assert.ErrorContains(t, <-pushed, "was renamed, transferred or replaced during the push")
			after, err := git.GetBranchCommitID(t.Context(), renamed, "master")
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	})
}
