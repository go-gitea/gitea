// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package files

import (
	"os"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"

	"github.com/stretchr/testify/require"
)

func TestGitPatchPrepare(t *testing.T) {
	unittest.PrepareTestEnv(t)
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	gitRepo, err := git.OpenRepository(t.Context(), repo1.CodeStorageRepo())
	require.NoError(t, err)
	defer gitRepo.Close()

	opts := &ApplyDiffPatchOptions{}
	tmpRepo, err := gitPatchPrepare(t.Context(), repo1, gitRepo, user2, opts)
	require.NoError(t, err)
	defer tmpRepo.Close()
	// Temporary repository for patch should not be a bare repo because "--index" argument is used in some cases:
	// * repo files might be written into current working tree when "applying the patch" then overwrite bare repo's git dir internal files.
	// * see also "FIXME: GIT-DIR-ARGUMENT"
	// While it is also questionable whether "--index" argument should really be used, need to figure out in the future.
	entries, err := os.ReadDir(tmpRepo.basePath)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, ".git", entries[0].Name())

	const staleCommitID = "1111111111111111111111111111111111111111"
	_, err = gitPatchPrepare(t.Context(), repo1, gitRepo, user2, &ApplyDiffPatchOptions{LastCommitID: staleCommitID})
	require.Equal(t, ErrCommitIDDoesNotMatch{GivenCommitID: staleCommitID, CurrentCommitID: "65f1bf27bc3bf70f64657658635e66094edbcb4d"}, err)
}
