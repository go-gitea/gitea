// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"gitea.dev/models/db"
	deploykey_model "gitea.dev/models/deploykey"
	git_model "gitea.dev/models/git"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/context"
	"gitea.dev/services/contexttest"
	"gitea.dev/services/forms"
	mirror_service "gitea.dev/services/mirror"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDisableMergeQueueKeepsSettings(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx, _ := contexttest.MockContext(t, "POST /user2/repo1/settings/branches/edit")
	contexttest.LoadRepo(t, ctx, 1)
	rule := &git_model.ProtectedBranch{RepoID: 1, RuleName: "release"}
	rule.RequireMergeQueue = true
	rule.MergeQueue = git_model.DefaultMergeQueueConfig()
	rule.MergeQueue.MinEntriesToMerge = 2
	require.NoError(t, db.Insert(ctx, rule))
	contexttest.MockRequestPostForm(ctx.Req, url.Values{
		"rule_id":                          {strconv.FormatInt(rule.ID, 10)},
		"rule_name":                        {rule.RuleName},
		"merge_queue_min_entries_to_merge": {"6"},
	})
	SettingsProtectedBranchPost(ctx)
	saved := unittest.AssertExistsAndLoadBean(t, &git_model.ProtectedBranch{ID: rule.ID})
	assert.False(t, saved.RequireMergeQueue)
	assert.Equal(t, rule.MergeQueue, saved.MergeQueue)
}

func TestAddDeployKey(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	t.Run("ReadOnly", func(t *testing.T) {
		const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICV0MGX/W9IvLA4FXpIuUcdDcbj5KX4syHgsTy7soVgf\n"
		ctx, _ := contexttest.MockContext(t, "POST /user2/repo1/settings/keys")
		contexttest.MockRequestPostForm(ctx.Req, url.Values{"title": {"read-only"}, "content": {testKey}})
		contexttest.LoadRepo(t, ctx, 2)
		DeployKeysPost(ctx)
		assert.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())
		unittest.AssertExistsAndLoadBean(t, &deploykey_model.DeployKey{Name: "read-only", Mode: perm.AccessModeRead})
	})
	t.Run("ReadWrite", func(t *testing.T) {
		const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEHjnNEfE88W1pvBLdV3otv28x760gdmPao3lVD5uAt9\n"
		ctx, _ := contexttest.MockContext(t, "POST /user2/repo1/settings/keys")
		contexttest.MockRequestPostForm(ctx.Req, url.Values{"title": {"read-write"}, "content": {testKey}, "is_writable": {"on"}})
		contexttest.LoadRepo(t, ctx, 2)
		DeployKeysPost(ctx)
		assert.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())
		unittest.AssertExistsAndLoadBean(t, &deploykey_model.DeployKey{Name: "read-write", Mode: perm.AccessModeWrite})
	})
}

func TestCollaborationPost(t *testing.T) {
	for _, c := range []struct {
		name, collaborator string
		userID             int64
	}{
		{"AddCollaboratorTwice", "user4", 4},
		{"InactiveUser", "user9", 9},
		{"NonExistentUser", "user34", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.NoError(t, unittest.PrepareTestDatabase())
			ctx, _ := contexttest.MockContext(t, "user2/repo2/settings/collaboration")
			contexttest.LoadUser(t, ctx, 2)
			contexttest.LoadRepo(t, ctx, 2)
			ctx.Req.Form.Set("collaborator", c.collaborator)

			CollaborationPost(ctx)
			assert.Equal(t, http.StatusSeeOther, ctx.Resp.WrittenStatus())

			if c.userID == 4 {
				exists, err := repo_model.IsCollaborator(ctx, ctx.Repo.Repository.ID, 4)
				assert.NoError(t, err)
				assert.True(t, exists)

				// Try adding the same collaborator again
				CollaborationPost(ctx)
				assert.Equal(t, http.StatusSeeOther, ctx.Resp.WrittenStatus())
			}
			assert.NotEmpty(t, ctx.Flash.ErrorMsg)
		})
	}

	t.Run("HiddenUser", func(t *testing.T) {
		require.NoError(t, unittest.PrepareTestDatabase())
		ctx, _ := contexttest.MockContext(t, "user2/repo1/settings/collaboration")
		contexttest.LoadUser(t, ctx, 2)
		contexttest.LoadRepo(t, ctx, 1)
		ctx.Req.Form.Set("collaborator", "user31")
		CollaborationPost(ctx)
		assert.Equal(t, string(ctx.Tr("form.user_not_exist")), ctx.Flash.ErrorMsg)
		ctx.Req.Form.Set("uid", "31")
		ChangeCollaborationAccessMode(ctx)
		unittest.AssertNotExistsBean(t, &repo_model.Collaboration{RepoID: 1, UserID: 31})

		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 31})
		require.NoError(t, repo_service.AddOrUpdateCollaborator(ctx, ctx.Repo.Repository, user, perm.AccessModeRead))
		CollaborationPost(ctx)
		assert.Equal(t, string(ctx.Tr("repo.settings.add_collaborator_duplicate")), ctx.Flash.ErrorMsg)
	})
}

