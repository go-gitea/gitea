// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"fmt"
	"sync"
	"testing"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/services/namespace"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupNames(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	_, err := CreateGroup(t.Context(), org, CreateGroupOptions{Name: "repo3"})
	assert.True(t, namespace.IsErrNameTaken(err), "a top-level group would shadow the /org/repo3 alias")
	_, err = CreateGroup(t.Context(), org, CreateGroupOptions{Name: "PLATFORM"})
	assert.True(t, namespace.IsErrNameTaken(err), "sibling group names are unique")
	_, err = CreateGroup(t.Context(), org, CreateGroupOptions{Name: "a..b"})
	assert.Error(t, err)
	_, err = CreateGroup(t.Context(), org, CreateGroupOptions{Name: "-"})
	assert.Error(t, err)

	_, err = repo_service.CreateRepositoryDirectly(t.Context(), doer, org.AsUser(), repo_service.CreateRepoOptions{Name: "platform"}, true)
	assert.True(t, namespace.IsErrNameTaken(err), "a repo would be shadowed by the top-level group")

	repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	require.NoError(t, repo_model.SetRepositoryGroup(t.Context(), repo3, 1, "platform"))
	_, err = CreateGroup(t.Context(), org, CreateGroupOptions{ParentID: 1, Name: "repo3"})
	assert.True(t, namespace.IsErrNameTaken(err), "a group may not share its name with a repo in its container")
	_, err = CreateGroup(t.Context(), org, CreateGroupOptions{ParentID: 2, Name: "repo3"})
	assert.NoError(t, err, "a repo in another group does not block the name")

	backend := unittest.AssertExistsAndLoadBean(t, &organization.Group{ID: 2})
	assert.True(t, namespace.IsErrNameTaken(UpdateGroup(t.Context(), backend, UpdateGroupOptions{Name: optional.Some("repo3")})))
	assert.True(t, namespace.IsErrNameTaken(repo_service.ChangeRepositoryName(t.Context(), doer, repo3, "Backend")),
		"a repo may not take the name of a group in its container")
}

func TestGroupRenameAndMove(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()
	org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3})
	repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	require.NoError(t, repo_model.SetRepositoryGroup(t.Context(), repo3, 2, "platform/Backend"))

	platform := unittest.AssertExistsAndLoadBean(t, &organization.Group{ID: 1})
	require.NoError(t, UpdateGroup(t.Context(), platform, UpdateGroupOptions{Name: optional.Some("plat"), Description: optional.Some("d")}))
	unittest.AssertExistsAndLoadBean(t, &organization.GroupRedirect{OwnerID: 3, ParentID: 0, LowerName: "platform", GroupID: 1})
	assert.Equal(t, "plat/Backend", unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}).GroupPath)
	unittest.AssertExistsAndLoadBean(t, &audit_model.Event{Action: audit_model.OrganizationGroupUpdate, ScopeType: audit_model.ScopeOrganization, ScopeID: 3})

	backend := unittest.AssertExistsAndLoadBean(t, &organization.Group{ID: 2})
	assert.ErrorIs(t, MoveGroup(t.Context(), platform, 2), ErrGroupCycle)
	assert.ErrorIs(t, MoveGroup(t.Context(), platform, 1), ErrGroupCycle)
	assert.ErrorIs(t, MoveGroup(t.Context(), backend, 3), ErrGroupPublicChild, "a public group cannot move into a private one")
	member := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	assert.ErrorIs(t, MoveGroupAs(t.Context(), member, org, backend, 0), ErrGroupNotAllowed, "the permission is checked under the lock")
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	require.NoError(t, MoveGroupAs(t.Context(), owner, org, backend, 0))
	_, err := CreateGroupAs(t.Context(), member, org, CreateGroupOptions{Name: "by-member"})
	assert.ErrorIs(t, err, ErrGroupNotAllowed)
	assert.ErrorIs(t, UpdateGroupAs(t.Context(), member, org, backend, UpdateGroupOptions{Description: optional.Some("x")}), ErrGroupNotAllowed)
	assert.ErrorIs(t, DeleteGroupAs(t.Context(), member, org, backend), ErrGroupNotAllowed)
	byOwner, err := CreateGroupAs(t.Context(), owner, org, CreateGroupOptions{Name: "by-owner"})
	require.NoError(t, err)
	require.NoError(t, DeleteGroupAs(t.Context(), owner, org, byOwner))
	assert.Equal(t, "Backend", unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}).GroupPath)
	unittest.AssertExistsAndLoadBean(t, &organization.GroupRedirect{OwnerID: 3, ParentID: 1, LowerName: "backend", GroupID: 2})
	unittest.AssertExistsAndLoadBean(t, &audit_model.Event{Action: audit_model.OrganizationGroupMove, ScopeType: audit_model.ScopeOrganization, ScopeID: 3})

	g, err := CreateGroup(t.Context(), org, CreateGroupOptions{ParentID: 1, Name: "backend"})
	require.NoError(t, err)
	unittest.AssertNotExistsBean(t, &organization.GroupRedirect{OwnerID: 3, ParentID: 1, LowerName: "backend"})

	assert.ErrorIs(t, DeleteGroup(t.Context(), platform), ErrGroupNotEmpty)
	assert.ErrorIs(t, DeleteGroup(t.Context(), backend), ErrGroupNotEmpty)
	require.NoError(t, DeleteGroup(t.Context(), g))
	require.NoError(t, DeleteGroup(t.Context(), platform))
	unittest.AssertNotExistsBean(t, &organization.GroupRedirect{GroupID: 1})
	unittest.AssertNotExistsBean(t, &organization.GroupRedirect{OwnerID: 3, ParentID: 1})
	unittest.AssertExistsAndLoadBean(t, &audit_model.Event{Action: audit_model.OrganizationGroupRemove, ScopeType: audit_model.ScopeOrganization, ScopeID: 3})
}

