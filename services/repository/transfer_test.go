// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"path/filepath"
	"sync"
	"testing"

	actions_model "gitea.dev/models/actions"
	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/feed"
	notify_service "gitea.dev/services/notify"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/builder"
)

var notifySync sync.Once

func registerNotifier() {
	notifySync.Do(func() {
		notify_service.RegisterNotifier(feed.NewNotifier())
	})
}

func TestTransferOwnership(t *testing.T) {
	registerNotifier()

	assert.NoError(t, unittest.PrepareTestDatabase())

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	sourceRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	sourceRepoBak := new(*sourceRepo)
	assert.NoError(t, sourceRepo.LoadOwner(t.Context()))
	repoTransfer := unittest.AssertExistsAndLoadBean(t, &repo_model.RepoTransfer{ID: 1})
	assert.NoError(t, repoTransfer.LoadAttributes(t.Context()))
	require.NoError(t, repo_model.InsertMirror(t.Context(), &repo_model.Mirror{RepoID: 3, UseOwnerSSHKey: true}))
	require.NoError(t, db.Insert(t.Context(), &repo_model.PushMirror{RepoID: 3, RemoteName: "ssh", UseOwnerSSHKey: true}))
	oldOwnerGroup, groupErr := actions_model.CreateRunnerGroup(t.Context(), sourceRepo.OwnerID, "gpu")
	require.NoError(t, groupErr)
	globalGroup, groupErr := actions_model.CreateRunnerGroup(t.Context(), 0, "global")
	require.NoError(t, groupErr)
	require.NoError(t, db.Insert(t.Context(),
		&actions_model.ActionRunnerAccess{GroupID: oldOwnerGroup.ID, RepoID: sourceRepo.ID},
		&actions_model.ActionRunnerAccess{GroupID: globalGroup.ID, RepoID: sourceRepo.ID},
	))
	for _, ownerID := range []int64{0, sourceRepo.OwnerID, 1} {
		require.NoError(t, actions_model.AddScopedWorkflowSource(t.Context(), ownerID, sourceRepo.ID))
	}
	test.NewFileHelper(gitrepo.RepoLocalPath(sourceRepo)).WriteFile(t, "git-daemon-export-ok", "")
	assert.NoError(t, AcceptTransferOwnership(t.Context(), sourceRepo, doer))
	unittest.AssertNotExistsBean(t, &actions_model.ActionRunnerAccess{GroupID: oldOwnerGroup.ID, RepoID: sourceRepo.ID})
	unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunnerAccess{GroupID: globalGroup.ID, RepoID: sourceRepo.ID})

	transferredRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	assert.EqualValues(t, 1, transferredRepo.OwnerID) // repo_transfer.yml id=1
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: 3}).UseOwnerSSHKey)
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &repo_model.PushMirror{RepoID: 3, RemoteName: "ssh"}).UseOwnerSSHKey)
	unittest.AssertNotExistsBean(t, &repo_model.RepoTransfer{ID: 1})
	unittest.AssertCount(t, &actions_model.ActionScopedWorkflowSource{SourceRepoID: 3}, 1)
	unittest.AssertCountByCond(t, "action_scoped_workflow_source", builder.Eq{"owner_id": 0, "source_repo_id": 3}, 1)

	exist, err := git.IsRepositoryExist(t.Context(), sourceRepoBak)
	assert.NoError(t, err)
	assert.False(t, exist)
	exist, err = git.IsRepositoryExist(t.Context(), transferredRepo)
	assert.NoError(t, err)
	assert.True(t, exist)
	test.NewFileHelper(gitrepo.RepoLocalPath(transferredRepo)).AssertExists(t, "git-daemon-export-ok", false)
	unittest.AssertExistsAndLoadBean(t, &activities_model.Action{
		OpType:    activities_model.ActionTransferRepo,
		ActUserID: 1,
		RepoID:    3,
		Content:   "org3/repo3",
	})

	unittest.CheckConsistencyFor(t, &repo_model.Repository{}, &user_model.User{}, &organization.Team{})
}

