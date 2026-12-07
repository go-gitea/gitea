// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"
	"testing"

	"gitea.dev/models/db"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBranchRuleMatch(t *testing.T) {
	kases := []struct {
		Rule          string
		BranchName    string
		ExpectedMatch bool
	}{
		{
			Rule:          "release/*",
			BranchName:    "release/v1.17",
			ExpectedMatch: true,
		},
		{
			Rule:          "release/**/v1.17",
			BranchName:    "release/test/v1.17",
			ExpectedMatch: true,
		},
		{
			Rule:          "release/**/v1.17",
			BranchName:    "release/test/1/v1.17",
			ExpectedMatch: true,
		},
		{
			Rule:          "release/*/v1.17",
			BranchName:    "release/test/1/v1.17",
			ExpectedMatch: false,
		},
		{
			Rule:          "release/v*",
			BranchName:    "release/v1.16",
			ExpectedMatch: true,
		},
		{
			Rule:          "*",
			BranchName:    "release/v1.16",
			ExpectedMatch: false,
		},
		{
			Rule:          "**",
			BranchName:    "release/v1.16",
			ExpectedMatch: true,
		},
		{
			Rule:          "main",
			BranchName:    "main",
			ExpectedMatch: true,
		},
		{
			Rule:          "master",
			BranchName:    "main",
			ExpectedMatch: false,
		},
	}

	for _, kase := range kases {
		pb := ProtectedBranch{RuleName: kase.Rule}
		var should, infact string
		if !kase.ExpectedMatch {
			should = " not"
		} else {
			infact = " not"
		}
		assert.Equal(t, kase.ExpectedMatch, pb.Match(kase.BranchName),
			"%s should%s match %s but it is%s", kase.BranchName, should, kase.Rule, infact,
		)
	}
}

