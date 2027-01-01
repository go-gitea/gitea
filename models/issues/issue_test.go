// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues_test

import (
	"fmt"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/builder"
)

func TestIssue_ReplaceLabels(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	testSuccess := func(issueID int64, labelIDs, expectedLabelIDs []int64) {
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issueID})
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: issue.RepoID})
		doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

		labels := make([]*issues_model.Label, len(labelIDs))
		for i, labelID := range labelIDs {
			labels[i] = unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: labelID, RepoID: repo.ID})
		}
		assert.NoError(t, issues_model.ReplaceIssueLabels(t.Context(), issue, labels, doer))
		unittest.AssertCount(t, &issues_model.IssueLabel{IssueID: issueID}, len(expectedLabelIDs))
		for _, labelID := range expectedLabelIDs {
			unittest.AssertExistsAndLoadBean(t, &issues_model.IssueLabel{IssueID: issueID, LabelID: labelID})
		}
	}

	testSuccess(1, []int64{2}, []int64{2})
	testSuccess(1, []int64{1, 2}, []int64{1, 2})
	testSuccess(1, []int64{}, []int64{})

	// mutually exclusive scoped labels 7 and 8
	testSuccess(18, []int64{6, 7}, []int64{6, 7})
	testSuccess(18, []int64{7, 8}, []int64{8})
	testSuccess(18, []int64{6, 8, 7}, []int64{6, 7})
}

