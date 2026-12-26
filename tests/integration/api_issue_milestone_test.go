// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

func TestAPIIssuesMilestone(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	milestone := unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{ID: 1})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: milestone.RepoID})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	assert.Equal(t, int64(1), int64(milestone.NumIssues))
	assert.Equal(t, structs.StateOpen, milestone.State())

	session := loginUser(t, owner.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteIssue)

	// update values of issue
	milestoneState := "closed"

	urlStr := fmt.Sprintf("/api/v1/repos/%s/%s/milestones/%d", owner.Name, repo.Name, milestone.ID)
	req := NewRequestWithJSON(t, "PATCH", urlStr, structs.EditMilestoneOption{
		Title: "   ",
		State: &milestoneState,
	}).AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	apiMilestone := DecodeJSON(t, resp, &structs.Milestone{})
	assert.Equal(t, milestone.Name, apiMilestone.Title)
	assert.EqualValues(t, "closed", apiMilestone.State)
	assert.NotNil(t, apiMilestone.Deadline, "an omitted due_on keeps the due date")

	req = NewRequest(t, "GET", urlStr).
		AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	apiMilestone2 := DecodeJSON(t, resp, &structs.Milestone{})
	assert.EqualValues(t, "closed", apiMilestone2.State)

	req = NewRequestWithJSON(t, "PATCH", urlStr, map[string]any{"state": "Closed"}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusUnprocessableEntity)
	req = NewRequestWithJSON(t, "PATCH", urlStr, map[string]any{"state": ""}).AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	assert.Equal(t, structs.StateClosed, DecodeJSON(t, resp, &structs.Milestone{}).State)

	for _, dueOn := range []any{"", nil} {
		req = NewRequestWithJSON(t, "PATCH", urlStr, map[string]any{"due_on": dueOn}).AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		assert.Nil(t, DecodeJSON(t, resp, &structs.Milestone{}).Deadline)
	}

	milestonesURL := fmt.Sprintf("/api/v1/repos/%s/%s/milestones", owner.Name, repo.Name)
	req = NewRequestWithJSON(t, "POST", milestonesURL, structs.CreateMilestoneOption{Title: "   "}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusUnprocessableEntity)

	req = NewRequestWithJSON(t, "POST", milestonesURL, structs.CreateMilestoneOption{
		Title:       "wow",
		Description: "closed one",
		State:       "closed",
	}).AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusCreated)
	apiMilestone = DecodeJSON(t, resp, &structs.Milestone{})
	assert.Equal(t, "wow", apiMilestone.Title)
	assert.Equal(t, structs.StateClosed, apiMilestone.State)
	assert.Nil(t, apiMilestone.Deadline)

	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/%s/milestones?state=%s", owner.Name, repo.Name, "all")).
		AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	apiMilestones := DecodeJSON(t, resp, []structs.Milestone{})
	assert.Len(t, apiMilestones, 4)
	assert.Nil(t, apiMilestones[0].Deadline)

	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/%s/milestones/%s", owner.Name, repo.Name, apiMilestones[2].Title)).
		AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	apiMilestone = DecodeJSON(t, resp, &structs.Milestone{})
	assert.Equal(t, apiMilestones[2], *apiMilestone)

	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/%s/milestones?state=%s&name=%s", owner.Name, repo.Name, "all", "milestone2")).
		AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	apiMilestones = DecodeJSON(t, resp, []structs.Milestone{})
	assert.Len(t, apiMilestones, 1)
	assert.Equal(t, int64(2), apiMilestones[0].ID)

	req = NewRequest(t, "DELETE", fmt.Sprintf("/api/v1/repos/%s/%s/milestones/%d", owner.Name, repo.Name, apiMilestone.ID)).
		AddTokenAuth(token)
	MakeRequest(t, req, http.StatusNoContent)
}