func TestGroupVisibilityAndDepth(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3})

	_, err := CreateGroup(t.Context(), org, CreateGroupOptions{ParentID: 3, Name: "pub"})
	assert.ErrorIs(t, err, ErrGroupPublicChild)
	_, err = CreateGroup(t.Context(), org, CreateGroupOptions{Name: "limited", Visibility: structs.VisibleTypeLimited})
	assert.ErrorIs(t, err, ErrGroupVisibility)
	_, err = CreateGroup(t.Context(), org, CreateGroupOptions{ParentID: 3, Name: "priv", Visibility: structs.VisibleTypePrivate})
	require.NoError(t, err)

	secret := unittest.AssertExistsAndLoadBean(t, &organization.Group{ID: 3})
	require.NoError(t, UpdateGroup(t.Context(), secret, UpdateGroupOptions{Visibility: optional.Some(structs.VisibleTypePublic)}))
	priv := unittest.AssertExistsAndLoadBean(t, &organization.Group{OwnerID: 3, LowerName: "priv"})
	require.NoError(t, UpdateGroup(t.Context(), secret, UpdateGroupOptions{Visibility: optional.Some(structs.VisibleTypePrivate)}))
	assert.ErrorIs(t, UpdateGroup(t.Context(), priv, UpdateGroupOptions{Visibility: optional.Some(structs.VisibleTypePublic)}), ErrGroupPublicChild)

	platform := unittest.AssertExistsAndLoadBean(t, &organization.Group{ID: 1})
	repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	require.NoError(t, repo_model.SetRepositoryGroup(t.Context(), repo3, 2, "platform/Backend"))
	assert.ErrorIs(t, UpdateGroup(t.Context(), platform, UpdateGroupOptions{Visibility: optional.Some(structs.VisibleTypePrivate)}), namespace.ErrPrivateGroup,
		"public subgroups block making the parent private")
	backend := unittest.AssertExistsAndLoadBean(t, &organization.Group{ID: 2})
	repo3Unit := unittest.AssertExistsAndLoadBean(t, &repo_model.RepoUnit{RepoID: 3, Type: unit.TypeCode})
	repo3Unit.AnonymousAccessMode = perm.AccessModeRead
	require.NoError(t, repo_model.UpdateRepoUnitPublicAccess(t.Context(), repo3Unit))
	assert.ErrorIs(t, UpdateGroup(t.Context(), backend, UpdateGroupOptions{Visibility: optional.Some(structs.VisibleTypePrivate)}), namespace.ErrPrivateGroup,
		"public unit access of a private repo blocks making its group private")
	repo3Unit.AnonymousAccessMode = perm.AccessModeNone
	require.NoError(t, repo_model.UpdateRepoUnitPublicAccess(t.Context(), repo3Unit))
	repo21 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32})
	require.NoError(t, repo_model.SetRepositoryGroup(t.Context(), repo21, 2, "platform/Backend"))
	assert.ErrorIs(t, UpdateGroup(t.Context(), backend, UpdateGroupOptions{Visibility: optional.Some(structs.VisibleTypePrivate)}), namespace.ErrPrivateGroup,
		"a public repo blocks making its group private")
	require.NoError(t, repo_model.SetRepositoryGroup(t.Context(), repo21, 0, ""))
	require.NoError(t, UpdateGroup(t.Context(), backend, UpdateGroupOptions{Visibility: optional.Some(structs.VisibleTypePrivate)}))

	parentID := int64(0)
	for i := range organization.GroupMaxDepth {
		g, err := CreateGroup(t.Context(), org, CreateGroupOptions{ParentID: parentID, Name: fmt.Sprintf("d%d", i)})
		require.NoError(t, err)
		parentID = g.ID
	}
	_, err = CreateGroup(t.Context(), org, CreateGroupOptions{ParentID: parentID, Name: "too-deep"})
	assert.ErrorIs(t, err, ErrGroupTooDeep)
	assert.ErrorIs(t, MoveGroup(t.Context(), platform, parentID), ErrGroupTooDeep)
}

func TestGroupAndRepoConcurrentName(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Go(func() {
		_, errs[0] = CreateGroup(t.Context(), org, CreateGroupOptions{Name: "same"})
	})
	wg.Go(func() {
		_, errs[1] = repo_service.CreateRepositoryDirectly(t.Context(), doer, org.AsUser(), repo_service.CreateRepoOptions{Name: "same"}, true)
	})
	wg.Wait()
	assert.NotEqual(t, errs[0] == nil, errs[1] == nil, "exactly one must succeed: %v", errs)
	for _, err := range errs {
		if err != nil {
			assert.True(t, namespace.IsErrNameTaken(err) || repo_model.IsErrRepoAlreadyExist(err), "%v", err)
		}
	}
}
