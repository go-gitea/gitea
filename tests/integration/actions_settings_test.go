// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	actions_model "gitea.dev/models/actions"
	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	unit_model "gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/routers/api/actions"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestActionsArtifactPolicySettings(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		owner := loginUser(t, "user2")
		token := getTokenForLoggedInUser(t, owner, auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteUser)
		repo := createActionsTestRepo(t, token, "artifact-policy", false)
		path := fmt.Sprintf("/user2/%s/settings/actions/general/artifact_policy", repo.Name)
		staleRepo, err := repo_model.GetRepositoryByID(t.Context(), repo.ID)
		require.NoError(t, err)
		staleUnit, err := staleRepo.GetUnit(t.Context(), unit_model.TypeActions)
		require.NoError(t, err)

		other := loginUser(t, "user4")
		other.MakeRequest(t, NewRequestWithValues(t, "POST", path, map[string]string{"disable_artifacts": "on"}), http.StatusNotFound)
		owner.MakeRequest(t, NewRequestWithValues(t, "POST", path, map[string]string{"disable_artifacts": "on"}), http.StatusSeeOther)
		other.MakeRequest(t, NewRequestWithValues(t, "POST", path, map[string]string{}), http.StatusNotFound)

		stored, err := repo_model.GetRepositoryByID(t.Context(), repo.ID)
		require.NoError(t, err)
		assert.False(t, stored.ActionsArtifactsEnabled())
		staleUnit.ActionsConfig().DisableWorkflow("unrelated.yml")
		require.NoError(t, repo_model.UpdateRepoUnitConfig(t.Context(), staleUnit))
		require.NoError(t, repo_service.UpdateRepository(t.Context(), staleRepo, false))

		runner := newMockRunner()
		runner.registerAsRepoRunner(t, "user2", repo.Name, "artifact-policy-runner", []string{"ubuntu-latest"}, false)
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		workflow := "name: Artifact policy\non: push\njobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo test\n"
		path = ".gitea/workflows/artifact-policy.yml"
		opts := getWorkflowCreateFileOptions(user, repo.DefaultBranch, "create "+path, workflow)
		createWorkflowFile(t, token, "user2", repo.Name, path, opts)
		task := runner.fetchTask(t)
		assert.Equal(t, "false", task.Vars["GITEA_ARTIFACTS_ENABLED"])
		actionTask := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionTask{ID: task.Id})
		job := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJob{ID: actionTask.JobID})
		req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact", toProtoJSON(&actions.CreateArtifactRequest{
			Version: 4, Name: "blocked", WorkflowRunBackendId: strconv.FormatInt(job.RunID, 10), WorkflowJobRunBackendId: strconv.FormatInt(job.ID, 10),
		})).AddTokenAuth(task.Context.GetFields()["gitea_runtime_token"].GetStringValue())
		MakeRequest(t, req, http.StatusForbidden)
		owner.MakeRequest(t, NewRequestWithValues(t, "POST", fmt.Sprintf("/user2/%s/settings/actions/general/actions_unit", repo.Name), map[string]string{"enable_actions": "on"}), http.StatusSeeOther)
		req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact", toProtoJSON(&actions.CreateArtifactRequest{
			Version: 4, Name: "blocked-after-unit-save", WorkflowRunBackendId: strconv.FormatInt(job.RunID, 10), WorkflowJobRunBackendId: strconv.FormatInt(job.ID, 10),
		})).AddTokenAuth(task.Context.GetFields()["gitea_runtime_token"].GetStringValue())
		MakeRequest(t, req, http.StatusForbidden)
		v3 := NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/actions_pipeline/_apis/pipelines/workflows/%d/artifacts", job.RunID), getUploadArtifactRequest{
			Name: "blocked",
		}).AddTokenAuth(task.Context.GetFields()["gitea_runtime_token"].GetStringValue())
		MakeRequest(t, v3, http.StatusForbidden)

		policyURL := fmt.Sprintf("/user2/%s/settings/actions/general/artifact_policy", repo.Name)
		owner.MakeRequest(t, NewRequestWithValues(t, "POST", policyURL, map[string]string{}), http.StatusSeeOther)
		req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact", toProtoJSON(&actions.CreateArtifactRequest{
			Version: 4, Name: "allowed", WorkflowRunBackendId: strconv.FormatInt(job.RunID, 10), WorkflowJobRunBackendId: strconv.FormatInt(job.ID, 10),
		})).AddTokenAuth(task.Context.GetFields()["gitea_runtime_token"].GetStringValue())
		MakeRequest(t, req, http.StatusOK)
	})
}

func TestActionsCollaborativeOwner(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		// user2 is the owner of the private "reusable_workflow" repo
		user2Session := loginUser(t, "user2")
		user2Token := getTokenForLoggedInUser(t, user2Session, auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteUser)
		apiReusableWorkflowRepo := createActionsTestRepo(t, user2Token, "reusable_workflow", true)
		reusableWorkflowRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: apiReusableWorkflowRepo.ID})

		// user4 is the owner of the private caller repo
		user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
		user4Session := loginUser(t, user4.Name)
		user4Token := getTokenForLoggedInUser(t, user4Session, auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteUser)
		apiCallerRepo := createActionsTestRepo(t, user4Token, "caller_workflow", true)
		callerRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: apiCallerRepo.ID})

		// create a mock runner for caller
		runner := newMockRunner()
		runner.registerAsRepoRunner(t, callerRepo.OwnerName, callerRepo.Name, "mock-runner", []string{"ubuntu-latest"}, false)

		// init the workflow for caller
		wfTreePath := ".gitea/workflows/test_collaborative_owner.yml"
		wfFileContent := `name: Test Collaborative Owner
on: push
jobs:
  job1:
    runs-on: ubuntu-latest
    steps:
      - run: echo 'test collaborative owner'
`
		opts := getWorkflowCreateFileOptions(user4, callerRepo.DefaultBranch, "create "+wfTreePath, wfFileContent)
		createWorkflowFile(t, user4Token, callerRepo.OwnerName, callerRepo.Name, wfTreePath, opts)

		// fetch the task and get its token
		task := runner.fetchTask(t)
		taskToken := task.Secrets["GITEA_TOKEN"]
		assert.NotEmpty(t, taskToken)

		// prepare for clone
		dstPath := t.TempDir()
		u.Path = fmt.Sprintf("%s/%s.git", "user2", "reusable_workflow")
		u.User = url.UserPassword("gitea-actions", taskToken)

		// the git clone will fail
		doGitCloneFail(u)(t)

		// add user10 to the list of collaborative owners
		req := NewRequestWithValues(t, "POST", fmt.Sprintf("/%s/%s/settings/actions/general/collaborative_owner/add", reusableWorkflowRepo.OwnerName, reusableWorkflowRepo.Name), map[string]string{
			"collaborative_owner": user4.Name,
		})
		user2Session.MakeRequest(t, req, http.StatusOK)

		// the git clone will be successful
		doGitClone(dstPath, u)(t)

		// remove user10 from the list of collaborative owners
		req = NewRequest(t, "POST", fmt.Sprintf("/%s/%s/settings/actions/general/collaborative_owner/delete?id=%d", reusableWorkflowRepo.OwnerName, reusableWorkflowRepo.Name, user4.ID))
		user2Session.MakeRequest(t, req, http.StatusOK)

		// the git clone will fail
		doGitCloneFail(u)(t)
	})
}
