// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package agit

import (
	"os"
	"strings"
	"testing"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"
	pull_service "gitea.dev/services/pull"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func TestParseAgitPushOptionValue(t *testing.T) {
	assert.Equal(t, "a", parseAgitPushOptionValue("a"))
	assert.Equal(t, "a", parseAgitPushOptionValue("{base64}YQ=="))
	assert.Equal(t, "{base64}invalid value", parseAgitPushOptionValue("{base64}invalid value"))
}

func TestGetAgitBranchInfo(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	for _, tc := range []struct {
		branch  string
		topic   string
		missing bool
	}{
		{"non-exist-basebranch", "", true},
		{"master", "", false},
		{"master/topicbranch", "topicbranch", false},
		{"master/", "", false},
		{"/", "", true},
		{"//", "", true},
		{"master/topicbranch/", "topicbranch/", false},
		{"master/topicbranch/1", "topicbranch/1", false},
	} {
		baseBranch, currentTopicBranch, err := GetAgitBranchInfo(t.Context(), 1, tc.branch)
		if tc.missing {
			assert.ErrorIs(t, err, util.ErrNotExist)
		} else {
			assert.NoError(t, err)
			assert.Equal(t, "master", baseBranch)
			if tc.topic == "" {
				assert.Empty(t, currentTopicBranch)
			} else {
				assert.Equal(t, tc.topic, currentTopicBranch)
			}
		}
	}
}

func TestAgitUpdatePermission(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	pr.Flow, pr.HeadBranch = issues_model.PullRequestFlowAGit, "user2/topic"
	require.NoError(t, pr.UpdateCols(t.Context(), "flow", "head_branch"))

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: pr.BaseRepoID})
	opts := &ProcReceiveOptions{
		OldCommitIDs: []string{""},
		NewCommitIDs: []string{"65f1bf27bc3bf70f64657658635e66094edbcb4d"},
		RefFullNames: []git.RefName{"refs/for/master/topic"},
		Doer:         unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}),
	}
	gitRepo, err := git.OpenRepository(t.Context(), repo)
	require.NoError(t, err)
	defer gitRepo.Close()
	results, err := ProcReceive(t.Context(), repo, gitRepo, access_model.Permission{}, opts)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "topic-branch is used by a pull request of another user", results[0].Err)

	require.NoError(t, UserNameChanged(t.Context(), unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1}), "newname"))
	assert.Equal(t, pr.HeadBranch, unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pr.ID}).HeadBranch)
}

func TestAgitUpdateReviews(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&pull_service.AddPullRequestToCheckQueue, func(int64) {})()
	ctx := t.Context()
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: pr.BaseRepoID})
	poster := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	pr.Flow, pr.HeadBranch = issues_model.PullRequestFlowAGit, poster.LowerName+"/topic"
	require.NoError(t, pr.UpdateCols(ctx, "flow", "head_branch"))
	require.NoError(t, db.Insert(ctx, &git_model.ProtectedBranch{RepoID: repo.ID, RuleName: "master", DismissStaleApprovals: true}))
	gitRepo, err := git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer gitRepo.Close()

	headCommitID := func() string {
		commitID, err := git.GetFullCommitID(ctx, repo, pr.GetGitHeadRefName())
		require.NoError(t, err)
		return commitID
	}
	defer func(commitID string) {
		require.NoError(t, git.UpdateRef(ctx, repo, pr.GetGitHeadRefName(), commitID))
	}(headCommitID())
	commitTree := func(treeish string) string {
		commitID, _, err := gitcmd.NewCommand("commit-tree", "-m", "test").AddOptionValues("-p", headCommitID()).AddDynamicArguments(treeish + "^{tree}").
			WithRepo(repo).WithEnv(append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")).RunStdString(ctx)
		require.NoError(t, err)
		return strings.TrimSpace(commitID)
	}
	push := func(commitID string) error {
		_, err := ProcReceive(ctx, repo, gitRepo, access_model.Permission{}, &ProcReceiveOptions{
			OldCommitIDs: []string{""}, NewCommitIDs: []string{commitID}, RefFullNames: []git.RefName{"refs/for/master/topic"}, Doer: poster,
		})
		return err
	}
	approval := &issues_model.Review{IssueID: pr.IssueID, ReviewerID: 2, Type: issues_model.ReviewTypeApprove, CommitID: headCommitID()}
	require.NoError(t, db.Insert(ctx, approval))
	reload := func() *issues_model.Review {
		return unittest.AssertExistsAndLoadBean(t, &issues_model.Review{ID: approval.ID})
	}

	sameContent := commitTree(headCommitID())
	require.NoError(t, push(sameContent))
	assert.Equal(t, sameContent, headCommitID())
	assert.False(t, reload().Stale || reload().Dismissed)

	otherContent := commitTree("master")
	_, err = db.GetEngine(ctx).Exec("CREATE TRIGGER test_fail_review BEFORE UPDATE ON review BEGIN SELECT RAISE(ABORT, 'test'); END")
	require.NoError(t, err)
	pushErr := push(otherContent)
	_, err = db.GetEngine(ctx).Exec("DROP TRIGGER test_fail_review")
	require.NoError(t, err)
	require.Error(t, pushErr)
	assert.Equal(t, sameContent, headCommitID())

	require.NoError(t, push(otherContent))
	assert.Equal(t, otherContent, headCommitID())
	assert.True(t, reload().Stale)
	assert.True(t, reload().Dismissed)

	err = pull_service.SyncAgitPullHead(ctx, poster, pr, sameContent, sameContent)
	assert.True(t, pull_service.IsErrSHADoesNotMatch(err), "the head has moved meanwhile")
	assert.Equal(t, otherContent, headCommitID())
}
