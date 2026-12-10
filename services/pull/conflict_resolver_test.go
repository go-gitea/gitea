// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"fmt"
	"strings"
	"testing"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHasConflictMarkers(t *testing.T) {
	assert.True(t, HasConflictMarkers("a\n<<<<<<< head\nb\n=======\nc\n>>>>>>> base\nd\n"))
	assert.True(t, HasConflictMarkers("<<<<<<<\r\n"))
	assert.False(t, HasConflictMarkers("Title\n=======\ntext <<<<<<< inline\n<<<<<<<<< too long\n"))
}

// setupConflictPR creates "base" and "head" branches from a common ancestor, they conflict in "conflict.txt" and "run.sh",
// the base branch also adds "other.txt" which doesn't conflict.
func setupConflictPR(t *testing.T) *issues_model.PullRequest {
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	require.NoError(t, pr.LoadBaseRepo(t.Context()))
	require.NoError(t, pr.LoadHeadRepo(t.Context()))

	type file struct{ mode, path, content string }
	var sb strings.Builder
	commit := func(ref, parent, msg string, files ...file) {
		fmt.Fprintf(&sb, "commit refs/heads/%s\ncommitter Test <test@example.com> 0 +0000\ndata %d\n%s\n", ref, len(msg), msg)
		if parent != "" {
			fmt.Fprintf(&sb, "from %s\n", parent)
		}
		for _, f := range files {
			fmt.Fprintf(&sb, "M %s inline %s\ndata %d\n%s\n", f.mode, f.path, len(f.content), f.content)
		}
	}
	commit("test-conflict-ancestor", "refs/heads/master", "ancestor",
		file{"100644", "conflict.txt", "ancestor\n"}, file{"100755", "run.sh", "echo ancestor\n"})
	commit("test-conflict-base", "refs/heads/test-conflict-ancestor", "base",
		file{"100644", "conflict.txt", "base version\n"}, file{"100755", "run.sh", "echo base\n"}, file{"100644", "other.txt", "from base\n"})
	commit("test-conflict-head", "refs/heads/test-conflict-ancestor", "head",
		file{"100644", "conflict.txt", "head version\n"}, file{"100755", "run.sh", "echo head\n"})
	require.NoError(t, gitcmd.NewCommand("fast-import", "--quiet").WithRepo(pr.BaseRepo).
		WithStdinBytes([]byte(sb.String())).RunWithStderr(t.Context()))

	pr.BaseBranch, pr.HeadBranch = "test-conflict-base", "test-conflict-head"
	pr.HeadRepoID, pr.HeadRepo = pr.BaseRepoID, pr.BaseRepo
	return pr
}

func TestConflictResolver(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	pr := setupConflictPR(t)
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	conflicts, err := GetConflictedFiles(t.Context(), pr)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"conflict.txt", "run.sh"}, conflicts.Files)

	t.Run("FileContent", func(t *testing.T) {
		content, err := GetConflictedFileContent(t.Context(), pr, "conflict.txt")
		require.NoError(t, err)
		assert.Equal(t, "<<<<<<< test-conflict-head\nhead version\n=======\nbase version\n>>>>>>> test-conflict-base\n", content)

		_, err = GetConflictedFileContent(t.Context(), pr, "other.txt")
		assert.ErrorIs(t, err, util.ErrNotExist)
	})

	resolution := func(files map[string]string) *ConflictResolution {
		return &ConflictResolution{HeadCommitID: conflicts.HeadCommitID, BaseCommitID: conflicts.BaseCommitID, Files: files}
	}
	resolved := map[string]string{"conflict.txt": "resolved\n", "run.sh": "echo resolved\n"}

	t.Run("Rejected", func(t *testing.T) {
		assert.ErrorIs(t, ResolveConflicts(pr, doer, resolution(map[string]string{"conflict.txt": "resolved\n"})), ErrConflictResolutionOutdated)
		assert.ErrorIs(t, ResolveConflicts(pr, doer, resolution(map[string]string{"conflict.txt": "resolved\n", "run.sh": "echo resolved\n", "other.txt": "x"})), ErrConflictResolutionOutdated)
		assert.ErrorIs(t, ResolveConflicts(pr, doer, resolution(map[string]string{"conflict.txt": "resolved\n", "run.sh": "<<<<<<< head\n"})), ErrConflictMarkersRemain)

		outdated := resolution(resolved)
		outdated.BaseCommitID = conflicts.HeadCommitID
		assert.ErrorIs(t, ResolveConflicts(pr, doer, outdated), ErrConflictResolutionOutdated)
		outdated = resolution(resolved)
		outdated.HeadCommitID = conflicts.BaseCommitID
		assert.ErrorIs(t, ResolveConflicts(pr, doer, outdated), ErrConflictResolutionOutdated)
	})
}
