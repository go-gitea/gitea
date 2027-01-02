// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"strings"
	"testing"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_expandDefaultMergeMessage(t *testing.T) {
	tests := []struct {
		name     string
		template string
		wantBody string
	}{
		{
			name:     "single line",
			template: "Merge ${PullRequestTitle}",
			wantBody: "",
		},
		{
			name:     "multiple lines",
			template: "Merge ${PullRequestTitle}\nDescription:\n\n${PullRequestDescription}\n",
			wantBody: "Description:\n\nPull\nRequest\nDescription\n",
		},
		{
			name:     "leading newlines",
			template: "\n\n\nMerge ${PullRequestTitle}\n\n\nDescription:\n\n${PullRequestDescription}\n",
			wantBody: "Description:\n\nPull\nRequest\nDescription\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vars := map[string]string{
				"PullRequestTitle":       "PullRequestTitle",
				"PullRequestDescription": "Pull\nRequest\nDescription\n",
			}
			got, got1 := expandDefaultMergeMessage(tt.template, vars)
			assert.Equalf(t, "Merge PullRequestTitle", got, "expandDefaultMergeMessage(%v, %v)", tt.template, vars)
			assert.Equalf(t, tt.wantBody, got1, "expandDefaultMergeMessage(%v, %v)", tt.template, vars)
		})
	}
}

func TestResolveMergeMessageTemplate(t *testing.T) {
	for _, tt := range []struct {
		name string
		want string
	}{
		{"NoDefault", ""},
		{"WithDefault", "default template"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var files []git.FastImportFile
			if tt.want != "" {
				files = append(files, git.FastImportFile{Path: ".gitea/default_merge_message/DEFAULT_TEMPLATE.md", Content: tt.want})
			}
			files = append(files, git.FastImportFile{Path: ".gitea/default_merge_message/REBASE_TEMPLATE.md", Content: "rebase template"})
			repo, err := git.ForceFastImportWithInit(t.Context(), t.TempDir(), []git.FastImportCommand{
				{Ref: "refs/heads/master", Files: files},
			})
			require.NoError(t, err)
			gitRepo, err := git.OpenRepository(t.Context(), repo)
			require.NoError(t, err)
			defer gitRepo.Close()

			commit, err := gitRepo.GetBranchCommit(t.Context(), "master")
			require.NoError(t, err)
			tmpl, err := resolveMergeMessageTemplate(t.Context(), gitRepo, commit, "merge")
			assert.NoError(t, err)
			assert.Equal(t, tt.want, tmpl)
			tmpl, err = resolveMergeMessageTemplate(t.Context(), gitRepo, commit, "rebase")
			assert.NoError(t, err)
			assert.Equal(t, "rebase template", tmpl)
		})
	}
}

func TestMarkAsMergedWhenIssueAlreadyClosed(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	require.NoError(t, pr.LoadIssue(ctx))
	require.NoError(t, pr.Issue.LoadRepo(ctx))
	require.False(t, pr.Issue.IsClosed)
	require.False(t, pr.HasMerged)

	merger := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	_, err := issues_model.CloseIssue(ctx, pr.Issue, merger)
	require.NoError(t, err)

	pr.Issue = nil
	require.NoError(t, pr.LoadIssue(ctx))
	require.True(t, pr.Issue.IsClosed)

	mergedCommitID := "1a8823cd1a9549fde083f992f6b9b87a7ab74fb3"
	ok, err := MarkAsMerged(ctx, pr, mergedCommitID, pr.Issue.CreatedUnix, merger, issues_model.PullRequestStatusMergeable)
	require.NoError(t, err)
	require.True(t, ok)

	pr = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	require.NoError(t, pr.LoadIssue(ctx))
	assert.True(t, pr.HasMerged, "merge must be recorded when the issue was closed during merge")
	assert.True(t, pr.Issue.IsClosed)
	assert.Equal(t, mergedCommitID, pr.MergedCommitID)

	mergeComments, err := issues_model.FindComments(ctx, &issues_model.FindCommentsOptions{
		IssueID: pr.IssueID,
		Type:    issues_model.CommentTypeMergePull,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, mergeComments, "merge timeline entry must be created")
}

func TestMergeIntentWithMissingCommit(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	require.NoError(t, recordMergeIntent(ctx, pr, &user_model.User{ID: 2}, strings.Repeat("a", 40), false))

	merged, err := hasPullRequestCommitBeenMerged(ctx, pr)
	require.NoError(t, err)
	assert.False(t, merged)

	require.NoError(t, clearMergeIntent(ctx, pr))
	pr = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	assert.Empty(t, pr.MergedCommitID)
	assert.Zero(t, pr.MergedUnix)
}

func TestShouldDeleteBranchAfterMergePublicOnlyToken(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	require.NoError(t, pr.LoadBaseRepo(t.Context()))
	require.NoError(t, pr.LoadHeadRepo(t.Context()))
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: pr.HeadRepo.OwnerID})
	pr.HeadRepo.IsPrivate = true
	assertDelete := func(expected bool) {
		t.Helper()
		shouldDelete, err := ShouldDeleteBranchAfterMerge(t.Context(), doer, new(true), pr.BaseRepo, pr)
		require.NoError(t, err)
		assert.Equal(t, expected, shouldDelete)
	}
	assertDelete(true)
	doer.ExtDoerData = user_model.NewTokenExtDoerData(user_model.CredentialAccessToken, 1, "write:repository,public-only")
	assertDelete(false)
}

func TestHandleCloseCrossReferencesLockedIssue(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	poster := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 12})
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	issue.PosterID = poster.ID
	require.NoError(t, issues_model.UpdateIssueCols(t.Context(), issue, "poster_id"))

	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 3})
	require.NoError(t, pr.LoadIssue(t.Context()))
	pr.Issue.Content = "closes user2/repo1#1"
	require.NoError(t, pr.Issue.AddCrossReferences(t.Context(), poster, false))

	for _, locked := range []bool{true, false} {
		issue.IsLocked = locked
		require.NoError(t, issues_model.UpdateIssueCols(t.Context(), issue, "is_locked"))
		require.NoError(t, handleCloseCrossReferences(t.Context(), pr, poster))
		assert.Equal(t, !locked, unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issue.ID}).IsClosed)
	}

	issue.IsLocked, issue.IsClosed = true, false
	require.NoError(t, issues_model.UpdateIssueCols(t.Context(), issue, "is_locked", "is_closed"))
	require.NoError(t, pr.Issue.AddCrossReferences(t.Context(), unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}), false))
	require.NoError(t, handleCloseCrossReferences(t.Context(), pr, poster))
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issue.ID}).IsClosed)
}
