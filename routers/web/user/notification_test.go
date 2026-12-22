// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"net/http"
	"testing"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/context"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFilterNotificationsByRepoAccess(t *testing.T) {
	require.NoError(t, unittest.LoadFixtures())

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 40})
	inaccessibleRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	require.True(t, inaccessibleRepo.IsPrivate)
	accessibleRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	notifications := activities_model.NotificationList{
		{ID: 1, Repository: inaccessibleRepo},
		{ID: 2, Repository: accessibleRepo},
	}

	filtered, failures, err := filterNotificationsByRepoAccess(t.Context(), doer, notifications)
	require.NoError(t, err)

	assert.Equal(t, []int{0}, failures)
	require.Len(t, filtered, 1)
	assert.EqualValues(t, 2, filtered[0].ID)
}

func TestNotificationSubscriptionsRepoAccess(t *testing.T) {
	defer test.MockVariableValue(&setting.UI.IssuePagingNum, 50)() // all subscriptions on one page
	require.NoError(t, unittest.LoadFixtures())

	// user4 watches public repo1 and has commented on an issue of private repo2, which user4 cannot read
	privateIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: 2, Index: 1})
	require.NoError(t, db.Insert(t.Context(), &issues_model.Comment{PosterID: 4, IssueID: privateIssue.ID}))

	ctx, _ := contexttest.MockContext(t, "notifications/subscriptions")
	contexttest.LoadUser(t, ctx, 4)
	NotificationSubscriptions(ctx)
	require.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())

	issues, _ := ctx.Data["Issues"].(issues_model.IssueList)
	require.NotEmpty(t, issues)
	for _, issue := range issues {
		assert.EqualValues(t, 1, issue.RepoID)
	}
	page, _ := ctx.Data["Page"].(*context.Pagination)
	require.NotNil(t, page)
	assert.Len(t, issues, page.Paginator.Total())

	// a page past the end shows the last page
	ctx, _ = contexttest.MockContext(t, "notifications/subscriptions?page=99")
	contexttest.LoadUser(t, ctx, 4)
	NotificationSubscriptions(ctx)
	require.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())
	assert.Equal(t, issues, ctx.Data["Issues"])
}
