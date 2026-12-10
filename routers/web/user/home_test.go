// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"net/http"
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/templates"
	"gitea.dev/services/context"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedirectToPrivateProfile(t *testing.T) {
	unittest.PrepareTestEnv(t)
	profile := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	profile.Visibility = structs.VisibleTypePrivate
	require.NoError(t, user_model.UpdateUserCols(t.Context(), profile, "visibility"))

	ctx, resp := contexttest.MockContext(t, "/olduser2")
	contexttest.LoadUser(t, ctx, 8)

	context.RedirectToUser(ctx.Base, ctx.Doer, "olduser2", profile.ID)
	assert.Equal(t, http.StatusTemporaryRedirect, resp.Code)
	assert.Equal(t, profile.HomeLink(), resp.Header().Get("Location"))
}

func TestArchivedIssues(t *testing.T) {
	// Arrange
	setting.UI.IssuePagingNum = 1
	assert.NoError(t, unittest.LoadFixtures())

	ctx, _ := contexttest.MockContext(t, "issues")
	contexttest.LoadUser(t, ctx, 30)
	ctx.Req.Form.Set("state", "open")

	// Assume: User 30 has access to two Repos with Issues, one of the Repos being archived.
	repos, _, _ := repo_model.GetUserRepositories(t.Context(), repo_model.SearchRepoOptions{OwnerID: ctx.Doer.ID})
	assert.Len(t, repos, 3)
	IsArchived := make(map[int64]bool)
	NumIssues := make(map[int64]int)
	for _, repo := range repos {
		IsArchived[repo.ID] = repo.IsArchived
		NumIssues[repo.ID] = repo.NumIssues
	}
	assert.False(t, IsArchived[50])
	assert.Equal(t, 1, NumIssues[50])
	assert.True(t, IsArchived[51])
	assert.Equal(t, 1, NumIssues[51])

	// Act
	Issues(ctx)

	// Assert: One Issue (ID 30) from one Repo (ID 50) is retrieved, while nothing from archived Repo 51 is retrieved
	assert.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())

	assert.Len(t, ctx.Data["Issues"], 1)
}

func TestIssues(t *testing.T) {
	setting.UI.IssuePagingNum = 1
	assert.NoError(t, unittest.LoadFixtures())

	ctx, _ := contexttest.MockContext(t, "issues")
	contexttest.LoadUser(t, ctx, 2)
	ctx.Req.Form.Set("state", "closed")
	Issues(ctx)
	assert.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())

	assert.EqualValues(t, true, ctx.Data["IsShowClosed"])
	assert.Len(t, ctx.Data["Issues"], 1)
}

func TestPulls(t *testing.T) {
	setting.UI.IssuePagingNum = 20
	assert.NoError(t, unittest.LoadFixtures())

	for filter, count := range map[string]int{"": 5, "poster": 0, "assignee": 0} {
		ctx, _ := contexttest.MockContext(t, "pulls")
		contexttest.LoadUser(t, ctx, 2)
		if filter != "" {
			ctx.Req.Form.Set(filter, "non-existent-user")
		}
		Pulls(ctx)
		assert.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())
		assert.Len(t, ctx.Data["Issues"], count, filter)
	}
}

func TestMilestones(t *testing.T) {
	setting.UI.IssuePagingNum = 1
	assert.NoError(t, unittest.LoadFixtures())

	for _, repoID := range []string{"", "1"} {
		t.Run("repo="+repoID, func(t *testing.T) {
			ctx, _ := contexttest.MockContext(t, "milestones")
			contexttest.LoadUser(t, ctx, 2)
			ctx.SetPathParam("sort", "issues")
			if repoID != "" {
				ctx.SetPathParam("repo", repoID)
			}
			ctx.Req.Form.Set("state", "closed")
			ctx.Req.Form.Set("sort", "furthestduedate")
			Milestones(ctx)
			assert.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())
			assert.EqualValues(t, map[int64]int64{1: 1}, ctx.Data["Counts"])
			assert.EqualValues(t, true, ctx.Data["IsShowClosed"])
			assert.EqualValues(t, "furthestduedate", ctx.Data["SortType"])
			assert.EqualValues(t, 1, ctx.Data["Total"])
			assert.Len(t, ctx.Data["Milestones"], 1)
			assert.Len(t, ctx.Data["Repos"], 2) // both repo 42 and 1 have milestones and both are owned by user 2
		})
	}

	t.Run("NoIssuesOrPullsRead", func(t *testing.T) {
		_, err := db.Exec(t.Context(), "UPDATE team SET authorize = ? WHERE id = ?", perm.AccessModeNone, 2)
		require.NoError(t, err)
		_, err = db.GetEngine(t.Context()).In("type", unit.TypeIssues, unit.TypePullRequests).Delete(&organization.TeamUnit{TeamID: 2})
		require.NoError(t, err)
		require.NoError(t, issues_model.NewMilestone(t.Context(), &issues_model.Milestone{RepoID: 3, Name: "repo3"}))

		ctx, _ := contexttest.MockContext(t, "milestones")
		contexttest.LoadUser(t, ctx, 4)
		Milestones(ctx)
		assert.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())
		assert.Empty(t, ctx.Data["Milestones"])
	})
}

func TestDashboardPagination(t *testing.T) {
	ctx, _ := contexttest.MockContext(t, "/", contexttest.MockContextOption{Render: templates.PageRenderer()})
	page := context.NewPagerBuilder(ctx).TotalCount(10).PerPageLimit(3).CurPage(1).Build()

	for _, subURL := range []string{"/SubPath", ""} {
		setting.AppSubURL = subURL
		out, err := ctx.RenderToHTML("base/paginate", map[string]any{"Link": setting.AppSubURL, "Page": page})
		assert.NoError(t, err)
		assert.Contains(t, out, `href="`+subURL+`/?page=2" aria-label="repo.issues.next"`)
	}
}
