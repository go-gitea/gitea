// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package activities_test

import (
	"context"
	"testing"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateOrUpdateIssueNotifications(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 4, Type: user_model.UserTypeBot}, "type"))
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})

	notifiedIDs, err := activities_model.CreateOrUpdateIssueNotifications(t.Context(), issue.ID, 0, 2, 0)
	assert.NoError(t, err)
	assert.Subset(t, notifiedIDs, []int64{1, 4})

	notf := unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{
		UserID: 1, Source: activities_model.NotificationSourceIssue, SubjectID: issue.ID,
	})
	assert.Equal(t, activities_model.NotificationStatusUnread, notf.Status)
	unittest.CheckConsistencyFor(t, &issues_model.Issue{ID: issue.ID})

	notf = unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{
		UserID: 4, Source: activities_model.NotificationSourceIssue, SubjectID: issue.ID,
	})
	assert.Equal(t, activities_model.NotificationStatusUnread, notf.Status)

	// unread notification should get latest updated_unix when re-notified
	_, err = db.GetEngine(t.Context()).ID(notf.ID).NoAutoTime().Cols("updated_unix").Update(&activities_model.Notification{UpdatedUnix: 123})
	assert.NoError(t, err)
	notf = unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{ID: notf.ID})
	assert.EqualValues(t, 123, notf.UpdatedUnix)

	_, err = activities_model.CreateOrUpdateIssueNotifications(t.Context(), issue.ID, 0, 3, 0)
	assert.NoError(t, err)
	notf = unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{ID: notf.ID})
	assert.NotEqualValues(t, 123, notf.UpdatedUnix)
	assert.EqualValues(t, 3, notf.UpdatedBy)
}

// The title is snapshotted when the notification is written so the list never has to load
// the issue to render a row.
func TestCreateOrUpdateIssueNotificationsSnapshotsTitle(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})

	_, err := activities_model.CreateOrUpdateIssueNotifications(t.Context(), issue.ID, 0, 2, 0)
	require.NoError(t, err)

	notf := unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{
		UserID: 4, Source: activities_model.NotificationSourceIssue, SubjectID: issue.ID,
	})
	assert.Equal(t, issue.Title, notf.Title)
}

func TestCreateOrUpdateIssueNotificationsForAssigneeAndReviewer(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	// user 13 neither watches repo 1 nor participates in PR 3
	assert.NoError(t, db.Insert(t.Context(), &issues_model.IssueAssignees{AssigneeID: 13, IssueID: 3}))
	_, err := activities_model.CreateOrUpdateIssueNotifications(t.Context(), 3, 0, 1, 0)
	assert.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{
		UserID: 13, Source: activities_model.NotificationSourcePullRequest, SubjectID: 3,
	})

	// user 1 is a requested reviewer of PR 12 and does not participate in it
	_, err = activities_model.CreateOrUpdateIssueNotifications(t.Context(), 12, 0, 2, 0)
	assert.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{
		UserID: 1, Source: activities_model.NotificationSourcePullRequest, SubjectID: 12,
	})
}

func TestCreateOrUpdateIssueNotificationsIgnored(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	// user 4 watches repo 1 and would be notified about issue 1
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	assert.NoError(t, repo_model.WatchRepoWithOptions(t.Context(), user, repo, repo_model.WatchOptions{Mode: repo_model.WatchModeDont}))

	notified, err := activities_model.CreateOrUpdateIssueNotifications(t.Context(), 1, 0, 2, 0)
	assert.NoError(t, err)
	assert.NotContains(t, notified, user.ID)

	// muting outranks a direct receiver too
	notified, err = activities_model.CreateOrUpdateIssueNotifications(t.Context(), 1, 0, 2, user.ID)
	assert.NoError(t, err)
	assert.Empty(t, notified)
}
func TestNotificationsForUser(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	notfs, err := db.Find[activities_model.Notification](t.Context(), activities_model.FindNotificationOptions{
		UserID: user.ID,
		Status: []activities_model.NotificationStatus{
			activities_model.NotificationStatusRead,
			activities_model.NotificationStatusUnread,
		},
	})
	assert.NoError(t, err)
	if assert.Len(t, notfs, 3) {
		assert.EqualValues(t, 5, notfs[0].ID)
		assert.Equal(t, user.ID, notfs[0].UserID)
		assert.EqualValues(t, 4, notfs[1].ID)
		assert.Equal(t, user.ID, notfs[1].UserID)
		assert.EqualValues(t, 2, notfs[2].ID)
		assert.Equal(t, user.ID, notfs[2].UserID)
	}
}

