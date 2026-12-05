// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"fmt"
	"net/http"
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	project_model "gitea.dev/models/project"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateIssueProjectColumnNeedsItemRead(t *testing.T) {
	unittest.PrepareTestEnv(t)
	_, err := db.Exec(t.Context(), "UPDATE team SET authorize = ? WHERE id = ?", perm.AccessModeNone, 2)
	require.NoError(t, err)
	_, err = db.DeleteByBean(t.Context(), &organization.TeamUnit{TeamID: 2, Type: unit.TypePullRequests})
	require.NoError(t, err)
	pull := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 12})
	_, _, err = issues_model.IssueAssignOrRemoveProject(t.Context(), pull, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}), []int64{2})
	require.NoError(t, err)
	column := &project_model.Column{Title: "Done", ProjectID: 2}
	require.NoError(t, project_model.NewColumn(t.Context(), column))

	ctx, _ := contexttest.MockContext(t, fmt.Sprintf("POST /org3/repo3/issues/projects/column?issue_id=%d&id=%d", pull.ID, column.ID))
	contexttest.LoadUser(t, ctx, 4)
	contexttest.LoadRepo(t, ctx, 3)
	UpdateIssueProjectColumn(ctx)
	assert.Equal(t, http.StatusNotFound, ctx.Resp.WrittenStatus())
	assert.NotEqual(t, column.ID, unittest.AssertExistsAndLoadBean(t, &project_model.ProjectIssue{IssueID: pull.ID, ProjectID: 2}).ProjectColumnID)
}

func TestProjectsListsOwnerProjects(t *testing.T) {
	unittest.PrepareTestEnv(t)
	// privated_org owns repo 40, user5 is an org member and user4 only a collaborator
	issue := &issues_model.Issue{RepoID: 40, Index: 1, PosterID: 5, Title: "issue in repo 40"}
	require.NoError(t, db.Insert(t.Context(), issue))
	newOrgProject := func(title string) *project_model.Project {
		p := &project_model.Project{Title: title, OwnerID: 23, Type: project_model.TypeOrganization, TemplateType: project_model.TemplateTypeNone}
		require.NoError(t, project_model.NewProject(t.Context(), p))
		return p
	}
	withRepoIssue := newOrgProject("with repo issue")
	newOrgProject("without repo issue")
	require.NoError(t, db.Insert(t.Context(), &project_model.ProjectIssue{ProjectID: withRepoIssue.ID, IssueID: issue.ID}))

	listProjects := func(userID int64) ([]*project_model.Project, any) {
		ctx, _ := contexttest.MockContext(t, "/privated_org/public_repo_on_private_org/projects")
		contexttest.LoadUser(t, ctx, userID)
		contexttest.LoadRepo(t, ctx, 40)
		Projects(ctx)
		projects, ok := ctx.Data["Projects"].([]*project_model.Project)
		require.True(t, ok)
		return projects, ctx.Data["OpenCount"]
	}

	projects, openCount := listProjects(5)
	if assert.Len(t, projects, 1) {
		assert.Equal(t, withRepoIssue.ID, projects[0].ID)
	}
	assert.EqualValues(t, 1, openCount)

	projects, openCount = listProjects(4)
	assert.Empty(t, projects)
	assert.EqualValues(t, 0, openCount)
}
