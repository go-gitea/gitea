// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues_test

import (
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
)

func TestCancelStopwatch(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	user1 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	issue1 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})

	ok, err := issues_model.CancelStopwatch(t.Context(), user1, issue1)
	assert.NoError(t, err)
	assert.True(t, ok)
	unittest.AssertNotExistsBean(t, &issues_model.Stopwatch{UserID: user1.ID, IssueID: issue1.ID})
	unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{Type: issues_model.CommentTypeCancelTracking, PosterID: user1.ID, IssueID: issue1.ID})

	ok, err = issues_model.CancelStopwatch(t.Context(), user1, issue1)
	assert.NoError(t, err)
	assert.False(t, ok)
}

func TestStopwatchExists(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	assert.True(t, issues_model.StopwatchExists(t.Context(), 1, 1))
	assert.False(t, issues_model.StopwatchExists(t.Context(), 1, 2))
}

func TestHasUserStopwatch(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	exists, sw, _, err := issues_model.HasUserStopwatch(t.Context(), 1)
	assert.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, int64(1), sw.ID)

	exists, _, _, err = issues_model.HasUserStopwatch(t.Context(), 3)
	assert.NoError(t, err)
	assert.False(t, exists)
}

func TestStopwatchSecondsNeverNegative(t *testing.T) {
	now := timeutil.TimeStampNow()
	assert.Equal(t, int64(0), issues_model.Stopwatch{CreatedUnix: now + 60}.Seconds())
	assert.Equal(t, int64(5), issues_model.Stopwatch{CreatedUnix: now - 5}.Seconds())
}

func TestFinishIssueStopwatchClockStepBack(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	user3 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})
	issue2 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2})

	// simulate the wall clock stepping back while the stopwatch runs by moving
	// its start time into the future
	ok, err := issues_model.CreateIssueStopwatch(t.Context(), user3, issue2)
	assert.NoError(t, err)
	assert.True(t, ok)
	sw := unittest.AssertExistsAndLoadBean(t, &issues_model.Stopwatch{UserID: user3.ID, IssueID: issue2.ID})
	_, err = db.GetEngine(t.Context()).ID(sw.ID).Cols("created_unix").Update(&issues_model.Stopwatch{CreatedUnix: timeutil.TimeStampNow() + 60})
	assert.NoError(t, err)

	ok, err = issues_model.FinishIssueStopwatch(t.Context(), user3, issue2)
	assert.NoError(t, err)
	assert.True(t, ok)
	unittest.AssertNotExistsBean(t, &issues_model.Stopwatch{UserID: user3.ID, IssueID: issue2.ID})
	tt := unittest.AssertExistsAndLoadBean(t, &issues_model.TrackedTime{UserID: user3.ID, IssueID: issue2.ID})
	assert.Equal(t, int64(0), tt.Time)
}

func TestCreateOrStopIssueStopwatch(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	issue1 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	issue3 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 3})

	// create a new stopwatch
	ok, err := issues_model.CreateIssueStopwatch(t.Context(), user4, issue1)
	assert.NoError(t, err)
	assert.True(t, ok)
	unittest.AssertExistsAndLoadBean(t, &issues_model.Stopwatch{UserID: user4.ID, IssueID: issue1.ID})
	// should not create a second stopwatch for the same issue
	ok, err = issues_model.CreateIssueStopwatch(t.Context(), user4, issue1)
	assert.NoError(t, err)
	assert.False(t, ok)
	// on a different issue, it will finish the existing stopwatch and create a new one
	ok, err = issues_model.CreateIssueStopwatch(t.Context(), user4, issue3)
	assert.NoError(t, err)
	assert.True(t, ok)
	unittest.AssertNotExistsBean(t, &issues_model.Stopwatch{UserID: user4.ID, IssueID: issue1.ID})
	unittest.AssertExistsAndLoadBean(t, &issues_model.Stopwatch{UserID: user4.ID, IssueID: issue3.ID})

	// user2 already has a stopwatch in test fixture
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	issue2 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2})
	ok, err = issues_model.FinishIssueStopwatch(t.Context(), user2, issue2)
	assert.NoError(t, err)
	assert.True(t, ok)
	unittest.AssertNotExistsBean(t, &issues_model.Stopwatch{UserID: user2.ID, IssueID: issue2.ID})
	unittest.AssertExistsAndLoadBean(t, &issues_model.TrackedTime{UserID: user2.ID, IssueID: issue2.ID})
	ok, err = issues_model.FinishIssueStopwatch(t.Context(), user2, issue2)
	assert.NoError(t, err)
	assert.False(t, ok)
}