func TestStartRepositoryTransferSetPermission(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	recipient := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	assert.NoError(t, repo.LoadOwner(t.Context()))

	// the recipient doesn't have permission to access the repo
	hasAccess, err := access_model.HasAnyUnitAccess(t.Context(), recipient.ID, repo)
	assert.NoError(t, err)
	assert.False(t, hasAccess)

	for name, newOwner := range map[string]*user_model.User{
		"RevokeAccessAfterRejection": recipient,
		"RevokeAccessAfterCancel":    recipient,
		"RevokeOrgAccessAfterCancel": unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 6}),
	} {
		t.Run(name, func(t *testing.T) {
			repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
			assert.NoError(t, repo.LoadOwner(t.Context()))
			assert.NoError(t, StartRepositoryTransfer(t.Context(), doer, newOwner, repo, nil))
			hasAccess, err = access_model.HasAnyUnitAccess(t.Context(), recipient.ID, repo)
			assert.NoError(t, err)
			assert.True(t, hasAccess)
			if name == "RevokeAccessAfterRejection" {
				assert.NoError(t, RejectRepositoryTransfer(t.Context(), repo, recipient))
			} else {
				transfer, err := repo_model.GetPendingRepositoryTransfer(t.Context(), repo)
				assert.NoError(t, err)
				assert.NoError(t, CancelRepositoryTransfer(t.Context(), transfer, doer))
			}
			hasAccess, err = access_model.HasAnyUnitAccess(t.Context(), recipient.ID, repo)
			assert.NoError(t, err)
			assert.False(t, hasAccess)
		})
	}
	t.Run("KeepOriginAccessOnStop", func(t *testing.T) {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
		assert.NoError(t, repo.LoadOwner(t.Context()))
		assert.NoError(t, AddOrUpdateCollaborator(t.Context(), repo, recipient, perm.AccessModeWrite))
		assert.NoError(t, StartRepositoryTransfer(t.Context(), doer, recipient, repo, nil))
		assert.NoError(t, RejectRepositoryTransfer(t.Context(), repo, recipient))
		collaboration, err := repo_model.GetCollaboration(t.Context(), repo.ID, recipient.ID)
		assert.NoError(t, err)
		assert.Equal(t, perm.AccessModeWrite, collaboration.Mode)
		assert.NoError(t, DeleteCollaboration(t.Context(), repo, recipient))
	})
	t.Run("KeepNonReadAccessOnStop", func(t *testing.T) {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
		assert.NoError(t, repo.LoadOwner(t.Context()))
		assert.NoError(t, StartRepositoryTransfer(t.Context(), doer, recipient, repo, nil))
		transfer, err := repo_model.GetPendingRepositoryTransfer(t.Context(), repo)
		assert.NoError(t, err)
		assert.NoError(t, AddOrUpdateCollaborator(t.Context(), repo, recipient, perm.AccessModeWrite))
		assert.NoError(t, CancelRepositoryTransfer(t.Context(), transfer, doer))
		collaboration, err := repo_model.GetCollaboration(t.Context(), repo.ID, recipient.ID)
		assert.NoError(t, err)
		assert.Equal(t, perm.AccessModeWrite, collaboration.Mode)
	})
	unittest.CheckConsistencyFor(t, &repo_model.Repository{}, &user_model.User{}, &organization.Team{})
}

