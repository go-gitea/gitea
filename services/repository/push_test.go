// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"testing"

	"gitea.dev/models/unittest"
	repo_module "gitea.dev/modules/repository"

	"github.com/stretchr/testify/assert"
)

func TestPushQueueRenamedRepository(t *testing.T) {
	unittest.PrepareTestEnv(t)
	update := repo_module.PushUpdateOptions{RepoID: 1, RepoUserName: "user2", RepoName: "old-name", RefFullName: "refs/notes/commits"}
	assert.NoError(t, pushQueueHandleUpdates([]*repo_module.PushUpdateOptions{&update}))

	update.RepoID, update.RepoName = 0, "repo1"
	assert.NoError(t, pushQueueHandleUpdates([]*repo_module.PushUpdateOptions{&update}))
}
