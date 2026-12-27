// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package task

import (
	"testing"

	admin_model "gitea.dev/models/admin"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/structs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFinishedMigrationDoesNotRunAgain(t *testing.T) {
	unittest.PrepareTestEnv(t)
	repo := &repo_model.Repository{ID: 1, Status: repo_model.RepositoryPendingTransfer}
	require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), repo, "status"))
	task := &admin_model.Task{DoerID: 2, OwnerID: 2, RepoID: repo.ID, Type: structs.TaskTypeMigrateRepo, Status: structs.TaskStatusFinished, PayloadContent: "{}"}
	require.NoError(t, db.Insert(t.Context(), task))

	require.NoError(t, RetryMigrateTask(t.Context(), repo.ID))
	unittest.AssertExistsAndLoadBean(t, &admin_model.Task{ID: task.ID, Status: structs.TaskStatusFinished})

	task.Status = structs.TaskStatusQueued // e.g.: queued before the migration was finished by another run
	assert.NoError(t, runMigrateTask(t.Context(), task))
}
