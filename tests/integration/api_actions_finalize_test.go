// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	actions_model "gitea.dev/models/actions"
	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIFinalizeWorkflowRun(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	session := loginUser(t, user.Name)
	writeToken := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	readToken := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadRepository)
	base := fmt.Sprintf("/api/v1/repos/%s/actions/runs/795", repo.FullName())
	run, err := actions_model.GetRunByRepoAndID(t.Context(), repo.ID, 795)
	require.NoError(t, err)
	require.True(t, run.Status.IsDone())
	seedTaskLogs(t, 53, "retained after finalization")
	logsBefore := MakeRequest(t, NewRequest(t, "GET", base+"/logs").AddTokenAuth(writeToken), http.StatusOK)
	assert.Contains(t, finalizationLogContents(t, logsBefore.Body.Bytes()), "retained after finalization")
	url := fmt.Sprintf("%s/finalize?expected_attempt_id=%d", base, run.LatestAttemptID)
	MakeRequest(t, NewRequest(t, "POST", url).AddTokenAuth(readToken), http.StatusForbidden)
	MakeRequest(t, NewRequest(t, "POST", base+"/finalize").AddTokenAuth(writeToken), http.StatusBadRequest)
	MakeRequest(t, NewRequest(t, "POST", base+"/finalize?expected_attempt_id=999999").AddTokenAuth(writeToken), http.StatusConflict)
	MakeRequest(t, NewRequest(t, "POST", url).AddTokenAuth(writeToken), http.StatusNoContent)
	got := DecodeJSON(t, MakeRequest(t, NewRequest(t, "GET", base).AddTokenAuth(readToken), http.StatusOK), &api.ActionWorkflowRun{})
	assert.True(t, got.Finalized)
	assert.Equal(t, run.LatestAttemptID, got.LatestAttemptID)
	for _, path := range []string{"/rerun", "/rerun-failed-jobs", "/jobs/198/rerun"} {
		resp := MakeRequest(t, NewRequest(t, "POST", base+path).AddTokenAuth(writeToken), http.StatusBadRequest)
		assert.Contains(t, resp.Body.String(), "finalized", "rerun endpoint %s must explain why it cannot run", path)
	}
	logsAfter := MakeRequest(t, NewRequest(t, "GET", base+"/logs").AddTokenAuth(writeToken), http.StatusOK)
	assert.Contains(t, finalizationLogContents(t, logsAfter.Body.Bytes()), "retained after finalization")
}

func finalizationLogContents(t *testing.T, data []byte) string {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	var contents string
	for _, file := range archive.File {
		reader, err := file.Open()
		require.NoError(t, err)
		data, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.NoError(t, reader.Close())
		contents += string(data)
	}
	return contents
}

func TestAPIFinalizeRacesRerun(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	token := getTokenForLoggedInUser(t, loginUser(t, user.Name), auth_model.AccessTokenScopeWriteRepository)
	for _, jobID := range []int64{198, 199} {
		job := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJob{ID: jobID})
		job.WorkflowPayload = minimalConcurrentWorkflowPayload(job.JobID)
		_, err := actions_model.UpdateRunJob(t.Context(), job, nil, "workflow_payload")
		require.NoError(t, err)
	}
	base := fmt.Sprintf("/api/v1/repos/%s/actions/runs/795", repo.FullName())
	finalize := NewRequest(t, "POST", base+"/finalize?expected_attempt_id=0").AddTokenAuth(token).Request
	rerun := NewRequest(t, "POST", base+"/rerun").AddTokenAuth(token).Request
	finalResponse, rerunResponse := httptest.NewRecorder(), httptest.NewRecorder()
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); <-start; testWebRoutes.ServeHTTP(finalResponse, finalize) }()
	go func() { defer wg.Done(); <-start; testWebRoutes.ServeHTTP(rerunResponse, rerun) }()
	close(start)
	wg.Wait()
	finalized, retried := finalResponse.Code == http.StatusNoContent, rerunResponse.Code == http.StatusCreated
	require.NotEqual(t, finalized, retried, "finalize=%d %s rerun=%d %s", finalResponse.Code, finalResponse.Body, rerunResponse.Code, rerunResponse.Body)
	run, err := actions_model.GetRunByRepoAndID(t.Context(), repo.ID, 795)
	require.NoError(t, err)
	assert.Equal(t, finalized, run.IsFinalized)
	if retried {
		assert.NotZero(t, run.LatestAttemptID)
	}
}

func TestAPIFinalizeRejectsAcceptedRerun(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	token := getTokenForLoggedInUser(t, loginUser(t, user.Name), auth_model.AccessTokenScopeWriteRepository)
	for _, jobID := range []int64{198, 199} {
		job := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJob{ID: jobID})
		job.WorkflowPayload = minimalConcurrentWorkflowPayload(job.JobID)
		_, err := actions_model.UpdateRunJob(t.Context(), job, nil, "workflow_payload")
		require.NoError(t, err)
	}
	base := fmt.Sprintf("/api/v1/repos/%s/actions/runs/795", repo.FullName())
	MakeRequest(t, NewRequest(t, "POST", base+"/rerun").AddTokenAuth(token), http.StatusCreated)
	run, err := actions_model.GetRunByRepoAndID(t.Context(), repo.ID, 795)
	require.NoError(t, err)
	require.NotZero(t, run.LatestAttemptID)
	MakeRequest(t, NewRequest(t, "POST", base+"/finalize?expected_attempt_id=0").AddTokenAuth(token), http.StatusConflict)
	url := fmt.Sprintf("%s/finalize?expected_attempt_id=%d", base, run.LatestAttemptID)
	MakeRequest(t, NewRequest(t, "POST", url).AddTokenAuth(token), http.StatusBadRequest)
	run, err = actions_model.GetRunByRepoAndID(t.Context(), repo.ID, 795)
	require.NoError(t, err)
	assert.False(t, run.IsFinalized)
}
