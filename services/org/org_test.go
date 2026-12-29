// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"slices"
	"testing"

	actions_model "gitea.dev/models/actions"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func TestOrg(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	t.Run("UpdateOrgEmailAddress", func(t *testing.T) {
		org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3})
		originalEmail := org.Email

		require.NoError(t, UpdateOrgEmailAddress(t.Context(), org, nil))
		unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3, Email: originalEmail})

		newEmail := "contact@org3.example.com"
		require.NoError(t, UpdateOrgEmailAddress(t.Context(), org, &newEmail))
		unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3, Email: newEmail})

		invalidEmail := "invalid email"
		err := UpdateOrgEmailAddress(t.Context(), org, &invalidEmail)
		require.ErrorIs(t, err, util.ErrInvalidArgument)
		unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3, Email: newEmail})

		require.NoError(t, UpdateOrgEmailAddress(t.Context(), org, new("")))
		org = unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3, Email: ""})
		assert.Empty(t, org.Email)
	})

	t.Run("DeleteOrganization", func(t *testing.T) {
		require.NoError(t, db.Insert(t.Context(), &issues_model.Review{Type: issues_model.ReviewTypeRequest, IssueID: 20, ReviewerTeamID: 3}))

		org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 6})
		group, err := actions_model.CreateRunnerGroup(t.Context(), org.ID, "gpu")
		require.NoError(t, err)
		require.NoError(t, db.Insert(t.Context(), &actions_model.ActionRunnerAccess{GroupID: group.ID, RepoID: 1}))

		app, err := auth_model.CreateOAuth2Application(t.Context(), auth_model.CreateOAuth2ApplicationOptions{Name: "org-app", UserID: org.ID})
		require.NoError(t, err)
		grant, err := app.CreateGrant(t.Context(), 4, "")
		require.NoError(t, err)

		assert.NoError(t, DeleteOrganization(t.Context(), org, false))
		unittest.AssertNotExistsBean(t, &actions_model.ActionRunnerGroup{ID: group.ID})
		unittest.AssertNotExistsBean(t, &actions_model.ActionRunnerAccess{GroupID: group.ID})
		unittest.AssertNotExistsBean(t, &organization.Organization{ID: 6})
		unittest.AssertNotExistsBean(t, &organization.OrgUser{OrgID: 6})
		unittest.AssertNotExistsBean(t, &organization.Team{OrgID: 6})
		unittest.AssertNotExistsBean(t, &auth_model.OAuth2Grant{ID: grant.ID})
		unittest.AssertNotExistsBean(t, &issues_model.Review{Type: issues_model.ReviewTypeRequest, ReviewerTeamID: 3})
		unittest.AssertExistsAndLoadBean(t, &issues_model.Review{Type: issues_model.ReviewTypeRequest, IssueID: 20, ReviewerTeamID: 5})

		org = unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3})
		err = DeleteOrganization(t.Context(), org, false)
		assert.Error(t, err)
		assert.True(t, repo_model.IsErrUserOwnRepos(err))

		user := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 5})
		assert.Error(t, DeleteOrganization(t.Context(), user, false))
		unittest.CheckConsistencyFor(t, &user_model.User{}, &organization.Team{})
	})
}

func TestSetOrganizationArchived(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3})
	_, err := db.GetEngine(ctx).ID(32).Cols("is_archived", "archived_unix").
		Update(&repo_model.Repository{IsArchived: true, ArchivedUnix: 1})
	require.NoError(t, err)

	err = SetOrganizationArchived(ctx, org, true)
	assert.ErrorIs(t, err, util.ErrUnprocessableContent)
	assert.EqualError(t, err, "organization has mirror repositories: repo5")
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3}).IsArchived)
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}).IsArchived)

	_, err = db.GetEngine(ctx).ID(5).Cols("is_mirror").Update(&repo_model.Repository{IsMirror: false})
	require.NoError(t, err)
	require.NoError(t, SetOrganizationArchived(ctx, org, true))
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3}).IsArchived)
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}).IsArchived)
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}).IsArchived)
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32, ArchivedUnix: 1}).IsArchived)

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	_, err = repo_service.CreateRepositoryDirectly(ctx, doer, org.AsUser(), repo_service.CreateRepoOptions{Name: "new-repo"}, false)
	assert.ErrorIs(t, err, repo_service.ErrOrgArchived)
	orgs, err := organization.GetOrgsCanCreateRepoByUserID(ctx, 2)
	require.NoError(t, err)
	assert.False(t, slices.ContainsFunc(orgs, func(candidate *organization.Organization) bool { return candidate.ID == 3 }))

	require.NoError(t, SetOrganizationArchived(ctx, org, false))
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3}).IsArchived)
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}).IsArchived)
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32, ArchivedUnix: 1}).IsArchived)
}
