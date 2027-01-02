// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/unittest"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIOrgMilestones(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// user2 is an owner of org3
	session := loginUser(t, "user2")
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteOrganization)
	urlStr := "/api/v1/orgs/org3/milestones"

	// create
	req := NewRequestWithJSON(t, "POST", urlStr, api.CreateMilestoneOption{
		Title:       "org milestone",
		Description: "for all repos of the org",
	}).AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusCreated)
	created := DecodeJSON(t, resp, &api.Milestone{})
	assert.Equal(t, "org milestone", created.Title)
	assert.Equal(t, api.StateOpen, created.State)
	require.Positive(t, created.ID)

	// the milestone is stored in the organization scope, not in a repository
	stored := unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{ID: created.ID})
	assert.EqualValues(t, 3, stored.OrgID)
	assert.Zero(t, stored.RepoID)

	// list and get
	req = NewRequest(t, "GET", urlStr).AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	milestones := DecodeJSON(t, resp, &[]*api.Milestone{})
	require.Len(t, *milestones, 1)
	assert.Equal(t, created.ID, (*milestones)[0].ID)

	itemURL := fmt.Sprintf("%s/%d", urlStr, created.ID)
	req = NewRequest(t, "GET", itemURL).AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	assert.Equal(t, "org milestone", DecodeJSON(t, resp, &api.Milestone{}).Title)

	// edit: rename and close
	closedState := string(api.StateClosed)
	newTitle := "org milestone v2"
	req = NewRequestWithJSON(t, "PATCH", itemURL, api.EditMilestoneOption{
		Title: newTitle,
		State: &closedState,
	}).AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	edited := DecodeJSON(t, resp, &api.Milestone{})
	assert.Equal(t, "org milestone v2", edited.Title)
	assert.Equal(t, api.StateClosed, edited.State)

	// a non-owner cannot create organization milestones
	otherSession := loginUser(t, "user5")
	otherToken := getTokenForLoggedInUser(t, otherSession, auth_model.AccessTokenScopeWriteOrganization)
	req = NewRequestWithJSON(t, "POST", urlStr, api.CreateMilestoneOption{
		Title: "not allowed",
	}).AddTokenAuth(otherToken)
	MakeRequest(t, req, http.StatusForbidden)

	// delete
	req = NewRequest(t, "DELETE", itemURL).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusNoContent)
	req = NewRequest(t, "GET", itemURL).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusNotFound)
}

func TestAPIOrgMilestoneAssignToRepoIssue(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// org milestone of org3, issue 6 lives in repo3 which belongs to org3
	milestone := &issues_model.Milestone{OrgID: 3, Name: "org3 release"}
	require.NoError(t, issues_model.NewMilestone(t.Context(), milestone))

	session := loginUser(t, "user2")
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteIssue)

	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 6})
	urlStr := fmt.Sprintf("/api/v1/repos/org3/repo3/issues/%d", issue.Index)
	req := NewRequestWithJSON(t, "PATCH", urlStr, api.EditIssueOption{
		Milestone: &milestone.ID,
	}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusCreated)

	req = NewRequest(t, "GET", urlStr).AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	apiIssue := DecodeJSON(t, resp, &api.Issue{})
	require.NotNil(t, apiIssue.Milestone)
	assert.Equal(t, milestone.ID, apiIssue.Milestone.ID)
}
