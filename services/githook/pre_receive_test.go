// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package githook

import (
	"net/http"
	"testing"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	deploykey_model "gitea.dev/models/deploykey"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/private"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPreReceive(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	t.Run("Branch", testPreReceiveActionsBranch)
	t.Run("Tag", testPreReceiveSystemUserTag)
	t.Run("For", testPreReceiveActionsFor)
	t.Run("CanWrite", testPreReceiveCanWriteCodePerBranch)
	t.Run("QueuedMergeProtectsFiles", testPreReceiveQueuedMergeProtectsFiles)
}

func newTestPreReceiveContext(t *testing.T, repo *repo_model.Repository, doer *user_model.User, opts private.HookOptions) *preReceiveContext {
	gitRepo, err := git.OpenRepository(t.Context(), repo)
	require.NoError(t, err)
	t.Cleanup(func() { gitRepo.Close() })
	var extDoerData string
	if doer.ExtDoerData != nil {
		extDoerData = doer.ExtDoerData.EncodeToString()
	}
	doer, err = user_model.GetDoerPermissionUser(t.Context(), doer.ID, extDoerData)
	require.NoError(t, err)
	permission, err := access_model.GetDoerRepoPermission(t.Context(), repo, doer)
	require.NoError(t, err)
	return &preReceiveContext{
		Context:        t.Context(),
		ReceiveOptions: &ReceiveOptions{HookOptions: opts, Repo: repo, GitRepo: gitRepo, Doer: doer, Permission: permission},
	}
}

func assertUserError(t *testing.T, err error, status int, msg string) {
	userMsg, code := util.ErrorUnwrapForUser(err)
	assert.Equal(t, status, code, "unexpected error: %v", err)
	assert.Contains(t, userMsg, msg)
}

func testPreReceiveQueuedMergeProtectsFiles(t *testing.T) {
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: repo.ID, HeadBranch: "branch2"})
	gitRepo, err := git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer gitRepo.Close()
	baseSHA, err := gitRepo.GetBranchCommitID(ctx, pr.BaseBranch)
	require.NoError(t, err)
	groupSHA, err := gitRepo.GetBranchCommitID(ctx, pr.HeadBranch)
	require.NoError(t, err)
	require.NoError(t, db.Insert(ctx, &pull_model.MergeQueueEntry{
		RepoID: repo.ID, PullID: pr.ID, BaseBranch: pr.BaseBranch,
		GroupHeadSHA: groupSHA, State: pull_model.MergeQueueStateMergeable,
	}, &git_model.ProtectedBranch{
		RepoID: repo.ID, RuleName: pr.BaseBranch,
		ProtectedBranchConfig: git_model.ProtectedBranchConfig{
			CanPush: true, RequireMergeQueue: true, ProtectedFilePatterns: "README.md", BlockAdminMergeOverride: true,
		},
	}))
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	permission, err := access_model.GetDoerRepoPermission(ctx, repo, doer)
	require.NoError(t, err)
	opts := &ReceiveOptions{
		HookOptions: private.HookOptions{
			UserID: repo.OwnerID, PullRequestID: pr.ID, RefFullNames: []git.RefName{git.RefNameFromBranch(pr.BaseBranch)},
			OldCommitIDs: []string{baseSHA}, NewCommitIDs: []string{groupSHA},
		},
		Repo: repo, GitRepo: gitRepo, Doer: doer, Permission: permission,
	}
	assertUserError(t, PreReceive(ctx, opts), http.StatusForbidden, "protected from changing file readme.md")

	defer test.MockVariableValue(&git.MaxChangedFilesSize, 1)()
	assertUserError(t, PreReceive(ctx, opts), http.StatusUnprocessableEntity, "too many files have changed")
}

