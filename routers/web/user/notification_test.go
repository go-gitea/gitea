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
	repo_service "gitea.dev/services/repository"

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

func TestNotificationsPerPageLimit(t *testing.T) {
	require.NoError(t, unittest.LoadFixtures())
	defer test.MockVariableValue(&setting.API.MaxResponseItems, 1)()

	ctx, _ := contexttest.MockContext(t, "notifications?perPage=100")
	contexttest.LoadUser(t, ctx, 2)
	prepareUserNotificationsData(ctx)
	assert.Len(t, ctx.Data["Notifications"], 1)
}

func TestNotificationSubscriptionsRepoAccess(t *testing.T) {
	defer test.MockVariableValue(&setting.UI.IssuePagingNum, 50)()
	require.NoError(t, unittest.LoadFixtures())

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	privateRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2, IsPrivate: true})
	privateIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: privateRepo.ID, Index: 1})

	listsPrivateIssue := func() bool {
		ctx, _ := contexttest.MockContext(t, "notifications/subscriptions")
		contexttest.LoadUser(t, ctx, doer.ID)
		NotificationSubscriptions(ctx)
		require.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())
		issues, _ := ctx.Data["Issues"].(issues_model.IssueList)
		return slices.ContainsFunc(issues, func(issue *issues_model.Issue) bool { return issue.ID == privateIssue.ID })
	}

	require.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), privateRepo, doer, perm.AccessModeRead))
	require.NoError(t, db.Insert(t.Context(), &issues_model.Comment{PosterID: doer.ID, IssueID: privateIssue.ID}))
	assert.True(t, listsPrivateIssue())

	require.NoError(t, repo_service.DeleteCollaboration(t.Context(), privateRepo, doer))
	assert.False(t, listsPrivateIssue())

	require.NoError(t, repo_model.UpdateRepoUnitPublicAccess(t.Context(), &repo_model.RepoUnit{RepoID: privateRepo.ID, Type: unit.TypeIssues, EveryoneAccessMode: perm.AccessModeRead}))
	assert.True(t, listsPrivateIssue())

	defer test.MockVariableValue(&setting.Repository.ForcePrivate, true)()
	assert.False(t, listsPrivateIssue())
}
