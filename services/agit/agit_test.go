// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package agit

import (
	"testing"

	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/util"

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