func testPreReceiveActionsBranch(t *testing.T) {
	for _, tc := range []struct {
		name          string
		protection    *git_model.ProtectedBranchConfig
		forcePush     bool
		deleteBranch  bool
		targetBranch  bool
		defaultBranch bool
		allowed       bool
		errorMessage  string
	}{
		{name: "push", protection: &git_model.ProtectedBranchConfig{CanPush: true}, allowed: true},
		{name: "push allowlist", protection: &git_model.ProtectedBranchConfig{CanPush: true, EnableWhitelist: true}},
		{name: "merge queue requires bypass", protection: &git_model.ProtectedBranchConfig{CanPush: true, RequireMergeQueue: true}, errorMessage: "Changes must be made through the merge queue"},
		{name: "merge queue bypass allowlist", protection: &git_model.ProtectedBranchConfig{CanPush: true, RequireMergeQueue: true, EnableBypassAllowlist: true, BypassAllowlistUserIDs: []int64{user_model.ActionsUserID}}, allowed: true},
		{name: "unsigned commit", protection: &git_model.ProtectedBranchConfig{CanPush: true, RequireSignedCommits: true}, errorMessage: "Branch probe is protected from unverified commit 1032bbf17fbc0d9c95bb5418dabe8f8c99278700"},
		{name: "force push", protection: &git_model.ProtectedBranchConfig{CanPush: true, CanForcePush: true}, forcePush: true, allowed: true},
		{name: "unprotected file force push", protection: &git_model.ProtectedBranchConfig{CanPush: true, CanForcePush: true, EnableForcePushAllowlist: true, UnprotectedFilePatterns: "test.xml"}, forcePush: true, errorMessage: "Not allowed to force-push"},
		{name: "deletion disabled", protection: &git_model.ProtectedBranchConfig{CanPush: true}, deleteBranch: true},
		{name: "deletion allowed", protection: &git_model.ProtectedBranchConfig{CanPush: true, CanDelete: true}, deleteBranch: true, allowed: true},
		{name: "pull request target", protection: &git_model.ProtectedBranchConfig{CanPush: true, CanDelete: true}, deleteBranch: true, targetBranch: true},
		{name: "unprotected deletion", deleteBranch: true, allowed: true},
		{name: "unprotected pull request target", deleteBranch: true, targetBranch: true},
		{name: "default branch", protection: &git_model.ProtectedBranchConfig{CanPush: true, CanDelete: true}, deleteBranch: true, defaultBranch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerName: "user2", Name: "repo2"})
			ctx := newTestPreReceiveContext(t, repo, user_model.NewActionsUserWithTaskID(53), private.HookOptions{UserID: user_model.ActionsUserID})

			if tc.protection != nil {
				protection := git_model.ProtectedBranch{ProtectedBranchConfig: *tc.protection}
				protection.RepoID = ctx.Repo.ID
				protection.RuleName = "probe"
				require.NoError(t, db.Insert(t.Context(), &protection))
				defer func() {
					require.NoError(t, git_model.DeleteProtectedBranch(t.Context(), ctx.Repo, protection.ID))
				}()
			}

			oldCommitID, newCommitID := "205ac761f3326a7ebe416e8673760016450b5cec", "1032bbf17fbc0d9c95bb5418dabe8f8c99278700"
			if tc.forcePush {
				oldCommitID, newCommitID = newCommitID, oldCommitID
			}
			if tc.deleteBranch {
				newCommitID = git.ObjectFormatFromName(ctx.Repo.ObjectFormatName).EmptyObjectID().String()
			}
			if tc.targetBranch {
				ctx.Repo.Units = append(ctx.Repo.Units, &repo_model.RepoUnit{Type: unit.TypePullRequests, Config: &repo_model.PullRequestsConfig{DefaultTargetBranch: "probe"}})
			}
			if tc.defaultBranch {
				ctx.Repo.DefaultBranch = "probe"
			}
			err := preReceiveBranch(ctx, oldCommitID, newCommitID, git.RefNameFromBranch("probe"))
			if tc.allowed {
				assert.NoError(t, err)
			} else if tc.deleteBranch {
				assertUserError(t, err, http.StatusForbidden, "")
			} else {
				assertUserError(t, err, http.StatusForbidden, util.IfZero(tc.errorMessage, "Not allowed to"))
			}
		})
	}
}

