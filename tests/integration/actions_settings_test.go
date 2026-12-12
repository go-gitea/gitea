// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	actions_model "gitea.dev/models/actions"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestActionsForkPullRequestSettings(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		session := loginUser(t, "user2")
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteUser)
		repo := createActionsTestRepo(t, token, "fork-pr-settings", true)
		require.NotZero(t, repo.ID)
		settingsURL := fmt.Sprintf("/user2/%s/settings/actions/general", repo.Name)
		response := session.MakeRequest(t, NewRequest(t, "GET", settingsURL), http.StatusOK)
		doc := NewHTMLParser(t, response.Body)
		assert.True(t, doc.Find(`input[name="run_fork_pull_request_workflows"]`).Is("[checked]"))
		assert.True(t, doc.Find(`input[name="require_fork_pull_request_approval"]`).Is("[checked]"))
		values := map[string]string{
			"override_fork_pull_request_config":       "true",
			"run_fork_pull_request_workflows":         "true",
			"send_write_tokens_to_fork_pull_requests": "true",
			"send_secrets_to_fork_pull_requests":      "true",
		}
		loginUser(t, "user4").MakeRequest(t, NewRequestWithValues(t, "POST", settingsURL+"/fork_pull_requests", values), http.StatusNotFound)
		session.MakeRequest(t, NewRequestWithValues(t, "POST", settingsURL+"/fork_pull_requests", values), http.StatusSeeOther)
		loaded := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: repo.ID})
		cfg := loaded.MustGetUnit(t.Context(), unit.TypeActions).ActionsConfig()
		assert.True(t, cfg.SendWriteTokensToForkPullRequests)
		assert.True(t, cfg.SendSecretsToForkPullRequests)
		assert.True(t, cfg.SkipForkPullRequestApproval)
		assert.False(t, cfg.DisableForkPullRequestWorkflows)
		response = session.MakeRequest(t, NewRequest(t, "GET", settingsURL), http.StatusOK)
		doc = NewHTMLParser(t, response.Body)
		assert.True(t, doc.Find(`input[name="send_secrets_to_fork_pull_requests"]`).Is("[checked]"))
		session.MakeRequest(t, NewRequestWithValues(t, "POST", settingsURL+"/fork_pull_requests", map[string]string{"override_fork_pull_request_config": "true", "require_fork_pull_request_approval": "true"}), http.StatusSeeOther)
		loaded = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: repo.ID})
		cfg = loaded.MustGetUnit(t.Context(), unit.TypeActions).ActionsConfig()
		assert.True(t, cfg.DisableForkPullRequestWorkflows)
		assert.False(t, cfg.SendWriteTokensToForkPullRequests)
		assert.False(t, cfg.SendSecretsToForkPullRequests)
		assert.False(t, cfg.SkipForkPullRequestApproval)
		publicRepo := createActionsTestRepo(t, token, "fork-pr-settings-public", false)
		publicURL := fmt.Sprintf("/user2/%s/settings/actions/general", publicRepo.Name)
		response = session.MakeRequest(t, NewRequest(t, "GET", publicURL), http.StatusOK)
		require.Empty(t, NewHTMLParser(t, response.Body).Find(`input[name="send_secrets_to_fork_pull_requests"]`).Nodes)
		session.MakeRequest(t, NewRequestWithValues(t, "POST", publicURL+"/fork_pull_requests", values), http.StatusNotFound)
	})
}

