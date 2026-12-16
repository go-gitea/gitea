// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"fmt"
	"testing"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/git/gitrepo"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testPullRequestMergeCheck(t *testing.T,
	targetFunc func(ctx context.Context, pr *issues_model.PullRequest) error,
	pr *issues_model.PullRequest,
	expectedStatus issues_model.PullRequestStatus,
	expectedConflictedFiles []string,
	expectedChangedProtectedFiles []string,
) {
	assert.NoError(t, pr.LoadIssue(t.Context()))
	assert.NoError(t, pr.LoadBaseRepo(t.Context()))
	assert.NoError(t, pr.LoadHeadRepo(t.Context()))
	pr.Status = issues_model.PullRequestStatusChecking
	pr.ConflictedFiles = []string{"unrelated-conflicted-file"}
	pr.ChangedProtectedFiles = []string{"unrelated-protected-file"}
	pr.MergeBase = ""
	pr.HeadCommitID = ""
	err := targetFunc(t.Context(), pr)
	require.NoError(t, err)
	assert.Equal(t, expectedStatus, pr.Status)
	assert.Equal(t, expectedConflictedFiles, pr.ConflictedFiles)
	assert.Equal(t, expectedChangedProtectedFiles, pr.ChangedProtectedFiles)
	assert.NotEmpty(t, pr.MergeBase)
	assert.NotEmpty(t, pr.HeadCommitID)
}

func TestPullRequestMergeable(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	t.Run("NoConflict-MergeTree", func(t *testing.T) {
		if !git.DefaultFeatures().SupportGitMergeTree {
			t.Skip("git version 2.40 is required to support merge-tree")
		}
		testPullRequestMergeCheck(t, checkPullRequestMergeableByMergeTree, pr, issues_model.PullRequestStatusMergeable, nil, nil)
		mergeRef := git.MergeRefNameFromPullIndex(pr.Index).String()
		mergeCommitID, err := git.GetFullCommitID(t.Context(), pr.BaseRepo, mergeRef)
		require.NoError(t, err)
		baseCommitID, err := git.GetFullCommitID(t.Context(), pr.BaseRepo, mergeRef+"^1")
		require.NoError(t, err)
		t.Setenv("GIT_COMMITTER_DATE", "2002-01-01T00:00:00Z")
		updatedCommitID, err := UpdateMergeRef(t.Context(), pr, baseCommitID, pr.HeadCommitID)
		require.NoError(t, err)
		assert.Equal(t, mergeCommitID, updatedCommitID)

		require.NoError(t, git.RemoveRef(t.Context(), pr.BaseRepo, mergeRef))
		pr.Issue.IsClosed = true
		testPullRequestMergeCheck(t, checkPullRequestMergeableByMergeTree, pr, issues_model.PullRequestStatusMergeable, nil, nil)
		assert.False(t, git.IsReferenceExist(t.Context(), pr.BaseRepo, mergeRef))
		pr.Issue.IsClosed = false
	})
	t.Run("NoConflict-TmpRepo", func(t *testing.T) {
		testPullRequestMergeCheck(t, checkPullRequestMergeableByTmpRepo, pr, issues_model.PullRequestStatusMergeable, nil, nil)
	})

	pr.BaseBranch, pr.HeadBranch = "test-merge-tree-conflict-base", "test-merge-tree-conflict-head"
	conflictFiles := createConflictBranches(t, pr.BaseRepo, pr.BaseBranch, pr.HeadBranch)
	t.Run("Conflict-MergeTree", func(t *testing.T) {
		if !git.DefaultFeatures().SupportGitMergeTree {
			t.Skip("git version 2.40 is required to support merge-tree")
		}
		testPullRequestMergeCheck(t, checkPullRequestMergeableByMergeTree, pr, issues_model.PullRequestStatusConflict, conflictFiles, nil)
	})
	t.Run("Conflict-TmpRepo", func(t *testing.T) {
		testPullRequestMergeCheck(t, checkPullRequestMergeableByTmpRepo, pr, issues_model.PullRequestStatusConflict, conflictFiles, nil)
	})

	pr.BaseBranch, pr.HeadBranch = "test-merge-tree-criss-cross-base", "test-merge-tree-criss-cross-head"
	createCrissCrossBranches(t, pr.BaseRepo, pr.BaseBranch, pr.HeadBranch)
	t.Run("CrissCross-MergeTree", func(t *testing.T) {
		testPullRequestMergeCheck(t, checkPullRequestMergeableByMergeTree, pr, issues_model.PullRequestStatusMergeable, nil, nil)
	})

	pr.BaseBranch, pr.HeadBranch = "test-merge-tree-empty-base", "test-merge-tree-empty-head"
	createEmptyBranches(t, pr.BaseRepo, pr.BaseBranch, pr.HeadBranch)
	t.Run("Empty-MergeTree", func(t *testing.T) {
		if !git.DefaultFeatures().SupportGitMergeTree {
			t.Skip("git version 2.40 is required to support merge-tree")
		}
		testPullRequestMergeCheck(t, checkPullRequestMergeableByMergeTree, pr, issues_model.PullRequestStatusEmpty, nil, nil)
	})
	t.Run("Empty-TmpRepo", func(t *testing.T) {
		testPullRequestMergeCheck(t, checkPullRequestMergeableByTmpRepo, pr, issues_model.PullRequestStatusEmpty, nil, nil)
	})
}

