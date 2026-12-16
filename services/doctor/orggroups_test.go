// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package doctor

import (
	"testing"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	org_service "gitea.dev/services/org"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrgGroupProblems(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	problems, fixed, err := orgGroupProblems(t.Context(), false)
	require.NoError(t, err)
	assert.Empty(t, problems, "the fixtures are consistent")
	assert.Zero(t, fixed)

	e := db.GetEngine(t.Context())
	setRepo := func(id, groupID int64, groupPath string, private bool) {
		_, err := e.ID(id).Cols("group_id", "group_path", "is_private").Update(&repo_model.Repository{GroupID: groupID, GroupPath: groupPath, IsPrivate: private})
		require.NoError(t, err)
	}
	setRepo(3, 2, "stale/path", true) // wrong path
	setRepo(5, 3, "secret", false)    // public repo in a private group
	setRepo(32, 99, "gone", false)    // missing group
	setRepo(1, 1, "platform", false)  // a group of another owner
	_, err = e.Insert(&organization.Group{ID: 10, OwnerID: 3, ParentID: 11, LowerName: "c1", Name: "c1"})
	require.NoError(t, err)
	_, err = e.Insert(&organization.Group{ID: 11, OwnerID: 3, ParentID: 10, LowerName: "c2", Name: "c2"})
	require.NoError(t, err)
	_, err = e.Insert(&organization.Group{ID: 12, OwnerID: 3, ParentID: 3, LowerName: "pub", Name: "pub"}) // public in private
	require.NoError(t, err)
	_, err = e.Insert(&organization.Group{ID: 13, OwnerID: 2, LowerName: "user-group", Name: "user-group"})
	require.NoError(t, err)
	_, err = e.Insert(&organization.Group{ID: 14, OwnerID: 3, LowerName: "repo21", Name: "repo21"}) // clashes with a repository
	require.NoError(t, err)
	_, err = e.Insert(&organization.GroupRedirect{OwnerID: 3, LowerName: "old", GroupID: 99})
	require.NoError(t, err)
	_, err = e.Insert(&organization.TeamGroup{OrgID: 3, TeamID: 2, GroupID: 99}) // team 2 is not group-scoped
	require.NoError(t, err)
	u := unittest.AssertExistsAndLoadBean(t, &repo_model.RepoUnit{RepoID: 3, Type: unit.TypeCode})
	u.AnonymousAccessMode = perm.AccessModeRead
	require.NoError(t, repo_model.UpdateRepoUnitPublicAccess(t.Context(), u))
	setRepo(3, 3, "stale/path", true) // a private repo with public unit access in a private group

	problems, fixed, err = orgGroupProblems(t.Context(), false)
	require.NoError(t, err)
	assert.Zero(t, fixed)
	assert.ElementsMatch(t, []string{
		`group 10 of owner 3 has a missing or cyclic parent chain`,
		`group 11 of owner 3 has a missing or cyclic parent chain`,
		`public group 12 of owner 3 is inside a private group`,
		`1 groups belong to owner 2, which is not an organization`,
		`repository 3 has group path "stale/path" instead of "secret"`,
		`public repository 5 is inside a private group`,
		`repository 32 is in group 99, which does not exist for its owner 3`,
		`repository 1 is in group 1, which does not exist for its owner 2`,
		`repository 3 grants public access although it is inside a private group`,
		`a repository of owner 3 shares the name "repo21" with a top-level group`,
		`group redirect 1 points to group 99, which does not exist for owner 3`,
		`team 2 has groups assigned but is not scoped to groups`,
	}, problems)

	_, fixed, err = orgGroupProblems(t.Context(), true)
	require.NoError(t, err)
	assert.Equal(t, 2, fixed, "the group path and the redirect")
	assert.Equal(t, "secret", unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}).GroupPath)
	unittest.AssertNotExistsBean(t, &organization.GroupRedirect{GroupID: 99})
	assert.Equal(t, int64(32), unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32}).ID, "report-only problems are left alone")
}

func TestOrgGroupTeamRepoDrift(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	team := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2}) // org3 "team1"
	require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}), 2))
	require.NoError(t, org_service.SetTeamGroupScope(t.Context(), team, []int64{1}))
	_, err := db.GetEngine(t.Context()).Delete(&organization.TeamRepo{TeamID: 2, RepoID: 5}) // as a concurrent change could leave it
	require.NoError(t, err)

	problems, _, err := orgGroupProblems(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, []string{"team 2 lacks 1 and has 0 extra repositories for its groups"}, problems)

	orphan := &organization.Group{OwnerID: 2, Name: "orphan", LowerName: "orphan"} // user2 is no organization
	require.NoError(t, db.Insert(t.Context(), orphan))
	_, fixed, err := orgGroupProblems(t.Context(), true)
	require.NoError(t, err)
	assert.Zero(t, fixed, "access is not resynced while other problems remain")
	unittest.AssertNotExistsBean(t, &organization.TeamRepo{TeamID: 2, RepoID: 5})
	_, err = db.GetEngine(t.Context()).ID(orphan.ID).Delete(new(organization.Group))
	require.NoError(t, err)
	_, fixed, err = orgGroupProblems(t.Context(), true)
	require.NoError(t, err)
	assert.Equal(t, 1, fixed)
	unittest.AssertExistsAndLoadBean(t, &organization.TeamRepo{TeamID: 2, RepoID: 5})
	problems, _, err = orgGroupProblems(t.Context(), false)
	require.NoError(t, err)
	assert.Empty(t, problems)
}