func testPreReceiveSystemUserTag(t *testing.T) {
	deployKey, err := deploykey_model.AddDeployKey(t.Context(), &deploykey_model.DeployKey{RepoID: 2, KeyType: deploykey_model.KeyTypeToken, Name: "tag-pusher", Mode: perm.AccessModeWrite}, "")
	require.NoError(t, err)
	actionsDoer := user_model.NewActionsUserWithTaskID(53)
	deployKeyDoer := user_model.NewDeployKeyUserWithKeyID(deployKey.ID)

	emptyID := git.Sha1ObjectFormat.EmptyObjectID().String()
	commitID := "0123456789012345678901234567890123456789"
	otherID := "1123456789012345678901234567890123456789"
	for _, tc := range []struct {
		name         string
		doer         *user_model.User
		config       git_model.ProtectedTagConfig
		oldID, newID string
		allowed      bool
	}{
		{name: "actions allowlisted", doer: actionsDoer, config: git_model.ProtectedTagConfig{AllowlistUserIDs: []int64{user_model.ActionsUserID}}, oldID: emptyID, newID: commitID, allowed: true},
		{name: "actions not allowlisted", doer: actionsDoer, config: git_model.ProtectedTagConfig{AllowlistUserIDs: []int64{2, user_model.DeployKeyUserID}}, oldID: emptyID, newID: commitID},
		{name: "deploy key allowlisted", doer: deployKeyDoer, config: git_model.ProtectedTagConfig{AllowlistUserIDs: []int64{user_model.DeployKeyUserID}}, oldID: emptyID, newID: commitID, allowed: true},
		{name: "deploy key not allowlisted", doer: deployKeyDoer, config: git_model.ProtectedTagConfig{AllowlistUserIDs: []int64{2, user_model.ActionsUserID}}, oldID: emptyID, newID: commitID},
		{name: "delete follows the create allowlist without a delete permission", doer: actionsDoer, config: git_model.ProtectedTagConfig{AllowlistUserIDs: []int64{user_model.ActionsUserID}}, oldID: commitID, newID: emptyID, allowed: true},
		{name: "delete needs its own allowlist once set", doer: actionsDoer, config: git_model.ProtectedTagConfig{AllowlistUserIDs: []int64{user_model.ActionsUserID}, Delete: &git_model.ProtectedTagDeleteConfig{}}, oldID: commitID, newID: emptyID},
		{name: "delete allowlisted", doer: actionsDoer, config: git_model.ProtectedTagConfig{Delete: &git_model.ProtectedTagDeleteConfig{AllowlistUserIDs: []int64{user_model.ActionsUserID}}}, oldID: commitID, newID: emptyID, allowed: true},
		{name: "create denied with only the delete allowlist", doer: actionsDoer, config: git_model.ProtectedTagConfig{Delete: &git_model.ProtectedTagDeleteConfig{AllowlistUserIDs: []int64{user_model.ActionsUserID}}}, oldID: emptyID, newID: commitID},
		{name: "moving a tag needs both", doer: actionsDoer, config: git_model.ProtectedTagConfig{AllowlistUserIDs: []int64{user_model.ActionsUserID}, Delete: &git_model.ProtectedTagDeleteConfig{}}, oldID: commitID, newID: otherID},
		{name: "moving a tag with both", doer: actionsDoer, config: git_model.ProtectedTagConfig{AllowlistUserIDs: []int64{user_model.ActionsUserID}, Delete: &git_model.ProtectedTagDeleteConfig{AllowlistUserIDs: []int64{user_model.ActionsUserID}}}, oldID: commitID, newID: otherID, allowed: true},
		{name: "writers can delete", doer: deployKeyDoer, config: git_model.ProtectedTagConfig{Delete: &git_model.ProtectedTagDeleteConfig{AllowWriters: true}}, oldID: commitID, newID: emptyID, allowed: true},
		{name: "writers can create", doer: deployKeyDoer, config: git_model.ProtectedTagConfig{AllowCreateWriters: true}, oldID: emptyID, newID: commitID, allowed: true},
		{name: "writers can create but not delete", doer: deployKeyDoer, config: git_model.ProtectedTagConfig{AllowCreateWriters: true, Delete: &git_model.ProtectedTagDeleteConfig{}}, oldID: commitID, newID: emptyID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerName: "user2", Name: "repo2"})
			ctx := newTestPreReceiveContext(t, repo, tc.doer, private.HookOptions{UserID: tc.doer.ID})

			protectedTag := &git_model.ProtectedTag{RepoID: ctx.Repo.ID, NamePattern: "v*", ProtectedTagConfig: tc.config}
			require.NoError(t, git_model.InsertProtectedTag(t.Context(), protectedTag))
			defer func() {
				require.NoError(t, git_model.DeleteProtectedTag(t.Context(), protectedTag))
			}()

			err := preReceiveTag(ctx, tc.oldID, tc.newID, git.RefNameFromTag("v1.0.0"))
			if tc.allowed {
				assert.NoError(t, err)
			} else {
				assertUserError(t, err, http.StatusForbidden, "Tag v1.0.0 is protected")
			}
		})
	}
}

