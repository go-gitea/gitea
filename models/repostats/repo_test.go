// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repostats

import (
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/assert"
)

func TestCheckRepoStats(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	assert.NoError(t, CheckRepoStats(t.Context()))
}

func TestCheckRepoStatsFixesLabelCounts(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	// label 2 has one closed issue; label 3 has no issues, so only the LEFT JOIN finds it
	_, err := db.Exec(t.Context(), "UPDATE `label` SET num_issues=7, num_closed_issues=0 WHERE id=2")
	assert.NoError(t, err)
	_, err = db.Exec(t.Context(), "UPDATE `label` SET num_issues=4, num_closed_issues=4 WHERE id=3")
	assert.NoError(t, err)

	assert.NoError(t, CheckRepoStats(t.Context()))

	label2 := unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: 2})
	assert.Equal(t, 1, label2.NumIssues)
	assert.Equal(t, 1, label2.NumClosedIssues)
	label3 := unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: 3})
	assert.Equal(t, 0, label3.NumIssues)
	assert.Equal(t, 0, label3.NumClosedIssues)
}

func TestDoctorUserStarNum(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	assert.NoError(t, DoctorUserStarNum(t.Context()))
}

func Test_repoStatsCorrectIssueNumComments(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	issue2 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2})
	assert.NotNil(t, issue2)
	assert.Equal(t, 0, issue2.NumComments) // the fixture data is wrong, but we don't fix it here

	assert.NoError(t, repoStatsCorrectIssueNumComments(t.Context(), 2))
	// reload the issue
	issue2 = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2})
	assert.Equal(t, 1, issue2.NumComments)
}