func TestActionsForkPullRequestOwnerSettings(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	ctx := t.Context()
	ownerSession := loginUser(t, "user2")
	settingsURL := "/org/org3/settings/actions/general"
	values := map[string]string{
		"update_fork_pull_requests":               "true",
		"send_write_tokens_to_fork_pull_requests": "true",
		"send_secrets_to_fork_pull_requests":      "true",
	}
	loginUser(t, "user4").MakeRequest(t, NewRequestWithValues(t, "POST", settingsURL, values), http.StatusNotFound)
	ownerSession.MakeRequest(t, NewRequestWithValues(t, "POST", settingsURL, values), http.StatusOK)
	ownerCfg, err := actions_model.GetOwnerActionsConfig(ctx, 3)
	require.NoError(t, err)
	assert.Equal(t, repo_model.ForkPullRequestConfig{DisableForkPullRequestWorkflows: true, SendWriteTokensToForkPullRequests: true, SendSecretsToForkPullRequests: true, SkipForkPullRequestApproval: true}, ownerCfg.ForkPullRequests)
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	actionsUnit := &repo_model.RepoUnit{RepoID: repo.ID, Type: unit.TypeActions, Config: &repo_model.ActionsConfig{}}
	require.NoError(t, db.Insert(ctx, actionsUnit))
	repoURL := "/org3/repo3/settings/actions/general"
	response := ownerSession.MakeRequest(t, NewRequest(t, "GET", repoURL), http.StatusOK)
	doc := NewHTMLParser(t, response.Body)
	assert.True(t, doc.Find(`input[name="send_secrets_to_fork_pull_requests"]`).Is("[checked]"))
	assert.True(t, doc.Find("fieldset").Is("[disabled]"))
	assert.True(t, doc.Find(`input[name="run_fork_pull_request_workflows"]`).Is("[disabled]"))
	ownerSession.MakeRequest(t, NewRequestWithValues(t, "POST", repoURL+"/fork_pull_requests", map[string]string{
		"override_fork_pull_request_config":  "true",
		"run_fork_pull_request_workflows":    "true",
		"require_fork_pull_request_approval": "true",
	}), http.StatusSeeOther)
	repo.Units = nil
	cfg, err := actions_model.GetEffectiveForkPullRequestConfig(ctx, repo)
	require.NoError(t, err)
	assert.Equal(t, repo_model.ForkPullRequestConfig{DisableForkPullRequestWorkflows: true}, cfg)
	ownerSession.MakeRequest(t, NewRequestWithValues(t, "POST", repoURL+"/fork_pull_requests", map[string]string{}), http.StatusSeeOther)
	repo.Units = nil
	cfg, err = actions_model.GetEffectiveForkPullRequestConfig(ctx, repo)
	require.NoError(t, err)
	assert.Equal(t, ownerCfg.ForkPullRequests, cfg)
	ownerSession.MakeRequest(t, NewRequestWithValues(t, "POST", settingsURL, map[string]string{
		"update_fork_pull_requests":          "true",
		"run_fork_pull_request_workflows":    "true",
		"require_fork_pull_request_approval": "true",
	}), http.StatusOK)
	ownerSession.MakeRequest(t, NewRequestWithValues(t, "POST", repoURL+"/fork_pull_requests", map[string]string{
		"override_fork_pull_request_config":       "true",
		"run_fork_pull_request_workflows":         "true",
		"send_write_tokens_to_fork_pull_requests": "true",
		"send_secrets_to_fork_pull_requests":      "true",
	}), http.StatusSeeOther)
	repo.Units = nil
	stored := repo.MustGetUnit(ctx, unit.TypeActions).ActionsConfig()
	assert.True(t, stored.OverrideForkPullRequestConfig)
	assert.Equal(t, repo_model.ForkPullRequestConfig{}, stored.ForkPullRequestConfig)
	const label = "Send secrets and variables to workflows from fork pull requests"
	response = ownerSession.MakeRequest(t, NewRequest(t, "GET", settingsURL+"?lang=en-US"), http.StatusOK)
	assert.Contains(t, response.Body.String(), label)
	response = ownerSession.MakeRequest(t, NewRequest(t, "GET", repoURL+"?lang=en-US"), http.StatusOK)
	assert.Contains(t, response.Body.String(), label)
	doc = NewHTMLParser(t, response.Body)
	assert.True(t, doc.Find(`input[name="send_write_tokens_to_fork_pull_requests"]`).Is("[disabled]"))
	assert.True(t, doc.Find(`input[name="send_secrets_to_fork_pull_requests"]`).Is("[disabled]"))
	assert.True(t, doc.Find(`input[name="require_fork_pull_request_approval"]`).Is("[disabled][checked]"))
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
