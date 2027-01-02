// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues_test

import (
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrgMilestoneLifecycle(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	const orgID = int64(3) // org3 in the fixtures
	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	m := &issues_model.Milestone{OrgID: orgID, Name: "org milestone", Content: "across repos"}
	require.NoError(t, issues_model.NewMilestone(ctx, m))
	require.Positive(t, m.ID)
	assert.True(t, m.IsOrgMilestone())

	// creating an org milestone must not touch any repository's counters
	repo1After := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	assert.Equal(t, repo1.NumMilestones, repo1After.NumMilestones)

	loaded, err := issues_model.GetMilestoneByOrgID(ctx, orgID, m.ID)
	require.NoError(t, err)
	assert.Equal(t, "org milestone", loaded.Name)

	// the milestone is not visible in any other scope
	_, err = issues_model.GetMilestoneByOrgID(ctx, orgID+1000, m.ID)
	assert.True(t, issues_model.IsErrMilestoneNotExist(err))
	_, err = issues_model.GetMilestoneByRepoID(ctx, 1, m.ID)
	assert.True(t, issues_model.IsErrMilestoneNotExist(err))

	byName, err := issues_model.GetMilestoneByOrgIDANDName(ctx, orgID, "org milestone")
	require.NoError(t, err)
	assert.Equal(t, m.ID, byName.ID)

	has, err := issues_model.HasMilestoneByOrgID(ctx, orgID, m.ID)
	require.NoError(t, err)
	assert.True(t, has)

	found, err := db.Find[issues_model.Milestone](ctx, issues_model.FindMilestoneOptions{OrgID: orgID})
	require.NoError(t, err)
	assert.Len(t, found, 1)
	found, err = db.Find[issues_model.Milestone](ctx, issues_model.FindMilestoneOptions{RepoID: 1})
	require.NoError(t, err)
	for _, fm := range found {
		assert.NotEqual(t, m.ID, fm.ID)
	}

	// counters aggregate by milestone ID, so issues from the org's repos count together
	_, err = db.Exec(ctx, "UPDATE `issue` SET milestone_id = ? WHERE id = ?", m.ID, 1)
	require.NoError(t, err)
	require.NoError(t, issues_model.UpdateMilestoneCounters(ctx, m.ID))
	loaded, err = issues_model.GetMilestoneByOrgID(ctx, orgID, m.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, loaded.NumIssues)
	assert.Equal(t, 0, loaded.NumClosedIssues)

	require.NoError(t, issues_model.ChangeMilestoneStatusByOrgIDAndID(ctx, orgID, m.ID, true))
	loaded, err = issues_model.GetMilestoneByOrgID(ctx, orgID, m.ID)
	require.NoError(t, err)
	assert.True(t, loaded.IsClosed)
	require.NoError(t, issues_model.ChangeMilestoneStatusByOrgIDAndID(ctx, orgID, m.ID, false))

	require.NoError(t, issues_model.DeleteMilestoneByOrgID(ctx, orgID, m.ID))
	_, err = issues_model.GetMilestoneByOrgID(ctx, orgID, m.ID)
	assert.True(t, issues_model.IsErrMilestoneNotExist(err))
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	assert.Zero(t, issue.MilestoneID)

	unittest.CheckConsistencyFor(t, &issues_model.Milestone{})
}