func TestNotificationListLoadAttributes(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	first := &activities_model.Notification{RepoID: 1, Source: activities_model.NotificationSourceIssue, SubjectID: 1, UserID: 1, CommentID: 2}
	last := &activities_model.Notification{RepoID: 2, Source: activities_model.NotificationSourceIssue, SubjectID: 4, UserID: 2, CommentID: 8}
	loaded := &activities_model.Notification{
		RepoID: 1, Source: activities_model.NotificationSourceIssue, SubjectID: 1, UserID: 1, CommentID: 2,
		Repository: &repo_model.Repository{ID: 1},
		Issue:      &issues_model.Issue{ID: 1},
		User:       &user_model.User{ID: 1},
		Comment:    &issues_model.Comment{ID: 2},
	}
	saved := *loaded
	list := activities_model.NotificationList{first}
	var wantFailures []int
	for i := range db.DefaultMaxInSize {
		id := unittest.NonexistentID - int64(i)
		wantFailures = append(wantFailures, len(list))
		list = append(list, &activities_model.Notification{RepoID: id, Source: activities_model.NotificationSourceIssue, SubjectID: id, UserID: id, CommentID: id})
	}
	withoutIssue := &activities_model.Notification{RepoID: 1}
	list = append(list, last, loaded, withoutIssue)

	repos, failures, err := list.LoadRepos(t.Context())
	require.NoError(t, err)
	assert.Equal(t, wantFailures, failures)
	require.Len(t, repos, 2)
	assert.Equal(t, int64(1), repos[0].ID)
	assert.Equal(t, int64(2), repos[1].ID)
	failures, err = list.LoadIssues(t.Context())
	require.NoError(t, err)
	assert.Equal(t, wantFailures, failures)
	failures, err = list.LoadUsers(t.Context())
	require.NoError(t, err)
	assert.Empty(t, failures)
	failures, err = list.LoadComments(t.Context())
	require.NoError(t, err)
	assert.Empty(t, failures)

	for _, notification := range []*activities_model.Notification{first, last} {
		require.NotNil(t, notification.Repository)
		assert.Equal(t, notification.RepoID, notification.Repository.ID)
		require.NotNil(t, notification.Issue)
		assert.Equal(t, notification.SubjectID, notification.Issue.ID)
		assert.Same(t, notification.Repository, notification.Issue.Repo)
		require.NotNil(t, notification.User)
		assert.Equal(t, notification.UserID, notification.User.ID)
		require.NotNil(t, notification.Comment)
		assert.Equal(t, notification.CommentID, notification.Comment.ID)
		assert.Same(t, notification.Issue, notification.Comment.Issue)
	}
	assert.Same(t, saved.Repository, loaded.Repository)
	assert.Same(t, saved.Issue, loaded.Issue)
	assert.Same(t, saved.User, loaded.User)
	assert.Same(t, saved.Comment, loaded.Comment)
	for _, notification := range list[1 : db.DefaultMaxInSize+1] {
		assert.Nil(t, notification.Repository)
		assert.Nil(t, notification.Issue)
		assert.Nil(t, notification.User)
		assert.Nil(t, notification.Comment)
	}
	assert.Nil(t, withoutIssue.Issue)
	assert.Nil(t, withoutIssue.User)
	assert.Nil(t, withoutIssue.Comment)
}