func TestProtectedBranchPermissionsAndPriorities(t *testing.T) {
	setupErr := unittest.PrepareTestDatabase()

	t.Run("CanBypassBranchProtection", func(t *testing.T) {
		assert.NoError(t, setupErr)

		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1}) // not in team 1
		teamMember := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

		pb := &ProtectedBranch{
			EnableBypassAllowlist:  true,
			BypassAllowlistUserIDs: []int64{user.ID},
		}

		testBypass := func(t *testing.T, expected bool, pb *ProtectedBranch, doer *user_model.User, isAdmin bool) {
			assert.Equal(t, expected, CanBypassBranchProtection(t.Context(), pb, doer, isAdmin))
		}
		// User bypasses via explicit allowlist.
		testBypass(t, true, pb, user, false)

		// Non-admin cannot bypass when allowlist is disabled.
		pb.EnableBypassAllowlist = false
		testBypass(t, false, pb, user, false)

		// Repo admin can bypass independently of allowlist when not blocked.
		testBypass(t, true, pb, user, true)

		// Admin override block still allows bypass for allowlisted users.
		pb.EnableBypassAllowlist = true
		pb.BlockAdminMergeOverride = true
		testBypass(t, true, pb, user, false)

		// admin cannot bypass without allowlist membership.
		pb.BypassAllowlistUserIDs = nil
		testBypass(t, false, pb, user, true)

		// admin can bypass when allowlisted.
		pb.BypassAllowlistUserIDs = []int64{user.ID}
		testBypass(t, true, pb, user, true)

		// User bypasses via team allowlist membership.
		pb.EnableBypassAllowlist = true
		pb.BlockAdminMergeOverride = false
		pb.BypassAllowlistUserIDs = nil
		pb.BypassAllowlistTeamIDs = []int64{1} // team 1 contains user 2 in test fixtures
		testBypass(t, true, pb, teamMember, false)

		// User does not bypass when not in allowlisted teams.
		testBypass(t, false, pb, user, false)
	})

	t.Run("ProtectedBranchCanUserDelete", func(t *testing.T) {
		require.NoError(t, setupErr)
		writePermission := access_model.Permission{}
		writePermission.SetUnitsWithDefaultAccessMode([]*repo_model.RepoUnit{{Type: unit.TypeCode}}, perm.AccessModeWrite)
		readPermission := access_model.Permission{}
		readPermission.SetUnitsWithDefaultAccessMode([]*repo_model.RepoUnit{{Type: unit.TypeCode}}, perm.AccessModeRead)

		for _, user := range []*user_model.User{{ID: 2, Name: "user2"}, user_model.NewActionsUser(), user_model.NewDeployKeyUser()} {
			t.Run(user.GetDisplayName(), func(t *testing.T) {
				for _, tt := range []struct {
					name   string
					config ProtectedBranchConfig
					want   bool
				}{
					{name: "disabled by default", config: ProtectedBranchConfig{CanPush: true}},
					{name: "push disabled", config: ProtectedBranchConfig{CanDelete: true}},
					{name: "unrestricted", config: ProtectedBranchConfig{CanPush: true, CanDelete: true}, want: true},
					{name: "empty push allowlist", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableWhitelist: true}},
					{name: "not in push allowlist", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableWhitelist: true, WhitelistUserIDs: []int64{1}}},
					{name: "empty deletion allowlist", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableDeletionAllowlist: true}},
					{name: "not in deletion allowlist", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableDeletionAllowlist: true, DeletionAllowlistUserIDs: []int64{1}}},
					{name: "in both allowlists", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableWhitelist: true, WhitelistUserIDs: []int64{user.ID}, EnableDeletionAllowlist: true, DeletionAllowlistUserIDs: []int64{user.ID}}, want: true},
					{name: "deletion allowlist does not grant push", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableWhitelist: true, EnableDeletionAllowlist: true, DeletionAllowlistUserIDs: []int64{user.ID}}},
					{name: "team member", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableDeletionAllowlist: true, DeletionAllowlistTeamIDs: []int64{1}}, want: user.ID == 2},
					{name: "push team member", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableWhitelist: true, WhitelistTeamIDs: []int64{1}}, want: user.ID == 2},
					{name: "not in team", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableDeletionAllowlist: true, DeletionAllowlistTeamIDs: []int64{3}}},
					{name: "user or team", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableDeletionAllowlist: true, DeletionAllowlistUserIDs: []int64{user.ID}, DeletionAllowlistTeamIDs: []int64{3}}, want: true},
				} {
					t.Run(tt.name, func(t *testing.T) {
						pb := &ProtectedBranch{ProtectedBranchConfig: tt.config}
						assert.Equal(t, tt.want, pb.CanUserDelete(t.Context(), user, writePermission))
						assert.False(t, pb.CanUserDelete(t.Context(), user, readPermission))
						assert.False(t, pb.CanUserDelete(t.Context(), nil, writePermission))
					})
				}
			})
		}
	})

	t.Run("UpdateProtectBranchPriorities", func(t *testing.T) {
		assert.NoError(t, setupErr)

		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

		// Create some test protected branches with initial priorities
		protectedBranches := []*ProtectedBranch{
			{
				RepoID:   repo.ID,
				RuleName: "master",
				Priority: 1,
			},
			{
				RepoID:   repo.ID,
				RuleName: "develop",
				Priority: 2,
			},
			{
				RepoID:   repo.ID,
				RuleName: "feature/*",
				Priority: 3,
			},
		}

		for _, pb := range protectedBranches {
			_, err := db.GetEngine(t.Context()).Insert(pb)
			assert.NoError(t, err)
		}

		// Test updating priorities
		newPriorities := []int64{protectedBranches[2].ID, protectedBranches[0].ID, protectedBranches[1].ID}
		err := UpdateProtectBranchPriorities(t.Context(), repo, newPriorities)
		assert.NoError(t, err)

		// Verify new priorities
		pbs, err := FindRepoProtectedBranchRules(t.Context(), repo.ID)
		assert.NoError(t, err)

		expectedPriorities := map[string]int64{
			"feature/*": 1,
			"master":    2,
			"develop":   3,
		}

		for _, pb := range pbs {
			assert.Equal(t, expectedPriorities[pb.RuleName], pb.Priority)
		}
	})
}