func TestIssueQueries(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	t.Run("GetIssueIDsByRepoID", func(t *testing.T) {
		ids, err := issues_model.GetIssueIDsByRepoID(t.Context(), 1)
		assert.NoError(t, err)
		assert.Len(t, ids, 5)
	})

	t.Run("IssueAPIURL", func(t *testing.T) {
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
		err := issue.LoadAttributes(t.Context())

		assert.NoError(t, err)
		assert.Equal(t, "https://try.gitea.io/api/v1/repos/user2/repo1/issues/1", issue.APIURL(t.Context()))
	})

	t.Run("GetIssuesByIDs", func(t *testing.T) {
		testSuccess := func(expectedIssueIDs, nonExistentIssueIDs []int64) {
			issues, err := issues_model.GetIssuesByIDs(t.Context(), append(expectedIssueIDs, nonExistentIssueIDs...), true)
			assert.NoError(t, err)
			actualIssueIDs := make([]int64, len(issues))
			for i, issue := range issues {
				actualIssueIDs[i] = issue.ID
			}
			assert.Equal(t, expectedIssueIDs, actualIssueIDs)
		}
		testSuccess([]int64{1, 2, 3}, []int64{})
		testSuccess([]int64{1, 2, 3}, []int64{unittest.NonexistentID})
		testSuccess([]int64{3, 2, 1}, []int64{})
	})

	t.Run("GetParticipantIDsByIssue", func(t *testing.T) {
		checkParticipants := func(issueID int64, userIDs []int) {
			issue, err := issues_model.GetIssueByID(t.Context(), issueID)
			assert.NoError(t, err)
			participants, err := issue.GetParticipantIDsByIssue(t.Context())
			if assert.NoError(t, err) {
				participantsIDs := make([]int, len(participants))
				for i, uid := range participants {
					participantsIDs[i] = int(uid)
				}
				sort.Ints(participantsIDs)
				sort.Ints(userIDs)
				assert.Equal(t, userIDs, participantsIDs)
			}
		}

		// User 1 is issue1 poster (see fixtures/issue.yml)
		// User 2 only labeled issue1 (see fixtures/comment.yml)
		// Users 3 and 5 made actual comments (see fixtures/comment.yml)
		// User 3 is inactive, thus not active participant
		checkParticipants(1, []int{1, 5})
	})

	t.Run("Issues", func(t *testing.T) {
		publicOnlyUser2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		publicOnlyUser2.ExtDoerData = user_model.NewTokenExtDoerData(user_model.CredentialAccessToken, 1, "public-only,read:issue")
		for _, test := range []struct {
			Opts             issues_model.IssuesOptions
			ExpectedIssueIDs []int64
		}{
			{
				issues_model.IssuesOptions{
					AssigneeID: "1",
					SortType:   "oldest",
				},
				[]int64{1, 6},
			},
			{
				issues_model.IssuesOptions{
					RepoCond: builder.In("repo_id", 1, 3),
					SortType: "oldest",
					Paginator: &db.ListOptions{
						Page:     1,
						PageSize: 4,
					},
				},
				[]int64{1, 2, 3, 5},
			},
			{
				issues_model.IssuesOptions{
					LabelIDs: []int64{1},
					Paginator: &db.ListOptions{
						Page:     1,
						PageSize: 4,
					},
				},
				[]int64{2, 1},
			},
			{
				issues_model.IssuesOptions{
					LabelIDs: []int64{1, 2},
					Paginator: &db.ListOptions{
						Page:     1,
						PageSize: 4,
					},
				},
				[]int64{}, // issues with **both** label 1 and 2, none of these issues matches, TODO: add more tests
			},
			{
				issues_model.IssuesOptions{
					MilestoneIDs: []int64{1},
				},
				[]int64{2},
			},
			{
				issues_model.IssuesOptions{
					SubscriberID: 11,
				},
				[]int64{11, 5, 9, 8, 3, 2, 1},
			},
			{
				issues_model.IssuesOptions{
					RepoCond: builder.In("repo_id", 1, 2),
					Doer:     publicOnlyUser2,
					IsPull:   optional.Some(false),
					SortType: "oldest",
				},
				[]int64{1, 5},
			},
		} {
			issues, err := issues_model.Issues(t.Context(), &test.Opts)
			assert.NoError(t, err)
			if assert.Len(t, issues, len(test.ExpectedIssueIDs)) {
				for i, issue := range issues {
					assert.Equal(t, test.ExpectedIssueIDs[i], issue.ID)
				}
			}
		}
	})

	t.Run("Issue_loadTotalTimes", func(t *testing.T) {
		ms, err := issues_model.GetIssueByID(t.Context(), 2)
		assert.NoError(t, err)
		assert.NoError(t, ms.LoadTotalTimes(t.Context()))
		assert.Equal(t, int64(3682), ms.TotalTrackedTime)
	})

	t.Run("Issue_ResolveMentions", func(t *testing.T) {
		testSuccess := func(owner, repo, doer string, mentions []string, expected []int64) {
			o := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: owner})
			r := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerID: o.ID, LowerName: repo})
			issue := &issues_model.Issue{RepoID: r.ID}
			d := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: doer})
			resolved, err := issues_model.ResolveIssueMentionsByVisibility(t.Context(), issue, d, mentions)
			assert.NoError(t, err)
			ids := make([]int64, len(resolved))
			for i, user := range resolved {
				ids[i] = user.ID
			}
			slices.Sort(ids)
			assert.Equal(t, expected, ids)
		}

		// Public repo, existing user
		testSuccess("user2", "repo1", "user1", []string{"user5"}, []int64{5})
		// Public repo, non-existing user
		testSuccess("user2", "repo1", "user1", []string{"nonexisting"}, []int64{})
		// Public repo, doer
		testSuccess("user2", "repo1", "user1", []string{"user1"}, []int64{})
		// Private repo, team member
		testSuccess("org17", "big_test_private_4", "user20", []string{"user2"}, []int64{2})
		// Private repo, not a team member
		testSuccess("org17", "big_test_private_4", "user20", []string{"user5"}, []int64{})
		// Private repo, whole team
		testSuccess("org17", "big_test_private_4", "user15", []string{"org17/owners"}, []int64{18})
	})

	t.Run("SortFarDueDateIgnoresUnsetMilestoneDueDate", func(t *testing.T) {
		_, err := db.GetEngine(t.Context()).ID(1).Cols("deadline_unix").Update(&issues_model.Milestone{})
		assert.NoError(t, err)
		assert.NoError(t, issues_model.UpdateIssueCols(t.Context(), &issues_model.Issue{ID: 2, DeadlineUnix: 1900000000}, "deadline_unix"))

		ids, _, err := issues_model.IssueIDs(t.Context(), &issues_model.IssuesOptions{IssueIDs: []int64{2, 10}, SortType: "farduedate"})
		assert.NoError(t, err)
		assert.Equal(t, []int64{2, 10}, ids)
	})

	t.Run("MilestoneList_LoadTotalTrackedTimes", func(t *testing.T) {
		miles := issues_model.MilestoneList{
			unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{ID: 1}),
		}

		assert.NoError(t, miles.LoadTotalTrackedTimes(t.Context()))

		assert.Equal(t, int64(3682), miles[0].TotalTrackedTime)
	})

	t.Run("LoadTotalTrackedTime", func(t *testing.T) {
		milestone := unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{ID: 1})

		assert.NoError(t, milestone.LoadTotalTrackedTime(t.Context()))

		assert.Equal(t, int64(3682), milestone.TotalTrackedTime)
	})

	t.Run("CountIssues", func(t *testing.T) {
		count, err := issues_model.CountIssues(t.Context(), &issues_model.IssuesOptions{})
		assert.NoError(t, err)
		assert.EqualValues(t, 22, count)
	})

	t.Run("ReadableUnitRepoCond", func(t *testing.T) {
		readableIssueIDs := func(doerID int64, repoOpts repo_model.SearchRepoOptions) []int64 {
			doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: doerID})
			ids, _, err := issues_model.IssueIDs(t.Context(), &issues_model.IssuesOptions{RepoCond: issues_model.ReadableUnitRepoCond(doer, repoOpts)})
			assert.NoError(t, err)
			return ids
		}
		const publicRepoIssue, privateRepoIssue, unitDisabledRepoIssue int64 = 1, 6, 20
		const siteAdmin, teamMember, outsider = 1, 4, 5
		orgOpts := repo_model.SearchRepoOptions{OwnerID: 3, Private: true, Collaborate: optional.Some(false), UnitType: unit.TypeIssues}
		assert.Contains(t, readableIssueIDs(siteAdmin, orgOpts), privateRepoIssue)
		assert.Contains(t, readableIssueIDs(teamMember, orgOpts), privateRepoIssue)
		assert.NotContains(t, readableIssueIDs(outsider, orgOpts), privateRepoIssue)

		userOpts := func(doerID int64) repo_model.SearchRepoOptions { // a user's own dashboard adds all public repositories
			return repo_model.SearchRepoOptions{OwnerID: doerID, Private: true, AllPublic: true, UnitType: unit.TypeIssues}
		}
		assert.Contains(t, readableIssueIDs(teamMember, userOpts(teamMember)), privateRepoIssue)
		assert.Contains(t, readableIssueIDs(outsider, userOpts(outsider)), publicRepoIssue)
		assert.NotContains(t, readableIssueIDs(outsider, userOpts(outsider)), unitDisabledRepoIssue)
	})
}