func TestNotification_GetRepo(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	notf := unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{RepoID: 1})
	repo, err := notf.GetRepo(t.Context())
	assert.NoError(t, err)
	assert.Equal(t, repo, notf.Repository)
	assert.Equal(t, notf.RepoID, repo.ID)
}

func TestNotification_GetIssue(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	notf := unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{RepoID: 1})
	issue, err := notf.GetIssue(t.Context())
	assert.NoError(t, err)
	assert.Equal(t, issue, notf.Issue)
	assert.Equal(t, notf.IssueID(), issue.ID)
}

func TestGetNotificationCount(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	for count, status := range []activities_model.NotificationStatus{
		activities_model.NotificationStatusRead,
		activities_model.NotificationStatusUnread,
	} {
		cnt, err := db.Count[activities_model.Notification](t.Context(), activities_model.FindNotificationOptions{
			UserID: user.ID,
			Status: []activities_model.NotificationStatus{status},
		})
		assert.NoError(t, err)
		assert.EqualValues(t, count, cnt)
	}
}

func TestSetNotificationStatus(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	notf := unittest.AssertExistsAndLoadBean(t,
		&activities_model.Notification{UserID: user.ID, Status: activities_model.NotificationStatusRead})
	_, err := activities_model.SetNotificationStatus(t.Context(), notf.ID, user, activities_model.NotificationStatusPinned)
	assert.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t,
		&activities_model.Notification{ID: notf.ID, Status: activities_model.NotificationStatusPinned})

	_, err = activities_model.SetNotificationStatus(t.Context(), 1, user, activities_model.NotificationStatusRead)
	assert.Error(t, err)
	_, err = activities_model.SetNotificationStatus(t.Context(), unittest.NonexistentID, user, activities_model.NotificationStatusRead)
	assert.Error(t, err)
}

func TestUpdateNotificationStatuses(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	notfUnread := unittest.AssertExistsAndLoadBean(t,
		&activities_model.Notification{UserID: user.ID, Status: activities_model.NotificationStatusUnread})
	notfRead := unittest.AssertExistsAndLoadBean(t,
		&activities_model.Notification{UserID: user.ID, Status: activities_model.NotificationStatusRead})
	notfPinned := unittest.AssertExistsAndLoadBean(t,
		&activities_model.Notification{UserID: user.ID, Status: activities_model.NotificationStatusPinned})
	_, err := activities_model.UpdateNotificationStatuses(t.Context(), user, activities_model.NotificationStatusUnread, activities_model.NotificationStatusRead)
	assert.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t,
		&activities_model.Notification{ID: notfUnread.ID, Status: activities_model.NotificationStatusRead})
	unittest.AssertExistsAndLoadBean(t,
		&activities_model.Notification{ID: notfRead.ID, Status: activities_model.NotificationStatusRead})
	unittest.AssertExistsAndLoadBean(t,
		&activities_model.Notification{ID: notfPinned.ID, Status: activities_model.NotificationStatusPinned})
}

func TestSetIssueReadBy(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	assert.NoError(t, db.WithTx(t.Context(), func(ctx context.Context) error {
		changed, err := activities_model.SetIssueReadBy(ctx, issue.ID, user.ID)
		assert.True(t, changed, "an unread notification must report that it changed")
		return err
	}))

	nt, err := activities_model.GetIssueNotification(t.Context(), user.ID, issue.ID)
	assert.NoError(t, err)
	assert.Equal(t, activities_model.NotificationStatusRead, nt.Status)
}

