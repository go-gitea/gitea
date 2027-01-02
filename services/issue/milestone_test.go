// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issue

import (
	"testing"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
)

func TestChangeMilestoneAssign(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: 1})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	assert.NotNil(t, issue)
	assert.NotNil(t, doer)

	oldMilestoneID := issue.MilestoneID
	issue.MilestoneID = 2
	assert.NoError(t, issue.LoadMilestone(t.Context()))
	assert.NoError(t, ChangeMilestoneAssign(t.Context(), issue, doer, oldMilestoneID))
	unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{
		IssueID:        issue.ID,
		Type:           issues_model.CommentTypeMilestone,
		MilestoneID:    issue.MilestoneID,
		OldMilestoneID: oldMilestoneID,
	})
	unittest.CheckConsistencyFor(t, &issues_model.Milestone{}, &issues_model.Issue{})
	assert.NotNil(t, issue.Milestone)

	oldMilestoneID = issue.MilestoneID
	issue.MilestoneID = 0
	assert.NoError(t, ChangeMilestoneAssign(t.Context(), issue, doer, oldMilestoneID))
	assert.EqualValues(t, 0, issue.MilestoneID)
	assert.Nil(t, issue.Milestone)
}

func TestChangeMilestoneAssignOrgMilestone(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	// issue 6 is in repo 3, which is owned by org3 (user ID 3)
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 6})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	orgMilestone := &issues_model.Milestone{OrgID: 3, Name: "org3 milestone"}
	assert.NoError(t, issues_model.NewMilestone(ctx, orgMilestone))

	oldMilestoneID := issue.MilestoneID
	issue.MilestoneID = orgMilestone.ID
	assert.NoError(t, ChangeMilestoneAssign(ctx, issue, doer, oldMilestoneID))
	unittest.CheckConsistencyFor(t, &issues_model.Milestone{}, &issues_model.Issue{})

	// a milestone of another organization must be rejected
	otherOrgMilestone := &issues_model.Milestone{OrgID: 6, Name: "org6 milestone"}
	assert.NoError(t, issues_model.NewMilestone(ctx, otherOrgMilestone))

	issue.MilestoneID = otherOrgMilestone.ID
	assert.Error(t, ChangeMilestoneAssign(ctx, issue, doer, orgMilestone.ID))
}