func TestReadableRepoCond(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	// issue 1 is in public user2/repo1, issue 4 in private user2/repo2, issue 6 and pull request 12 in private org3/repo3
	readable := func(doerID int64) []int64 {
		doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: doerID})
		opts := &issues_model.IssuesOptions{IssueIDs: []int64{1, 4, 6, 12}, RepoCond: issues_model.ReadableRepoCond(doer)}
		issues, err := issues_model.Issues(ctx, opts)
		require.NoError(t, err)
		count, err := issues_model.CountIssues(ctx, opts)
		require.NoError(t, err)
		assert.Len(t, issues, int(count))
		issueIDs := make([]int64, len(issues))
		for i, issue := range issues {
			issueIDs[i] = issue.ID
		}
		return issueIDs
	}

	assert.ElementsMatch(t, []int64{1, 4, 6, 12}, readable(1)) // site admin
	assert.ElementsMatch(t, []int64{1}, readable(5))           // no access to the private repositories

	assert.ElementsMatch(t, []int64{1, 6, 12}, readable(4)) // member of org3's team1, which has write access to repo3
	_, err := db.GetEngine(ctx).ID(2).Cols("authorize").Update(&organization.Team{})
	require.NoError(t, err)
	_, err = db.DeleteByBean(ctx, &organization.TeamUnit{TeamID: 2, Type: unit.TypeIssues})
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{1, 12}, readable(4)) // team1 no longer grants the issues unit

	require.NoError(t, repo_model.UpdateRepoUnitPublicAccess(ctx, &repo_model.RepoUnit{RepoID: 2, Type: unit.TypeIssues, EveryoneAccessMode: perm.AccessModeRead}))
	assert.ElementsMatch(t, []int64{1, 4}, readable(5)) // every signed-in user may read the issues of repo2
	defer test.MockVariableValue(&setting.Repository.ForcePrivate, true)()
	assert.ElementsMatch(t, []int64{1}, readable(5))
}