func TestCreateOrReopenNotification(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	notify := func(source activities_model.NotificationSource, repoID, subjectID int64, subjectRef string) bool {
		changed, err := activities_model.CreateOrReopenNotification(t.Context(), &activities_model.Notification{
			UserID: 2, Source: source, RepoID: repoID, SubjectID: subjectID, SubjectRef: subjectRef, UpdatedBy: 1,
		})
		require.NoError(t, err)
		return changed
	}

	for _, repoID := range []int64{1, 2} {
		assert.True(t, notify(activities_model.NotificationSourceRepository, repoID, 0, ""))
		assert.True(t, notify(activities_model.NotificationSourceRelease, repoID, repoID, ""))
		assert.True(t, notify(activities_model.NotificationSourceCommit, repoID, 0, "abc"))
	}
	assert.False(t, notify(activities_model.NotificationSourceRelease, 1, 1, ""), "already unread")

	// only the notification of the visited subject gets read
	for source, setRead := range map[activities_model.NotificationSource]func() (bool, error){
		activities_model.NotificationSourceRepository: func() (bool, error) { return activities_model.SetRepoReadBy(t.Context(), 2, 1) },
		activities_model.NotificationSourceRelease:    func() (bool, error) { return activities_model.SetReleaseReadBy(t.Context(), 2, 1, 1) },
		activities_model.NotificationSourceCommit:     func() (bool, error) { return activities_model.SetCommitReadBy(t.Context(), 2, 1, "abc") },
	} {
		changed, err := setRead()
		require.NoError(t, err)
		assert.True(t, changed)
		changed, err = setRead()
		require.NoError(t, err)
		assert.False(t, changed)
		unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{UserID: 2, RepoID: 1, Source: source, Status: activities_model.NotificationStatusRead})
		unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{UserID: 2, RepoID: 2, Source: source, Status: activities_model.NotificationStatusUnread})
	}

	assert.True(t, notify(activities_model.NotificationSourceRepository, 1, 0, ""))
	assert.True(t, notify(activities_model.NotificationSourceRelease, 1, 1, ""))
	assert.False(t, notify(activities_model.NotificationSourceCommit, 1, 0, "abc"), "merging a commit must not notify again")
}

func TestNotificationMissingSubject(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	for _, source := range []activities_model.NotificationSource{
		activities_model.NotificationSourceIssue, activities_model.NotificationSourcePullRequest, activities_model.NotificationSourceRelease,
	} {
		n := &activities_model.Notification{UserID: 2, RepoID: 1, Source: source, SubjectID: unittest.NonexistentID, Title: "stored"}
		require.NoError(t, n.LoadAttributes(t.Context()))
		assert.Equal(t, "stored", n.DisplayTitle())
		assert.Equal(t, "/user2/repo1", n.Link(t.Context()))
	}
}

func TestNotificationLoadSubject(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	// a deleted comment must not hide the issue
	issue := &activities_model.Notification{UserID: 2, RepoID: 1, Source: activities_model.NotificationSourceIssue, SubjectID: 1, CommentID: unittest.NonexistentID}
	assert.True(t, issues_model.IsErrCommentNotExist(issue.LoadAttributes(t.Context())))
	assert.Equal(t, "issue1", issue.DisplayTitle())

	load := func() []string {
		single := &activities_model.Notification{UserID: 2, RepoID: 1, Source: activities_model.NotificationSourceRelease, SubjectID: 1, Title: "stored"}
		listed := *single
		require.NoError(t, single.LoadAttributes(t.Context()))
		_, err := activities_model.NotificationList{&listed}.LoadAttributes(t.Context())
		require.NoError(t, err)
		assert.Equal(t, single.Link(t.Context()), listed.Link(t.Context()))
		return []string{single.DisplayTitle(), listed.DisplayTitle()}
	}
	update := func(rel *repo_model.Release) {
		_, err := db.GetEngine(t.Context()).ID(1).Cols("title", "is_draft").Update(rel)
		require.NoError(t, err)
	}
	update(&repo_model.Release{Title: "renamed"})
	assert.Equal(t, []string{"renamed", "renamed"}, load())
	update(&repo_model.Release{})
	assert.Equal(t, []string{"v1.1", "v1.1"}, load())
	update(&repo_model.Release{Title: "secret", IsDraft: true})
	assert.Equal(t, []string{"stored", "stored"}, load())
}