func TestAddTeamPost(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	org := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 26})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 43})
	team := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 11})
	repo.Owner = org

	testAddTeamPost := func(t *testing.T, teamName string, repoAdminChangeTeamAccess bool) *context.Context {
		ctx, _ := contexttest.MockContext(t, "org26/repo43")
		ctx.Req.Form.Set("team", teamName)
		org.RepoAdminChangeTeamAccess = repoAdminChangeTeamAccess
		ctx.Repo = &context.Repository{
			Permission: access_model.Permission{AccessMode: perm.AccessModeAdmin},
			Owner:      repo.Owner,
			Repository: repo,
		}
		ctx.Doer = &user_model.User{ID: 1, IsAdmin: true}
		AddTeamPost(ctx)
		return ctx
	}

	t.Run("NonExisting", func(t *testing.T) {
		ctx := testAddTeamPost(t, "team-not-exist", true)
		assert.Equal(t, http.StatusSeeOther, ctx.Resp.WrittenStatus())
		assert.Contains(t, ctx.Flash.ErrorMsg, "form.team_not_exist")
	})
	t.Run("NotAllowed", func(t *testing.T) {
		ctx := testAddTeamPost(t, team.Name, false)
		assert.False(t, repo_service.HasRepository(t.Context(), team, repo.ID))
		assert.Equal(t, http.StatusSeeOther, ctx.Resp.WrittenStatus())
		assert.Contains(t, ctx.Flash.ErrorMsg, "repo.settings.change_team_access_not_allowed")
	})
	t.Run("Allowed", func(t *testing.T) {
		ctx := testAddTeamPost(t, team.Name, true)
		assert.True(t, repo_service.HasRepository(t.Context(), team, repo.ID))
		assert.Equal(t, http.StatusSeeOther, ctx.Resp.WrittenStatus())
		assert.Empty(t, ctx.Flash.ErrorMsg)
		t.Run("Twice", func(t *testing.T) {
			ctx := testAddTeamPost(t, team.Name, true)
			assert.True(t, repo_service.HasRepository(t.Context(), team, repo.ID))
			assert.Equal(t, http.StatusSeeOther, ctx.Resp.WrittenStatus())
			assert.Contains(t, ctx.Flash.ErrorMsg, "repo.settings.add_team_duplicate")
		})
	})
}

func TestDeleteTeam(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	ctx, _ := contexttest.MockContext(t, "org3/team1/repo3")

	ctx.Req.Form.Set("id", "2")
	org := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	team := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2})
	repo.Owner = org
	org.RepoAdminChangeTeamAccess = true
	ctx.Repo = &context.Repository{
		Permission: access_model.Permission{AccessMode: perm.AccessModeAdmin},
		Owner:      repo.Owner,
		Repository: repo,
	}
	ctx.Doer = &user_model.User{ID: 1, IsAdmin: true}

	assert.True(t, repo_service.HasRepository(t.Context(), team, repo.ID))
	DeleteTeam(ctx)
	assert.False(t, repo_service.HasRepository(t.Context(), team, repo.ID))
}