func TestIssue_ClearLabels(t *testing.T) {
	for _, issueID := range []int64{
		1, // non-pull-request, has labels
		2, // pull-request, has labels
		3, // pull-request, has no labels
	} {
		assert.NoError(t, unittest.PrepareTestDatabase())
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issueID})
		doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		assert.NoError(t, issues_model.ClearIssueLabels(t.Context(), issue, doer))
		unittest.AssertNotExistsBean(t, &issues_model.IssueLabel{IssueID: issueID})
	}
}

func TestIssueStateEvents(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	load := func() *issues_model.Issue {
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
		require.NoError(t, issue.LoadRepo(ctx))
		return issue
	}

	// Two requests can read the same state before either writes.
	for _, lock := range []bool{true, false} {
		change, event := issues_model.UnlockIssue, issues_model.CommentTypeUnlock
		if lock {
			change, event = issues_model.LockIssue, issues_model.CommentTypeLock
		}
		for _, issue := range []*issues_model.Issue{load(), load()} {
			require.NoError(t, change(ctx, &issues_model.IssueLockOptions{Issue: issue, Doer: doer}))
		}
		assert.Equal(t, lock, load().IsLocked)
		unittest.AssertCount(t, &issues_model.Comment{IssueID: 1, Type: event}, 1)
	}

	issue := load()
	for range 2 {
		require.NoError(t, issues_model.PinIssue(ctx, issue, doer))
	}
	unittest.AssertCount(t, &issues_model.IssuePin{IssueID: issue.ID}, 1)
	unittest.AssertCount(t, &issues_model.Comment{IssueID: issue.ID, Type: issues_model.CommentTypePin}, 1)
	require.NoError(t, issues_model.UnpinIssue(ctx, issue, doer))
	unittest.AssertCount(t, &issues_model.IssuePin{IssueID: issue.ID}, 0)
}

func TestUpdateIssueCols(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{})

	const newTitle = "New Title for unit test"
	issue.Title = newTitle

	prevContent := issue.Content
	issue.Content = "This should have no effect"

	now := time.Now().Unix()
	assert.NoError(t, issues_model.UpdateIssueCols(t.Context(), issue, "name"))
	then := time.Now().Unix()

	updatedIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issue.ID})
	assert.Equal(t, newTitle, updatedIssue.Title)
	assert.Equal(t, prevContent, updatedIssue.Content)
	unittest.AssertInt64InRange(t, now, then, int64(updatedIssue.UpdatedUnix))
}

func testInsertIssue(t *testing.T, title, content string, expectIndex int64) *issues_model.Issue {
	var newIssue issues_model.Issue
	t.Run(title, func(t *testing.T) {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

		issue := issues_model.Issue{
			RepoID:   repo.ID,
			PosterID: user.ID,
			Poster:   user,
			Title:    title,
			Content:  content,
		}
		err := issues_model.NewIssue(t.Context(), repo, &issue, nil, nil)
		assert.NoError(t, err)

		has, err := db.GetEngine(t.Context()).ID(issue.ID).Get(&newIssue)
		assert.NoError(t, err)
		assert.True(t, has)
		assert.Equal(t, issue.Title, newIssue.Title)
		assert.Equal(t, issue.Content, newIssue.Content)
		if expectIndex > 0 {
			assert.Equal(t, expectIndex, newIssue.Index)
		}
	})
	return &newIssue
}

func TestIssue_InsertIssue(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	// there are 5 issues and max index is 5 on repository 1, so this one should 6
	issue := testInsertIssue(t, "my issue1", "special issue's comments?", 6)
	_, err := db.DeleteByID[issues_model.Issue](t.Context(), issue.ID)
	assert.NoError(t, err)

	issue = testInsertIssue(t, `my issue2, this is my son's love \n \r \ `, "special issue's '' comments?", 7)
	_, err = db.DeleteByID[issues_model.Issue](t.Context(), issue.ID)
	assert.NoError(t, err)
}

func TestResourceIndex(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			testInsertIssue(t, fmt.Sprintf("issue %d", i+1), "my issue", 0)
		})
	}
	wg.Wait()
}

