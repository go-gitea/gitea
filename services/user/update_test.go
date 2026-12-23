// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"testing"

	activities_model "gitea.dev/models/activities"
	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	password_module "gitea.dev/modules/auth/password"
	"gitea.dev/modules/git"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateUser(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	admin := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})

	assert.Error(t, UpdateUser(t.Context(), admin, &UpdateOptions{
		IsAdmin: UpdateOptionFieldFromValue(false),
	}))

	assert.NoError(t, UpdateUser(t.Context(), admin, &UpdateOptions{
		IsAdmin: UpdateOptionFieldFromSync(false),
	}))

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})

	opts := &UpdateOptions{
		KeepEmailPrivate:             optional.Some(false),
		FullName:                     optional.Some("Changed Name"),
		Website:                      optional.Some("https://gitea.com/"),
		Location:                     optional.Some("location"),
		Description:                  optional.Some("description"),
		AllowGitHook:                 optional.Some(true),
		MaxRepoCreation:              optional.Some(10),
		IsRestricted:                 optional.Some(true),
		IsActive:                     UpdateOptionFieldFromValue(false),
		IsAdmin:                      UpdateOptionFieldFromValue(true),
		Visibility:                   optional.Some(structs.VisibleTypePrivate),
		KeepActivityPrivate:          optional.Some(true),
		Language:                     optional.Some("lang"),
		Theme:                        optional.Some("theme"),
		DiffViewStyle:                optional.Some("split"),
		AllowCreateOrganization:      optional.Some(false),
		EmailNotificationsPreference: optional.Some("disabled"),
		SetLastLogin:                 true,
	}
	assert.NoError(t, UpdateUser(t.Context(), user, opts))

	assertUpdatedUser := func(user *user_model.User) {
		assert.Equal(t, opts.KeepEmailPrivate.Value(), user.KeepEmailPrivate)
		assert.Equal(t, opts.FullName.Value(), user.FullName)
		assert.Equal(t, opts.Website.Value(), user.Website)
		assert.Equal(t, opts.Location.Value(), user.Location)
		assert.Equal(t, opts.Description.Value(), user.Description)
		assert.Equal(t, opts.AllowGitHook.Value(), user.AllowGitHook)
		assert.Equal(t, opts.MaxRepoCreation.Value(), user.MaxRepoCreation)
		assert.Equal(t, opts.IsRestricted.Value(), user.IsRestricted)
		assert.Equal(t, opts.IsActive.Value().FieldValue, user.IsActive)
		assert.Equal(t, opts.IsAdmin.Value().FieldValue, user.IsAdmin)
		assert.Equal(t, opts.Visibility.Value(), user.Visibility)
		assert.Equal(t, opts.KeepActivityPrivate.Value(), user.KeepActivityPrivate)
		assert.Equal(t, opts.Language.Value(), user.Language)
		assert.Equal(t, opts.Theme.Value(), user.Theme)
		assert.Equal(t, opts.DiffViewStyle.Value(), user.DiffViewStyle)
		assert.Equal(t, opts.AllowCreateOrganization.Value(), user.AllowCreateOrganization)
		assert.Equal(t, opts.EmailNotificationsPreference.Value(), user.EmailNotificationsPreference)
	}
	assertUpdatedUser(user)
	assertUpdatedUser(unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28}))

	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()
	org := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})
	assert.NoError(t, UpdateUser(t.Context(), org, &UpdateOptions{RepoAdminChangeTeamAccess: optional.Some(!org.RepoAdminChangeTeamAccess)}))
	unittest.AssertExistsAndLoadBean(t, &audit_model.Event{Action: audit_model.OrganizationTeamAccess, ScopeType: audit_model.ScopeOrganization, ScopeID: org.ID})
}

