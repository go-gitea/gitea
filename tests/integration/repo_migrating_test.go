// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRepoBeingCreatedWithoutMigrateTask covers a repository which is being created without a migration task,
// e.g. by "gitea restore-repo": it must not be reported as failed, and must not offer the "delete" button.
func TestRepoBeingCreatedWithoutMigrateTask(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	repo := &repo_model.Repository{ID: 1, Status: repo_model.RepositoryBeingMigrated}
	require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), repo, "status"))

	session := loginUser(t, "user2") // owner of user2/repo1
	resp := session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1"), http.StatusOK)
	htmlDoc := NewHTMLParser(t, resp.Body)
	assert.Equal(t, 1, htmlDoc.doc.Find("#repo_migrating").Length())
	progress := htmlDoc.doc.Find("#repo_migrating_progress")
	assert.Contains(t, progress.Text(), "This repository is being migrated")
	assert.False(t, progress.HasClass("tw-hidden"))
	assert.True(t, htmlDoc.doc.Find("#repo_migrating_failed").HasClass("tw-hidden"))
	assert.Zero(t, htmlDoc.doc.Find(`[data-modal="#delete-repo-modal"]`).Length(), "must not offer to delete a repository which may still be being created")
	assert.Zero(t, htmlDoc.doc.Find(`[data-modal="#cancel-repo-modal"]`).Length(), "there is no task to cancel")

	// still being created: the status checker keeps polling
	session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/-/migrate/status"), http.StatusNotFound)

	// once the repository is ready, the status checker is told it has finished so the page reloads
	repo.Status = repo_model.RepositoryReady
	require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), repo, "status"))
	resp = session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/-/migrate/status"), http.StatusOK)
	data := DecodeJSON(t, resp, map[string]any{})
	assert.EqualValues(t, structs.TaskStatusFinished, data["status"])
}