func createConflictBranches(t *testing.T, repo gitrepo.RepositoryFacade, baseBranch, headBranch string) []string {
	conflictFile := "conflict.txt"
	stdin := fmt.Sprintf(
		`reset refs/heads/%[1]s
from refs/heads/master

commit refs/heads/%[1]s
mark :1
committer Test <test@example.com> 0 +0000
data 17
add conflict file
M 100644 inline %[3]s
data 4
base

commit refs/heads/%[1]s
mark :2
committer Test <test@example.com> 0 +0000
data 11
base change
from :1
M 100644 inline %[3]s
data 11
base change

reset refs/heads/%[2]s
from :1

commit refs/heads/%[2]s
mark :3
committer Test <test@example.com> 0 +0000
data 11
head change
from :1
M 100644 inline %[3]s
data 11
head change
`, baseBranch, headBranch, conflictFile)
	err := gitcmd.NewCommand("fast-import").WithRepo(repo).WithStdinBytes([]byte(stdin)).RunWithStderr(t.Context())
	require.NoError(t, err)
	return []string{conflictFile}
}

func createEmptyBranches(t *testing.T, repo gitrepo.RepositoryFacade, baseBranch, headBranch string) {
	emptyFile := "empty.txt"
	stdin := fmt.Sprintf(`reset refs/heads/%[1]s
from refs/heads/master

commit refs/heads/%[1]s
mark :1
committer Test <test@example.com> 0 +0000
data 14
add empty file
M 100644 inline %[3]s
data 4
base

reset refs/heads/%[2]s
from :1

commit refs/heads/%[2]s
mark :2
committer Test <test@example.com> 0 +0000
data 17
change empty file
from :1
M 100644 inline %[3]s
data 6
change

commit refs/heads/%[2]s
mark :3
committer Test <test@example.com> 0 +0000
data 17
revert empty file
from :2
M 100644 inline %[3]s
data 4
base
`, baseBranch, headBranch, emptyFile)
	err := gitcmd.NewCommand("fast-import").WithRepo(repo).WithStdinBytes([]byte(stdin)).RunWithStderr(t.Context())
	require.NoError(t, err)
}

// createCrissCrossBranches creates branches with two merge bases, each of them alone reports a conflict
func createCrissCrossBranches(t *testing.T, repo gitrepo.RepositoryFacade, baseBranch, headBranch string) {
	stdin := fmt.Sprintf(`reset refs/heads/%[1]s
from refs/heads/master

commit refs/heads/%[1]s
mark :1
committer Test <test@example.com> 0 +0000
data 4
root
M 100644 inline cross-a.txt
data 2
x
M 100644 inline cross-b.txt
data 2
x

commit refs/heads/%[1]s
mark :2
committer Test <test@example.com> 0 +0000
data 7
base a
from :1
M 100644 inline cross-a.txt
data 2
y

reset refs/heads/%[2]s
from :1

commit refs/heads/%[2]s
mark :3
committer Test <test@example.com> 0 +0000
data 7
head b
from :1
M 100644 inline cross-b.txt
data 2
y

commit refs/heads/%[1]s
mark :4
committer Test <test@example.com> 0 +0000
data 11
merge head
from :2
merge :3
M 100644 inline cross-b.txt
data 2
y

commit refs/heads/%[2]s
mark :5
committer Test <test@example.com> 0 +0000
data 11
merge base
from :3
merge :2
M 100644 inline cross-a.txt
data 2
y

commit refs/heads/%[1]s
committer Test <test@example.com> 0 +0000
data 7
base z
from :4
M 100644 inline cross-a.txt
data 2
z

commit refs/heads/%[2]s
committer Test <test@example.com> 0 +0000
data 7
head z
from :5
M 100644 inline cross-b.txt
data 2
z
`, baseBranch, headBranch)
	err := gitcmd.NewCommand("fast-import").WithRepo(repo).WithStdinBytes([]byte(stdin)).RunWithStderr(t.Context())
	require.NoError(t, err)
}