func TestNewProtectBranchPriority(t *testing.T) {
	setupErr := unittest.PrepareTestDatabase()

	t.Run("NewProtectBranchPriority", func(t *testing.T) {
		assert.NoError(t, setupErr)
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

		err := UpdateProtectBranch(t.Context(), repo, &ProtectedBranch{
			RepoID:   repo.ID,
			RuleName: "branch-1",
			Priority: 1,
		}, WhitelistOptions{})
		assert.NoError(t, err)

		newPB := &ProtectedBranch{
			RepoID:   repo.ID,
			RuleName: "branch-2",
			// Priority intentionally omitted
		}

		err = UpdateProtectBranch(t.Context(), repo, newPB, WhitelistOptions{})
		assert.NoError(t, err)

		savedPB2, err := GetFirstMatchProtectedBranchRule(t.Context(), repo.ID, "branch-2")
		assert.NoError(t, err)
		assert.Equal(t, int64(2), savedPB2.Priority)
	})

	t.Run("ProtectedBranchConfig", func(t *testing.T) {
		require.NoError(t, setupErr)
		ctx := t.Context()
		pb := &ProtectedBranch{
			RepoID: 1, RuleName: "config-test",
			ProtectedBranchConfig: ProtectedBranchConfig{
				CanDelete: true, EnableDeletionAllowlist: true,
				DeletionAllowlistUserIDs: []int64{2, 4, user_model.ActionsUserID, user_model.DeployKeyUserID}, DeletionAllowlistTeamIDs: []int64{1, 2},
				CanPush: true, WhitelistUserIDs: []int64{2, 4}, WhitelistTeamIDs: []int64{1, 2}, StatusCheckContexts: []string{},
			},
		}
		require.NoError(t, db.Insert(ctx, pb))
		loaded := unittest.AssertExistsAndLoadBean(t, &ProtectedBranch{ID: pb.ID})
		assert.Equal(t, pb.ProtectedBranchConfig, loaded.ProtectedBranchConfig)
		require.NoError(t, RemoveUserIDFromProtectedBranch(ctx, loaded, 2))
		require.NoError(t, RemoveTeamIDFromProtectedBranch(ctx, loaded, 1))
		loaded = unittest.AssertExistsAndLoadBean(t, &ProtectedBranch{ID: pb.ID})
		assert.Equal(t, []int64{4}, loaded.WhitelistUserIDs)
		assert.Equal(t, []int64{2}, loaded.WhitelistTeamIDs)
		assert.True(t, loaded.CanPush)
		assert.True(t, loaded.CanDelete)
		assert.True(t, loaded.EnableDeletionAllowlist)
		assert.Equal(t, []int64{4, user_model.ActionsUserID, user_model.DeployKeyUserID}, loaded.DeletionAllowlistUserIDs)
		assert.Equal(t, []int64{2}, loaded.DeletionAllowlistTeamIDs)
		loaded.ProtectedBranchConfig = ProtectedBranchConfig{}
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		require.NoError(t, UpdateProtectBranch(ctx, repo, loaded, WhitelistOptions{}))
		loaded = unittest.AssertExistsAndLoadBean(t, &ProtectedBranch{ID: pb.ID})
		assert.Equal(t, ProtectedBranchConfig{}, loaded.ProtectedBranchConfig)
	})
}

func TestCanBypassBranchProtection(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1}) // not in team 1
	teamMember := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	pb := &ProtectedBranch{
		ProtectedBranchConfig: ProtectedBranchConfig{
			EnableBypassAllowlist:  true,
			BypassAllowlistUserIDs: []int64{user.ID},
		},
	}

	testBypass := func(t *testing.T, expected bool, pb *ProtectedBranch, doer *user_model.User, isAdmin bool) {
		assert.Equal(t, expected, CanBypassBranchProtection(t.Context(), pb, doer, isAdmin))
	}
	// User bypasses via explicit allowlist.
	testBypass(t, true, pb, user, false)

	// Non-admin cannot bypass when allowlist is disabled.
	pb.EnableBypassAllowlist = false
	testBypass(t, false, pb, user, false)

	// Repo admin can bypass independently of allowlist when not blocked.
	testBypass(t, true, pb, user, true)

	// Admin override block still allows bypass for allowlisted users.
	pb.EnableBypassAllowlist = true
	pb.BlockAdminMergeOverride = true
	testBypass(t, true, pb, user, false)

	// admin cannot bypass without allowlist membership.
	pb.BypassAllowlistUserIDs = nil
	testBypass(t, false, pb, user, true)

	// admin can bypass when allowlisted.
	pb.BypassAllowlistUserIDs = []int64{user.ID}
	testBypass(t, true, pb, user, true)

	// User bypasses via team allowlist membership.
	pb.EnableBypassAllowlist = true
	pb.BlockAdminMergeOverride = false
	pb.BypassAllowlistUserIDs = nil
	pb.BypassAllowlistTeamIDs = []int64{1} // team 1 contains user 2 in test fixtures
	testBypass(t, true, pb, teamMember, false)

	// User does not bypass when not in allowlisted teams.
	testBypass(t, false, pb, user, false)
}

