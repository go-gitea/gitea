// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"sync"
	"testing"

	activities_model "gitea.dev/models/activities"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/json"
	"gitea.dev/modules/queue"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	notify_service "gitea.dev/services/notify"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type pushCommitsCaptureNotifier struct {
	notify_service.NullNotifier
	mu sync.Mutex
	fn func(commits *repo_module.PushCommits)
}

func (n *pushCommitsCaptureNotifier) PushCommits(_ context.Context, _ *user_model.User, _ *repo_model.Repository, _ *repo_module.PushUpdateOptions, commits *repo_module.PushCommits) {
	n.mu.Lock()
	fn := n.fn
	n.mu.Unlock()
	if fn != nil {
		fn(commits)
	}
}

var (
	pushCaptureOnce     sync.Once
	pushCaptureNotifier = &pushCommitsCaptureNotifier{}
)

func registerPushCaptureNotifier() {
	pushCaptureOnce.Do(func() {
		notify_service.RegisterNotifier(pushCaptureNotifier)
	})
}

func TestPushQueueHandleUpdatesRetainsAllCommitsAboveFeedLimit(t *testing.T) {
	registerNotifier()
	registerPushCaptureNotifier()
	unittest.PrepareTestEnv(t)

	defer test.MockVariableValue(&setting.UI.FeedMaxCommitNum, 1)()
	defer test.MockVariableValue(&licenseUpdaterQueue, queue.CreateUniqueQueue(t.Context(), "repo_license_updater_test", func(_ ...*LicenseUpdaterOptions) []*LicenseUpdaterOptions { return nil }))()

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 16})
	require.NoError(t, repo.LoadOwner(t.Context()))
	pusher := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	var captured *repo_module.PushCommits
	pushCaptureNotifier.mu.Lock()
	pushCaptureNotifier.fn = func(commits *repo_module.PushCommits) {
		captured = commits
	}
	pushCaptureNotifier.mu.Unlock()
	t.Cleanup(func() {
		pushCaptureNotifier.mu.Lock()
		pushCaptureNotifier.fn = nil
		pushCaptureNotifier.mu.Unlock()
	})

	err := pushQueueHandleUpdates([]*repo_module.PushUpdateOptions{{
		PusherID:     pusher.ID,
		PusherName:   pusher.Name,
		RepoUserName: repo.OwnerName,
		RepoName:     repo.Name,
		RefFullName:  git.RefName("refs/heads/master"),
		OldCommitID:  "5099b81332712fe655e34e8dd63574f503f61811",
		NewCommitID:  "69554a64c1e6030f051e5c3f94bfbd773cd6a324",
	}})
	require.NoError(t, err)
	require.NotNil(t, captured)

	// Notifier receives all commits above FEED_MAX_COMMIT_NUM without upstream truncation.
	assert.Equal(t, 2, captured.Len)
	assert.Len(t, captured.Commits, 2)

	// Feed entry still respects FEED_MAX_COMMIT_NUM=1.
	action := unittest.AssertExistsAndLoadBean(t, &activities_model.Action{
		OpType: activities_model.ActionCommitRepo,
		RepoID: repo.ID,
	})
	var stored repo_module.PushCommits
	require.NoError(t, json.Unmarshal([]byte(action.Content), &stored))
	assert.Equal(t, 2, stored.Len)
	assert.Len(t, stored.Commits, 1)
}