func TestCorrectIssueStats(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	// Because the condition is to have chunked database look-ups,
	// We have to more issues than `maxQueryParameters`, we will insert.
	// maxQueryParameters + 10 issues into the testDatabase.
	// Each new issues will have a constant description "Bugs are nasty"
	// Which will be used later on.
	defer test.MockVariableValue(&issues_model.MaxQueryParameters, 25)()
	issueAmount := issues_model.MaxQueryParameters + 10

	for i := range issueAmount {
		testInsertIssue(t, fmt.Sprintf("Issue %d", i+1), "Bugs are nasty", 0)
	}

	// Now we will get all issueID's that match the "Bugs are nasty" query.
	issues, err := issues_model.Issues(t.Context(), &issues_model.IssuesOptions{
		Paginator: &db.ListOptions{
			PageSize: issueAmount,
		},
		RepoIDs: []int64{1},
	})
	total := int64(len(issues))
	var ids []int64
	for _, issue := range issues {
		if issue.Content == "Bugs are nasty" {
			ids = append(ids, issue.ID)
		}
	}

	// Just to be sure.
	assert.NoError(t, err)
	assert.EqualValues(t, issueAmount, total)

	// Now we will call the GetIssueStats with these IDs and if working,
	// get the correct stats back.
	issueStats, err := issues_model.GetIssueStats(t.Context(), &issues_model.IssuesOptions{
		RepoIDs:  []int64{1},
		IssueIDs: ids,
	})

	// Now check the values.
	assert.NoError(t, err)
	assert.EqualValues(t, issueStats.OpenCount, issueAmount)
}

func TestIssueLoadAttributes(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	setting.Service.EnableTimetracking = true

	issueList := issues_model.IssueList{
		unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1}),
		unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 4}),
	}

	for _, issue := range issueList {
		assert.NoError(t, issue.LoadAttributes(t.Context()))
		assert.Equal(t, issue.RepoID, issue.Repo.ID)
		for _, label := range issue.Labels {
			assert.Equal(t, issue.RepoID, label.RepoID)
			unittest.AssertExistsAndLoadBean(t, &issues_model.IssueLabel{IssueID: issue.ID, LabelID: label.ID})
		}
		if issue.PosterID > 0 {
			assert.Equal(t, issue.PosterID, issue.Poster.ID)
		}
		if issue.AssigneeID > 0 {
			assert.Equal(t, issue.AssigneeID, issue.Assignee.ID)
		}
		if issue.MilestoneID > 0 {
			assert.Equal(t, issue.MilestoneID, issue.Milestone.ID)
		}
		if issue.IsPull {
			assert.Equal(t, issue.ID, issue.PullRequest.IssueID)
		}
		for _, attachment := range issue.Attachments {
			assert.Equal(t, issue.ID, attachment.IssueID)
		}
		for _, comment := range issue.Comments {
			assert.Equal(t, issue.ID, comment.IssueID)
		}
		if issue.ID == int64(1) {
			assert.Equal(t, int64(400), issue.TotalTrackedTime)
			assert.NotEmpty(t, issue.Projects)
			assert.Equal(t, int64(1), issue.Projects[0].ID)
		} else {
			assert.Empty(t, issue.Projects)
		}
	}
}

func assertCreateIssues(t *testing.T, isPull bool) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	reponame := "repo1"
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{Name: reponame})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	label := unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: 1})
	milestone := unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{ID: 1})
	assert.EqualValues(t, 1, milestone.ID)
	reaction := &issues_model.Reaction{
		Type:   "heart",
		UserID: owner.ID,
	}

	title := "issuetitle1"
	is := &issues_model.Issue{
		RepoID:      repo.ID,
		MilestoneID: milestone.ID,
		Repo:        repo,
		Title:       title,
		Content:     "issuecontent1",
		IsPull:      isPull,
		PosterID:    owner.ID,
		Poster:      owner,
		IsClosed:    true,
		Labels:      []*issues_model.Label{label},
		Reactions:   []*issues_model.Reaction{reaction},
	}
	err := issues_model.InsertIssues(t.Context(), is)
	assert.NoError(t, err)

	i := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{Title: title})
	unittest.AssertExistsAndLoadBean(t, &issues_model.Reaction{Type: "heart", UserID: owner.ID, IssueID: i.ID})
}

func TestMigrate_CreateIssuesIsPullFalse(t *testing.T) {
	assertCreateIssues(t, false)
}

func TestMigrate_CreateIssuesIsPullTrue(t *testing.T) {
	assertCreateIssues(t, true)
}
