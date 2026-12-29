// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package task

import (
	"testing"

	admin_model "gitea.dev/models/admin"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/structs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m, &unittest.TestOptions{SkipRepoFixtures: true})
}

func TestFinishedMigrationDoesNotRunAgain(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	repo := &repo_model.Repository{ID: 1, Status: repo_model.RepositoryPendingTransfer}
	require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), repo, "status"))
	task := &admin_model.Task{RepoID: repo.ID, Type: structs.TaskTypeMigrateRepo, Status: structs.TaskStatusFinished, PayloadContent: "{}"}
	require.NoError(t, admin_model.CreateTask(t.Context(), task))

	require.NoError(t, RetryMigrateTask(t.Context(), repo.ID))
	unittest.AssertExistsAndLoadBean(t, &admin_model.Task{ID: task.ID, Status: structs.TaskStatusFinished})

	task.Status = structs.TaskStatusQueued
	assert.NoError(t, runMigrateTask(t.Context(), task))
}
