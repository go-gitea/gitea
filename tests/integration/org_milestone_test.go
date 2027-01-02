// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"testing"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/unittest"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrgMilestones(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	milestone := &issues_model.Milestone{OrgID: 3, Name: "org3 web milestone"}
	require.NoError(t, issues_model.NewMilestone(t.Context(), milestone))

	// the list page is public for a public organization and shows the milestone
	resp := MakeRequest(t, NewRequest(t, "GET", "/org3/-/milestones"), http.StatusOK)
	assert.Contains(t, resp.Body.String(), "org3 web milestone")

	// the detail page lists issues across the organization's repositories:
	// issue 6 is in repo3 (owned by org3)
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 6})
	err := issues_model.UpdateIssueCols(t.Context(), &issues_model.Issue{ID: issue.ID, MilestoneID: milestone.ID}, "milestone_id")
	require.NoError(t, err)
	require.NoError(t, issues_model.UpdateMilestoneCounters(t.Context(), milestone.ID))

	resp = MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/org3/-/milestones/%d", milestone.ID)), http.StatusOK)
	assert.Contains(t, resp.Body.String(), "org3 web milestone")
	assert.Contains(t, resp.Body.String(), issue.Title)

	// only organization owners get the create page
	session := loginUser(t, "user5")
	session.MakeRequest(t, NewRequest(t, "GET", "/org3/-/milestones/new"), http.StatusNotFound)

	// an owner can create a milestone through the web form
	session = loginUser(t, "user2")
	req := NewRequestWithValues(t, "POST", "/org3/-/milestones/new", map[string]string{
		"title":   "created via web",
		"content": "created via web form",
	})
	session.MakeRequest(t, req, http.StatusOK)

	created := unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{OrgID: 3, Name: "created via web"})
	assert.Zero(t, created.RepoID)
}
