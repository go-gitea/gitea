// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"net/http"
	"slices"
	"testing"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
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
	defer test.MockVariableValue(&setting.UI.IssuePagingNum, 50)()
	defer test.MockVariableValue(&setting.Repository.ForcePrivate, true)()
	require.NoError(t, unittest.LoadFixtures())

	privateIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: 2, Index: 1})
	require.NoError(t, db.Insert(t.Context(), &issues_model.Comment{PosterID: 4, IssueID: privateIssue.ID}))
	require.NoError(t, repo_model.UpdateRepoUnitPublicAccess(t.Context(), &repo_model.RepoUnit{RepoID: 2, Type: unit.TypeIssues, EveryoneAccessMode: perm.AccessModeRead}))

	ctx, _ := contexttest.MockContext(t, "notifications/subscriptions")
	contexttest.LoadUser(t, ctx, 4)
	NotificationSubscriptions(ctx)
	require.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())
	issues, ok := ctx.Data["Issues"].(issues_model.IssueList)
	require.True(t, ok)
	assert.False(t, slices.ContainsFunc(issues, func(issue *issues_model.Issue) bool { return issue.ID == privateIssue.ID }))
}