func TestUpdateAuth(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})
	userCopy := *user

	assert.NoError(t, UpdateAuth(t.Context(), user, &UpdateAuthOptions{
		LoginName: optional.Some("new-login"),
	}))
	assert.Equal(t, "new-login", user.LoginName)

	assert.NoError(t, UpdateAuth(t.Context(), user, &UpdateAuthOptions{
		Password:           optional.Some("%$DRZUVB576tfzgu"),
		MustChangePassword: optional.Some(true),
	}))
	assert.True(t, user.MustChangePassword)
	assert.NotEqual(t, userCopy.Passwd, user.Passwd)
	assert.NotEqual(t, userCopy.Salt, user.Salt)

	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()
	assert.NoError(t, UpdateAuth(t.Context(), user, &UpdateAuthOptions{
		ProhibitLogin: optional.Some(true),
	}))
	assert.True(t, user.ProhibitLogin)
	unittest.AssertExistsAndLoadBean(t, &audit_model.Event{Action: audit_model.UserProhibitLogin, ScopeType: audit_model.ScopeUser, ScopeID: user.ID})

	assert.ErrorIs(t, UpdateAuth(t.Context(), user, &UpdateAuthOptions{
		Password: optional.Some("aaaa"),
	}), password_module.ErrMinLength)
}

func TestDeactivatedUserIsNotPending(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})
	_, err := db.GetEngine(t.Context()).Exec("UPDATE email_address SET is_activated=? WHERE uid=?", false, user.ID)
	assert.NoError(t, err)

	for _, active := range []bool{false, true} {
		assert.NoError(t, UpdateUser(t.Context(), user, &UpdateOptions{IsActive: UpdateOptionFieldFromValue(active)}))
		deactivated, err := user_model.GetUserSetting(t.Context(), user.ID, user_model.SettingsKeyAccountDeactivated)
		assert.NoError(t, err)
		assert.Equal(t, !active, deactivated != "")
		email, err := user_model.GetPrimaryEmailAddressOfUser(t.Context(), user.ID)
		assert.NoError(t, err)
		assert.False(t, email.IsActivated)
	}
}

func TestSyncKeepsAdminDeactivation(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})

	for _, step := range []struct {
		fromSync, active, expected bool
	}{
		{fromSync: true, active: false, expected: false},
		{fromSync: true, active: true, expected: true},
		{fromSync: false, active: false, expected: false},
		{fromSync: true, active: false, expected: false}, // must not take over the deactivation by the admin
		{fromSync: true, active: true, expected: false},
		{fromSync: false, active: true, expected: true},
	} {
		isActive := optional.Some(UpdateOptionField[bool]{FieldValue: step.active, FromSync: step.fromSync})
		assert.NoError(t, UpdateUser(t.Context(), user, &UpdateOptions{FullName: optional.Some("Synced"), IsActive: isActive}))
		user = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})
		assert.Equal(t, step.expected, user.IsActive)
		assert.Equal(t, "Synced", user.FullName)
	}
}

func TestUpdateUserVisibility(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	// user28's current visibility is public, e.g. an account created before public was disallowed
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})
	assert.Equal(t, structs.VisibleTypePublic, user.Visibility)

	// public is no longer an allowed visibility mode, e.g. ALLOWED_USER_VISIBILITY_MODES = limited, private
	defer test.MockVariableValue(&setting.Service.AllowedUserVisibilityModesSlice, setting.AllowedVisibility{false, true, true})()

	// re-submitting the unchanged (now-disallowed) visibility must not fail the whole update
	assert.NoError(t, UpdateUser(t.Context(), user, &UpdateOptions{
		FullName:   optional.Some("Changed Name"),
		Visibility: optional.Some(structs.VisibleTypePublic),
	}))
	assert.Equal(t, "Changed Name", user.FullName)
	assert.Equal(t, structs.VisibleTypePublic, user.Visibility)

	// changing to an allowed visibility still works
	assert.NoError(t, UpdateUser(t.Context(), user, &UpdateOptions{
		Visibility: optional.Some(structs.VisibleTypePrivate),
	}))
	assert.Equal(t, structs.VisibleTypePrivate, user.Visibility)

	// genuinely changing to a disallowed visibility is still rejected
	assert.Error(t, UpdateUser(t.Context(), user, &UpdateOptions{
		Visibility: optional.Some(structs.VisibleTypePublic),
	}))
}