func TestHandleSettingsPostMirrorReusesCredentialsOnlyForSameAddress(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.Enabled, true)()

	unittest.PrepareTestEnv(t)

	// Use the existing fixture mirror repo (org3/repo5) which has a git repo on disk.
	mirrorRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})
	mirror := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: 5})

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	require.NoError(t, mirror_service.UpdateAddress(t.Context(), user, mirror, "https://existing-user:existing-password@example.com/user2/repo1.git"))
	mirror.LFSEndpoint = "https://lfs-user:lfs-password@lfs.example.com/store"
	require.NoError(t, repo_model.UpdateMirror(t.Context(), mirror))

	postMirrorSettings := func(form *forms.RepoSettingForm, expectedStatus int) string {
		ctx, resp := contexttest.MockContext(t, mirrorRepo.Link()+"/settings")
		contexttest.LoadUser(t, ctx, user.ID)
		contexttest.LoadRepo(t, ctx, mirrorRepo.ID)
		ctx.Req.Form = url.Values{
			"interval":            {"8h"},
			"mirror_address":      {form.MirrorAddress},
			"mirror_username":     {form.MirrorUsername},
			"mirror_password":     {form.MirrorPassword},
			"mirror_lfs_endpoint": {form.LFSEndpoint},
		}
		handleSettingsPostMirror(ctx)
		require.Equal(t, expectedStatus, ctx.Resp.WrittenStatus(), resp.Body.String())
		remoteURL, err := git.ParseRemoteAddressURL(t.Context(), mirrorRepo, mirror.GetRemoteName())
		require.NoError(t, err)
		return remoteURL.User.String()
	}

	assert.Equal(t, "existing-user:existing-password", postMirrorSettings(&forms.RepoSettingForm{
		MirrorAddress: "https://example.com/user2/private.git",
		LFSEndpoint:   "https:///lfs",
	}, http.StatusBadRequest))
	assert.Equal(t, mirror.Interval, unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: mirrorRepo.ID}).Interval)

	assert.Equal(t, "existing-user:updated-password", postMirrorSettings(&forms.RepoSettingForm{
		MirrorAddress:  "https://example.com/user2/repo1.git",
		MirrorPassword: "updated-password",
		LFSEndpoint:    "https://lfs.example.com/store",
	}, http.StatusOK))
	updatedMirror := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: mirrorRepo.ID})
	assert.Equal(t, "https://example.com/user2/repo1.git", updatedMirror.RemoteAddress)
	assert.Equal(t, mirror.LFSEndpoint, updatedMirror.LFSEndpoint)
	assert.Equal(t, "https://example.com/user2/repo1.git", unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: mirrorRepo.ID}).OriginalURL)

	assert.Equal(t, "existing-user:", postMirrorSettings(&forms.RepoSettingForm{
		MirrorAddress:  "https://example.com/user2/private.git",
		MirrorUsername: "existing-user",
	}, http.StatusOK))
	assert.Empty(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: mirrorRepo.ID}).LFSEndpoint)
}

func TestHandleSettingsPostMirrorKeepsSSHAddress(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.Enabled, true)()

	unittest.PrepareTestEnv(t)

	mirrorRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})
	mirror := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: 5})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	const sshAddr = "git@example.com:user2/repo1.git"
	_, err := user_model.CreateSSHKeypair(t.Context(), 3)
	require.NoError(t, err)
	require.NoError(t, mirror_service.UpdateAddress(t.Context(), user, mirror, sshAddr))
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: 5}).UseOwnerSSHKey)
	require.NoError(t, repo_model.UnbindOwnerSSHKey(t.Context(), 5)) // as after a transfer, saving binds it again

	ctx, resp := contexttest.MockContext(t, mirrorRepo.Link()+"/settings")
	contexttest.LoadUser(t, ctx, user.ID)
	contexttest.LoadRepo(t, ctx, mirrorRepo.ID)
	ctx.Req.Form = url.Values{
		"interval":       {"8h"},
		"mirror_address": {sshAddr},
	}
	handleSettingsPostMirror(ctx)
	require.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus(), resp.Body.String())

	updatedMirror := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: mirrorRepo.ID})
	assert.Equal(t, sshAddr, updatedMirror.RemoteAddress)
	assert.True(t, updatedMirror.UseOwnerSSHKey)
	remoteAddr, err := git.GetRemoteAddress(t.Context(), mirrorRepo, updatedMirror.GetRemoteName())
	require.NoError(t, err)
	assert.Equal(t, sshAddr, remoteAddr)
}