func TestProtectedBranchConfig(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	pb := &ProtectedBranch{
		RepoID: 1, RuleName: "config-test",
		ProtectedBranchConfig: ProtectedBranchConfig{
			CanDelete: true, EnableDeletionAllowlist: true,
			DeletionAllowlistUserIDs: []int64{2, 4, user_model.ActionsUserID, user_model.DeployKeyUserID}, DeletionAllowlistTeamIDs: []int64{1, 2},
			CanPush: true, WhitelistUserIDs: []int64{2, 4}, WhitelistTeamIDs: []int64{1, 2}, StatusCheckContexts: []string{},
		},
	}
	require.NoError(t, db.Insert(ctx, pb))
	loaded := unittest.AssertExistsAndLoadBean(t, &ProtectedBranch{ID: pb.ID})
	assert.Equal(t, pb.ProtectedBranchConfig, loaded.ProtectedBranchConfig)
	edited := ProtectedBranchConfig{
		CanPush: true, CanDelete: true, RequireSignedCommits: true, RequiredApprovals: 2,
		EnableDeletionAllowlist: true, DeletionAllowlistUserIDs: []int64{2, 4, 5, user_model.ActionsUserID, user_model.DeployKeyUserID}, DeletionAllowlistTeamIDs: []int64{1, 2, 3},
		WhitelistUserIDs: []int64{2, 4, 5}, WhitelistTeamIDs: []int64{1, 2, 3}, StatusCheckContexts: []string{"ci"},
	}
	require.NoError(t, db.WithTx(ctx, func(ctx context.Context) error {
		_, err := db.GetEngine(ctx).ID(pb.ID).Cols("config").Update(&ProtectedBranch{ProtectedBranchConfig: edited})
		return err
	}))
	require.NoError(t, RemoveUserIDFromProtectedBranch(ctx, loaded, 2))
	require.NoError(t, RemoveTeamIDFromProtectedBranch(ctx, loaded, 1))
	loaded = unittest.AssertExistsAndLoadBean(t, &ProtectedBranch{ID: pb.ID})
	assert.Equal(t, []int64{4, 5}, loaded.WhitelistUserIDs)
	assert.Equal(t, []int64{2, 3}, loaded.WhitelistTeamIDs)
	edited.WhitelistUserIDs = []int64{4, 5}
	edited.WhitelistTeamIDs = []int64{2, 3}
	edited.DeletionAllowlistUserIDs = []int64{4, 5, user_model.ActionsUserID, user_model.DeployKeyUserID}
	edited.DeletionAllowlistTeamIDs = []int64{2, 3}
	assert.Equal(t, edited, loaded.ProtectedBranchConfig)
	loaded.ProtectedBranchConfig = ProtectedBranchConfig{}
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	require.NoError(t, UpdateProtectBranch(ctx, repo, loaded, WhitelistOptions{}))
	loaded = unittest.AssertExistsAndLoadBean(t, &ProtectedBranch{ID: pb.ID})
	assert.Equal(t, ProtectedBranchConfig{}, loaded.ProtectedBranchConfig)
}

func TestUpdateProtectBranchSystemUsers(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	users := []int64{2, user_model.ActionsUserID, user_model.DeployKeyUserID}
	pb := &ProtectedBranch{
		RepoID: repo.ID, RuleName: "system-users",
		ProtectedBranchConfig: ProtectedBranchConfig{
			EnableBypassAllowlist:  true,
			BypassAllowlistUserIDs: users,
		},
	}
	require.NoError(t, db.Insert(ctx, pb))
	require.NoError(t, UpdateProtectBranch(ctx, repo, pb, WhitelistOptions{
		UserIDs: users, ForcePushUserIDs: users, MergeUserIDs: users, DeletionUserIDs: users, BypassUserIDs: users,
	}))
	loaded := unittest.AssertExistsAndLoadBean(t, &ProtectedBranch{ID: pb.ID})
	assert.Equal(t, []int64{2}, loaded.BypassAllowlistUserIDs)
	assert.Equal(t, users, loaded.WhitelistUserIDs)
	assert.Equal(t, users, loaded.ForcePushAllowlistUserIDs)
	assert.Equal(t, users, loaded.MergeWhitelistUserIDs)
	assert.Equal(t, users, loaded.DeletionAllowlistUserIDs)
	assert.False(t, CanBypassBranchProtection(ctx, loaded, user_model.NewActionsUser(), false))
	assert.False(t, CanBypassBranchProtection(ctx, loaded, user_model.NewDeployKeyUser(), false))
}

