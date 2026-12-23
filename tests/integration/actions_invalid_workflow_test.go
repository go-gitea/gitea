// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	actions_model "gitea.dev/models/actions"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/commitstatus"
	"gitea.dev/modules/json"
	api "gitea.dev/modules/structs"
	"gitea.dev/routers/web/repo/actions"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestActionsInvalidWorkflowPush(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		session := loginUser(t, user.Name)
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteUser)
		for _, testCase := range []struct {
			name       string
			content    string
			wantErrors []string
		}{
			{"expression", "on: push\nrun-name: '${{ github.ref'\njobs: {check: {runs-on: ubuntu-latest, if: unknown.x}}\n", []string{"Unrecognized named-value: &#39;unknown&#39;", "unclosed expression"}},
			{"trigger", "on:\njobs: {check: {runs-on: ubuntu-latest, steps: [{run: echo hello}]}}\n", []string{"invalid event"}},
		} {
			t.Run(testCase.name, func(t *testing.T) {
				repo := createActionsTestRepo(t, token, "invalid-workflow-"+testCase.name, false)
				createWorkflowFile(t, token, user.Name, repo.Name, ".gitea/workflows/invalid.yml",
					getWorkflowCreateFileOptions(user, repo.DefaultBranch, "invalid workflow", testCase.content))

				runs, err := db.Find[actions_model.ActionRun](t.Context(), actions_model.FindRunOptions{RepoID: repo.ID})
				require.NoError(t, err)
				require.Len(t, runs, 1)
				run := runs[0]
				assert.Equal(t, actions_model.StatusFailure, run.Status)

				statuses, err := git_model.GetLatestCommitStatus(t.Context(), repo.ID, run.CommitSHA, db.ListOptionsAll)
				require.NoError(t, err)
				require.Len(t, statuses, 1)
				assert.Equal(t, commitstatus.CommitStatusFailure, statuses[0].State)

				view := session.MakeRequest(t, NewRequest(t, "POST", fmt.Sprintf("/%s/%s/actions/runs/%d", user.Name, repo.Name, run.ID)), http.StatusOK)
				var viewResponse actions.ViewResponse
				require.NoError(t, json.Unmarshal(view.Body.Bytes(), &viewResponse))
				assert.Empty(t, viewResponse.State.Run.Jobs)
				require.Len(t, viewResponse.State.Run.JobSummaries, 1)
				assert.Equal(t, "invalid.yml", viewResponse.State.Run.JobSummaries[0].JobName)
				assert.Contains(t, string(viewResponse.State.Run.JobSummaries[0].SummaryHTML), "Invalid workflow file: invalid.yml")
				actionsPage := session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/%s/%s/actions", user.Name, repo.Name)), http.StatusOK)
				filePage := session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/%s/%s/src/branch/%s/.gitea/workflows/invalid.yml", user.Name, repo.Name, repo.DefaultBranch)), http.StatusOK)
				for _, wantError := range testCase.wantErrors {
					assert.Contains(t, string(viewResponse.State.Run.JobSummaries[0].SummaryHTML), wantError)
					assert.Contains(t, actionsPage.Body.String(), wantError)
					assert.Contains(t, filePage.Body.String(), wantError)
				}

				session.MakeRequest(t, NewRequest(t, "POST", fmt.Sprintf("/%s/%s/actions/runs/%d/rerun", user.Name, repo.Name, run.ID)), http.StatusBadRequest)
			})
		}

		t.Run("limit", func(t *testing.T) { // only reported for the events that trigger the workflow
			repo := createActionsTestRepo(t, token, "invalid-workflow-limit", false)
			content := "on: pull_request\njobs:\n"
			for i := range actions_model.MaxJobNumPerRun + 1 {
				content += fmt.Sprintf("  job%d: {name: '${{ github.ref }}', runs-on: ubuntu-latest, steps: [{run: echo}]}\n", i)
			}
			opts := getWorkflowCreateFileOptions(user, repo.DefaultBranch, "too many jobs", content)
			opts.NewBranchName = "limit"
			createWorkflowFile(t, token, user.Name, repo.Name, ".gitea/workflows/invalid.yml", opts)
			unittest.AssertNotExistsBean(t, &actions_model.ActionRun{RepoID: repo.ID})

			testPullCreateDirectly(t, session, createPullRequestOptions{
				BaseRepoOwner: user.Name, BaseRepoName: repo.Name, BaseBranch: repo.DefaultBranch, HeadBranch: "limit", Title: "too many jobs",
			})
			run := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRun{RepoID: repo.ID})
			assert.Equal(t, actions_model.StatusFailure, run.Status)
			summary := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJobSummary{RunID: run.ID})
			assert.Contains(t, summary.Content, "exceeds the maximum of 256 jobs")
		})

		t.Run("long tag name", func(t *testing.T) {
			repo := createActionsTestRepo(t, token, "long-tag-name", false)
			createWorkflowFile(t, token, user.Name, repo.Name, ".gitea/workflows/tag.yml",
				getWorkflowCreateFileOptions(user, repo.DefaultBranch, "tag workflow", "on: {push: {tags: ['**']}}\njobs: {check: {runs-on: ubuntu-latest, steps: [{run: echo}]}}\n"))
			for _, tagName := range []string{strings.Repeat("a", 200), strings.Repeat("b", 200) + "/" + strings.Repeat("b", 200)} {
				MakeRequest(t, NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/repos/%s/%s/tags", user.Name, repo.Name), &api.CreateTagOption{TagName: tagName}).AddTokenAuth(token), http.StatusCreated)
			}
			unittest.AssertCount(t, &actions_model.ActionRun{RepoID: repo.ID}, 1) // no run for the name that doesn't fit into the database
		})
	})
}
