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
	update := repo_module.PushUpdateOptions{RepoID: 1, RepoUserName: "user2", RepoName: "old-name", RefFullName: git.NotesRef}
	assert.NoError(t, pushQueueHandleUpdates([]*repo_module.PushUpdateOptions{&update}))

	update.RepoID, update.RepoName = 0, "repo1"
	assert.NoError(t, pushQueueHandleUpdates([]*repo_module.PushUpdateOptions{&update}))
}
