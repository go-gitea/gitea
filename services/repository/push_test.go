// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"testing"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	repo_module "gitea.dev/modules/repository"

	"github.com/stretchr/testify/assert"
)

func TestPushQueueRenamedRepository(t *testing.T) {
	unittest.PrepareTestEnv(t)
	update := repo_module.PushUpdateOptions{
		PusherID: 2, PusherName: "user2", RepoID: 1, RepoUserName: "user2", RepoName: "old-name", RefFullName: "refs/tags/v1.1",
		OldCommitID: git.Sha1ObjectFormat.EmptyObjectID().String(), NewCommitID: "65f1bf27bc3bf70f64657658635e66094edbcb4d",
	}
	assert.NoError(t, pushQueueHandleUpdates([]*repo_module.PushUpdateOptions{&update}))

	update.RepoID, update.RepoName = 0, "repo1" // queued by an older version
	assert.NoError(t, pushQueueHandleUpdates([]*repo_module.PushUpdateOptions{&update}))
}