func TestRepositoryTransfer(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})

	transfer, err := repo_model.GetPendingRepositoryTransfer(t.Context(), repo)
	assert.NoError(t, err)
	assert.NotNil(t, transfer)

	// Cancel transfer
	assert.NoError(t, CancelRepositoryTransfer(t.Context(), transfer, doer))

	transfer, err = repo_model.GetPendingRepositoryTransfer(t.Context(), repo)
	assert.Error(t, err)
	assert.Nil(t, transfer)
	assert.True(t, repo_model.IsErrNoPendingTransfer(err))

	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	assert.NoError(t, repo_model.CreatePendingRepositoryTransfer(t.Context(), doer, user2, repo.ID, nil, false))

	transfer, err = repo_model.GetPendingRepositoryTransfer(t.Context(), repo)
	assert.NoError(t, err)
	assert.NoError(t, transfer.LoadAttributes(t.Context()))
	assert.Equal(t, "user2", transfer.Recipient.Name)

	org6 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	// Only transfer can be started at any given time
	err = repo_model.CreatePendingRepositoryTransfer(t.Context(), doer, org6, repo.ID, nil, false)
	assert.Error(t, err)
	assert.True(t, repo_model.IsErrRepoTransferInProgress(err))

	repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	// Unknown user, transfer non-existent transfer repo id = 2
	err = repo_model.CreatePendingRepositoryTransfer(t.Context(), doer, &user_model.User{ID: 1000, LowerName: "user1000"}, repo2.ID, nil, false)
	assert.Error(t, err)

	// Reject transfer
	err = RejectRepositoryTransfer(t.Context(), repo2, doer)
	assert.True(t, repo_model.IsErrNoPendingTransfer(err))
}

// Test transfer rejections
func TestRepositoryTransferRejection(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	// Set limit to 0 repositories so no repositories can be transferred
	defer test.MockVariableValue(&setting.Repository.MaxCreationLimit, 0)()
	defer test.MockVariableValue(&setting.Repository.UserMaxCreationLimit, 0)()
	defer test.MockVariableValue(&setting.Repository.OrgMaxCreationLimit, 0)()

	// Admin case
	doerAdmin := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})

	transfer, err := repo_model.GetPendingRepositoryTransfer(t.Context(), repo)
	require.NoError(t, err)
	require.NotNil(t, transfer)
	require.NoError(t, transfer.LoadRecipient(t.Context()))

	require.True(t, doerAdmin.CanCreateRepoIn(transfer.Recipient)) // admin is not subject to limits

	// Administrator should not be affected by the limits so transfer should be successful
	assert.NoError(t, AcceptTransferOwnership(t.Context(), repo, doerAdmin))

	// Non admin user case
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 10})
	repo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 21})

	transfer, err = repo_model.GetPendingRepositoryTransfer(t.Context(), repo)
	require.NoError(t, err)
	require.NotNil(t, transfer)
	require.NoError(t, transfer.LoadRecipient(t.Context()))

	require.False(t, doer.CanCreateRepoIn(transfer.Recipient)) // regular user is subject to limits

	// Cannot accept because of the limit
	err = AcceptTransferOwnership(t.Context(), repo, doer)
	assert.Error(t, err)
	assert.True(t, IsRepositoryLimitReached(err))
}

func TestTransferOwnershipUnassignsOrgMilestones(t *testing.T) {
	registerNotifier()

	assert.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 10})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32})

	// repo32 has no on-disk repository in the test fixtures, create an empty one for the transfer
	require.NoError(t, repo.LoadOwner(ctx))
	require.NoError(t, git.InitRepositoryLocal(ctx, filepath.Join(setting.RepoRootPath, gitrepo.RepoCodeGitRepoRelativePath(repo.OwnerName, repo.Name)), true, "sha1", ""))

	// an org3 milestone assigned to issue 16 in repo32 (owned by org3)
	milestone := &issues_model.Milestone{OrgID: 3, Name: "org3 transfer milestone"}
	require.NoError(t, issues_model.NewMilestone(ctx, milestone))
	require.NoError(t, issues_model.UpdateIssueCols(ctx, &issues_model.Issue{ID: 16, MilestoneID: milestone.ID}, "milestone_id"))
	require.NoError(t, issues_model.UpdateMilestoneCounters(ctx, milestone.ID))
	stored := unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{ID: milestone.ID})
	require.EqualValues(t, 1, stored.NumIssues)

	// repo32 is transferred to user10 (pending transfer fixture 3)
	require.NoError(t, AcceptTransferOwnership(ctx, repo, doer))

	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 16})
	assert.Zero(t, issue.MilestoneID)
	stored = unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{ID: milestone.ID})
	assert.Zero(t, stored.NumIssues)
}
