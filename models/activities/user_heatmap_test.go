// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package activities_test

import (
	"testing"
	"time"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/json"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHeatmapCommitDates(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	const monday = 1767607200 // 2026-01-05 10:00 UTC
	const friday = monday + 4*86400
	require.NoError(t, db.Insert(ctx, []repo_model.CommitContribution{
		{UserID: 2, RepoID: 1, CommitID: "a", AuthorUnix: monday + 5},
		{UserID: 2, RepoID: 2, CommitID: "a", AuthorUnix: monday + 5},
		{UserID: 2, RepoID: 2, CommitID: "b", AuthorUnix: monday + 10},
		{UserID: 2, RepoID: 3, CommitID: "c", AuthorUnix: monday + 86400},
		{UserID: 2, RepoID: 1, CommitID: "d", AuthorUnix: monday - 30*86400},
		{UserID: 10, RepoID: 1, CommitID: "e", AuthorUnix: monday},
		{UserID: 2, RepoID: 4, CommitID: "unrelated", AuthorUnix: monday},
		{UserID: 2, RepoID: 5, CommitID: "mirror", AuthorUnix: monday},
	}))
	_, err := db.GetEngine(ctx).NoAutoTime().Insert([]activities_model.Action{
		{UserID: 2, ActUserID: 2, RepoID: 1, OpType: activities_model.ActionCommitRepo, CreatedUnix: friday},
		{UserID: 2, ActUserID: 2, RepoID: 1, OpType: activities_model.ActionCreateIssue, CreatedUnix: monday + 60},
	})
	require.NoError(t, err)

	data, err := activities_model.GetUserHeatmapDataByUser(ctx, user, user, 2026)
	require.NoError(t, err)
	assert.Equal(t, []*activities_model.UserHeatmapData{
		{Timestamp: monday, Contributions: 3},
		{Timestamp: monday + 86400, Contributions: 1},
	}, data)
	data, err = activities_model.GetUserHeatmapDataByUser(ctx, user, nil, 2026)
	require.NoError(t, err)
	assert.Equal(t, []*activities_model.UserHeatmapData{{Timestamp: monday, Contributions: 2}}, data)
	publicOnly := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: user.ID})
	publicOnly.ExtDoerData = user_model.NewTokenExtDoerData(user_model.CredentialAccessToken, 1, "public-only,read:repository")
	publicData, err := activities_model.GetUserHeatmapDataByUser(ctx, user, publicOnly, 2026)
	require.NoError(t, err)
	assert.Equal(t, data, publicData)

	user.KeepActivityPrivate = true
	data, err = activities_model.GetUserHeatmapDataByUser(ctx, user, nil, 2026)
	require.NoError(t, err)
	assert.Empty(t, data)
}

func TestGetUserHeatmapDataByUser(t *testing.T) {
	testCases := []struct {
		desc        string
		userID      int64
		doerID      int64
		CountResult int
		JSONResult  string
	}{
		{
			"self looks at action in private repo",
			2, 2, 1, `[{"timestamp":1603227600,"contributions":1}]`,
		},
		{
			"admin looks at action in private repo",
			2, 1, 1, `[{"timestamp":1603227600,"contributions":1}]`,
		},
		{
			"other user looks at action in private repo",
			2, 3, 0, `[]`,
		},
		{
			"nobody looks at action in private repo",
			2, 0, 0, `[]`,
		},
		{
			"collaborator looks at action in private repo",
			16, 15, 1, `[{"timestamp":1603267200,"contributions":1}]`,
		},
		{
			"no action action not performed by target user",
			3, 3, 0, `[]`,
		},
		{
			"multiple actions performed with two grouped together",
			10, 10, 3, `[{"timestamp":1603009800,"contributions":1},{"timestamp":1603010700,"contributions":2}]`,
		},
	}
	// Prepare
	assert.NoError(t, unittest.PrepareTestDatabase())
	// the issue closed by user16 is in repo22, which has no units in the fixtures
	assert.NoError(t, db.Insert(t.Context(), &repo_model.RepoUnit{RepoID: 22, Type: unit.TypeIssues, Config: &repo_model.IssuesConfig{}}))

	// Mock time
	timeutil.MockSet(time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC))
	defer timeutil.MockUnset()

	for _, tc := range testCases {
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: tc.userID})

		var doer *user_model.User
		if tc.doerID != 0 {
			doer = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: tc.doerID})
		}

		// get the action for comparison
		actions, count, err := activities_model.GetFeeds(t.Context(), activities_model.GetFeedsOptions{
			RequestedUser:   user,
			Actor:           doer,
			IncludePrivate:  true,
			OnlyPerformedBy: true,
			IncludeDeleted:  true,
		})
		assert.NoError(t, err)

		// Get the heatmap and compare
		heatmap, err := activities_model.GetUserHeatmapDataByUser(t.Context(), user, doer)
		var contributions int
		for _, hm := range heatmap {
			contributions += int(hm.Contributions)
		}
		assert.NoError(t, err)
		assert.Len(t, actions, contributions, "invalid action count: did the test data became too old?")
		assert.Equal(t, count, int64(contributions))
		assert.Equal(t, tc.CountResult, contributions, "testcase '%s'", tc.desc)

		// Test JSON rendering
		jsonData, err := json.Marshal(heatmap)
		assert.NoError(t, err)
		assert.JSONEq(t, tc.JSONResult, string(jsonData))
	}

	timeutil.MockSet(time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC))
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 10})
	for year, expected := range map[int]int{2020: 2, 2021: 0} {
		heatmap, err := activities_model.GetUserHeatmapDataByUser(t.Context(), user, user, year)
		assert.NoError(t, err)
		assert.Len(t, heatmap, expected)
	}
}