func TestUpdateUserVisibilityUpdatesRepos(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	watcher := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	fork := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	for _, tc := range []struct{ ownerID, repoID int64 }{{12, 10}, {3, 32}} { // a user and an organization
		owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: tc.ownerID})
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: tc.repoID, OwnerID: tc.ownerID}, "is_private=false")
		fork.ForkID = repo.ID
		require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), fork, "fork_id"))
		require.NoError(t, repo_service.CheckDaemonExportOK(t.Context(), repo)) // the fixture repositories have no export file
		action := &activities_model.Action{UserID: owner.ID, ActUserID: owner.ID, RepoID: repo.ID, OpType: activities_model.ActionCreateRepo}
		require.NoError(t, db.Insert(t.Context(), action))
		for _, r := range []*repo_model.Repository{repo, fork} {
			require.NoError(t, repo_model.WatchRepoAuto(t.Context(), watcher, r, true))
			require.NoError(t, repo_model.StarRepo(t.Context(), watcher, r, true))
		}
		for _, visibility := range []structs.VisibleType{structs.VisibleTypeLimited, structs.VisibleTypePrivate, structs.VisibleTypePublic} {
			require.NoError(t, UpdateUser(t.Context(), owner, &UpdateOptions{Visibility: optional.Some(visibility)}))
			exported, err := git.IsRepoFileExist(t.Context(), repo, "git-daemon-export-ok")
			require.NoError(t, err)
			assert.Equal(t, visibility.IsPublic(), exported, "owner %d, visibility %s", owner.ID, visibility)
			cleared := owner.IsOrganization() && visibility != structs.VisibleTypeLimited
			assert.Equal(t, !cleared, repo_model.IsStaring(t.Context(), watcher.ID, repo.ID))
			assert.Equal(t, !cleared, unittest.GetCount(t, &repo_model.Watch{UserID: watcher.ID, RepoID: repo.ID}) == 1)
			assert.Equal(t, cleared, unittest.AssertExistsAndLoadBean(t, &activities_model.Action{ID: action.ID}).IsPrivate)
			assert.True(t, repo_model.IsStaring(t.Context(), watcher.ID, fork.ID))
			unittest.AssertExistsAndLoadBean(t, &repo_model.Watch{UserID: watcher.ID, RepoID: fork.ID})
		}
	}
}

func TestConvertUserType(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	before := *user
	tokensBefore := unittest.GetCount(t, &auth_model.AccessToken{UID: user.ID})
	assert.NotEmpty(t, before.Passwd)
	assert.Positive(t, tokensBefore)

	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()
	assert.NoError(t, UpdateUser(t.Context(), user, &UpdateOptions{UserType: optional.Some(user_model.UserTypeBot)}))
	assert.True(t, user.IsTypeBot())
	unittest.AssertExistsAndLoadBean(t, &audit_model.Event{Action: audit_model.UserType, ScopeType: audit_model.ScopeUser, ScopeID: user.ID})

	user = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	before.Type, before.UpdatedUnix = user_model.UserTypeBot, user.UpdatedUnix
	assert.Equal(t, before, *user)
	assert.Equal(t, tokensBefore, unittest.GetCount(t, &auth_model.AccessToken{UID: user.ID}))

	assert.ErrorIs(t, UpdateAuth(t.Context(), user, &UpdateAuthOptions{Password: optional.Some("%$DRZUVB576tfzgu")}), util.ErrInvalidArgument)
	assert.ErrorIs(t, UpdateAuth(t.Context(), user, &UpdateAuthOptions{LoginSource: optional.Some(int64(1))}), util.ErrInvalidArgument)
	assert.ErrorIs(t, UpdateAuth(t.Context(), user, &UpdateAuthOptions{LoginName: optional.Some("cn=bot")}), util.ErrInvalidArgument)
	assert.ErrorIs(t, UpdateUser(t.Context(), user, &UpdateOptions{IsAdmin: UpdateOptionFieldFromValue(true)}), user_model.ErrBotCanNotBeAdmin)
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}).IsAdmin)

	user = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	assert.NoError(t, UpdateUser(t.Context(), user, &UpdateOptions{UserType: optional.Some(user_model.UserTypeIndividual)}))
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}).IsIndividual())

	toBot := &UpdateOptions{UserType: optional.Some(user_model.UserTypeBot)}
	assert.ErrorIs(t, UpdateUser(t.Context(), unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3}), toBot), user_model.ErrUserTypeCanNotConvert)
	assert.ErrorIs(t, UpdateUser(t.Context(), unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1}), toBot), user_model.ErrBotCanNotBeAdmin)
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1}).IsIndividual())
	assert.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 4, LoginType: auth_model.LDAP}, "login_type"))
	assert.ErrorIs(t, UpdateUser(t.Context(), unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4}), toBot), user_model.ErrBotMustBeLocal)
}