func testPreReceiveActionsFor(t *testing.T) {
	job := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJob{TaskID: 47})
	require.NoError(t, job.LoadRepo(t.Context()))
	doer := user_model.NewActionsUserWithTaskID(job.TaskID)
	check := func(code, pulls perm.AccessMode) error {
		job.TokenPermissions = &repo_model.ActionsTokenPermissions{UnitAccessModes: map[unit.Type]perm.AccessMode{
			unit.TypeCode: code, unit.TypePullRequests: pulls,
		}}
		_, err := actions_model.UpdateRunJob(t.Context(), job, nil, "token_permissions")
		require.NoError(t, err)
		ctx := newTestPreReceiveContext(t, job.Repo, doer, private.HookOptions{UserID: doer.ID})
		return preReceiveFor(ctx, "refs/for/master/topic")
	}
	assertUserError(t, check(perm.AccessModeRead, perm.AccessModeRead), http.StatusForbidden, "User permission denied for writing to pull-request.")
	assert.NoError(t, check(perm.AccessModeWrite, perm.AccessModeRead))
	assert.NoError(t, check(perm.AccessModeRead, perm.AccessModeWrite))
}

// TestPreReceiveCanWriteCodePerBranch ensures the maintainer-edit write grant is evaluated against
// the exact ref being pushed on every call, derived from that ref rather than shared mutable state.
// Otherwise, a per-branch grant (an open PR with "allow edits from maintainers") could be batched
// together with a protected branch or a tag to escalate into full repository write.
func testPreReceiveCanWriteCodePerBranch(t *testing.T) {
	baseRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 10})
	headRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 11})
	require.NoError(t, baseRepo.LoadOwner(t.Context()))
	require.NoError(t, headRepo.LoadOwner(t.Context()))

	// An open PR from the head repo owner, with maintainer edits allowed: this grants the base
	// repo owner write access to exactly this head branch and nothing else.
	pr := &issues_model.PullRequest{
		Issue: &issues_model.Issue{
			RepoID:   baseRepo.ID,
			PosterID: headRepo.OwnerID,
		},
		HeadRepoID:          headRepo.ID,
		BaseRepoID:          baseRepo.ID,
		HeadBranch:          "granted-branch",
		BaseBranch:          "master",
		AllowMaintainerEdit: true,
	}
	require.NoError(t, issues_model.NewPullRequest(t.Context(), baseRepo, pr.Issue, nil, nil, pr))

	// The pusher is the base repo owner (the maintainer) with only read access on the head repo.
	ctx := newTestPreReceiveContext(t, headRepo, baseRepo.Owner, private.HookOptions{})

	// The granted branch must be writable...
	assert.True(t, ctx.canWriteCodeRef(git.RefNameFromBranch("granted-branch")))

	// ...but another branch in the same push must NOT inherit that grant.
	assert.False(t, ctx.canWriteCodeRef(git.RefNameFromBranch("master")))

	// ...and a tag sharing the granted branch's name must NOT inherit it either: the grant is
	// scoped to PR head branches, so a non-branch ref can never match it. (A tag ref already
	// yields an empty branch name, so this guards the per-ref evaluation, not the IsBranch check.)
	assert.False(t, ctx.canWriteCodeRef(git.RefNameFromTag("granted-branch")))
}