func TestProtectedBranchCanUserDelete(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	writePermission := access_model.Permission{}
	writePermission.SetUnitsWithDefaultAccessMode([]*repo_model.RepoUnit{{Type: unit.TypeCode}}, perm.AccessModeWrite)
	readPermission := access_model.Permission{}
	readPermission.SetUnitsWithDefaultAccessMode([]*repo_model.RepoUnit{{Type: unit.TypeCode}}, perm.AccessModeRead)

	for _, user := range []*user_model.User{{ID: 2, Name: "user2"}, user_model.NewActionsUser(), user_model.NewDeployKeyUser()} {
		t.Run(user.GetDisplayName(), func(t *testing.T) {
			for _, tt := range []struct {
				name   string
				config ProtectedBranchConfig
				want   bool
			}{
				{name: "disabled by default", config: ProtectedBranchConfig{CanPush: true}},
				{name: "push disabled", config: ProtectedBranchConfig{CanDelete: true}},
				{name: "unrestricted", config: ProtectedBranchConfig{CanPush: true, CanDelete: true}, want: true},
				{name: "empty push allowlist", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableWhitelist: true}},
				{name: "not in push allowlist", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableWhitelist: true, WhitelistUserIDs: []int64{1}}},
				{name: "empty deletion allowlist", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableDeletionAllowlist: true}},
				{name: "not in deletion allowlist", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableDeletionAllowlist: true, DeletionAllowlistUserIDs: []int64{1}}},
				{name: "in both allowlists", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableWhitelist: true, WhitelistUserIDs: []int64{user.ID}, EnableDeletionAllowlist: true, DeletionAllowlistUserIDs: []int64{user.ID}}, want: true},
				{name: "deletion allowlist does not grant push", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableWhitelist: true, EnableDeletionAllowlist: true, DeletionAllowlistUserIDs: []int64{user.ID}}},
				{name: "team member", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableDeletionAllowlist: true, DeletionAllowlistTeamIDs: []int64{1}}, want: user.ID == 2},
				{name: "push team member", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableWhitelist: true, WhitelistTeamIDs: []int64{1}}, want: user.ID == 2},
				{name: "not in team", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableDeletionAllowlist: true, DeletionAllowlistTeamIDs: []int64{3}}},
				{name: "user or team", config: ProtectedBranchConfig{CanPush: true, CanDelete: true, EnableDeletionAllowlist: true, DeletionAllowlistUserIDs: []int64{user.ID}, DeletionAllowlistTeamIDs: []int64{3}}, want: true},
			} {
				t.Run(tt.name, func(t *testing.T) {
					pb := &ProtectedBranch{ProtectedBranchConfig: tt.config}
					assert.Equal(t, tt.want, pb.CanUserDelete(t.Context(), user, writePermission))
					assert.False(t, pb.CanUserDelete(t.Context(), user, readPermission))
					assert.False(t, pb.CanUserDelete(t.Context(), nil, writePermission))
				})
			}
		})
	}
}

func TestMergeQueueTestNeutralFileGlobs(t *testing.T) {
	globs, err := MergeQueueConfig{TestNeutralFilePatterns: "package.json; **/package.json"}.TestNeutralFileGlobs()
	require.NoError(t, err)
	matches := func(path string) bool {
		for _, g := range globs {
			if g.Match(path) {
				return true
			}
		}
		return false
	}
	assert.True(t, matches("package.json"))
	assert.True(t, matches("web/app/package.json"))
	assert.False(t, matches("Package.json"))
	assert.False(t, matches("package.json.bak"))

	for _, patterns := range []string{"version[!0-9]*.json", "{a,"} {
		_, err := MergeQueueConfig{TestNeutralFilePatterns: patterns}.TestNeutralFileGlobs()
		assert.Error(t, err, patterns)
	}
}
