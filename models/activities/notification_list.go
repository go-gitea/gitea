// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package activities

import (
	"context"
	"slices"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// FindNotificationOptions represent the filters for notifications. If an ID is 0 it will be ignored.
type FindNotificationOptions struct {
	db.ListOptions
	UserID            int64
	RepoID            int64
	IssueID           int64
	CommitID          string
	Status            []NotificationStatus
	Source            []NotificationSource
	UpdatedAfterUnix  int64
	UpdatedBeforeUnix int64
}

// ToCond will convert each condition into a xorm-Cond
func (opts FindNotificationOptions) ToConds() builder.Cond {
	cond := builder.NewCond()
	if opts.UserID != 0 {
		cond = cond.And(builder.Eq{"notification.user_id": opts.UserID})
	}
	if opts.RepoID != 0 {
		cond = cond.And(builder.Eq{"notification.repo_id": opts.RepoID})
	}
	if opts.IssueID != 0 {
		cond = cond.And(builder.Eq{"notification.issue_id": opts.IssueID})
	}
	if opts.CommitID != "" {
		cond = cond.And(builder.Eq{"notification.commit_id": opts.CommitID})
	}
	if len(opts.Status) > 0 {
		if len(opts.Status) == 1 {
			cond = cond.And(builder.Eq{"notification.status": opts.Status[0]})
		} else {
			cond = cond.And(builder.In("notification.status", opts.Status))
		}
	}
	if len(opts.Source) > 0 {
		cond = cond.And(builder.In("notification.source", opts.Source))
	}
	if opts.UpdatedAfterUnix != 0 {
		cond = cond.And(builder.Gte{"notification.updated_unix": opts.UpdatedAfterUnix})
	}
	if opts.UpdatedBeforeUnix != 0 {
		cond = cond.And(builder.Lte{"notification.updated_unix": opts.UpdatedBeforeUnix})
	}
	return cond
}

func (opts FindNotificationOptions) ToOrders() string {
	return "notification.updated_unix DESC"
}

// CreateOrUpdateIssueNotifications creates an issue notification
// for each watcher, or updates it if already exists
// receiverID > 0 just send to receiver, else send to all watcher
// Returns the set of user IDs whose notification rows were created or updated.
func CreateOrUpdateIssueNotifications(ctx context.Context, issueID, commentID, notificationAuthorID, receiverID int64) ([]int64, error) {
	// init
	var toNotify container.Set[int64]
	issue, err := issues_model.GetIssueByID(ctx, issueID)
	if err != nil {
		return nil, err
	}

	if receiverID > 0 {
		toNotify = make(container.Set[int64], 1)
		toNotify.Add(receiverID)
	} else {
		toNotify = make(container.Set[int64], 32)
		issueWatches, err := issues_model.GetIssueWatchersIDs(ctx, issueID, true)
		if err != nil {
			return nil, err
		}
		toNotify.AddMultiple(issueWatches...)
		if !(issue.IsPull && issues_model.HasWorkInProgressPrefix(issue.Title)) {
			watchType := util.Iif(issue.IsPull, repo_model.WatchPullRequests, repo_model.WatchIssues)
			repoWatches, err := repo_model.GetRepoWatchersIDs(ctx, issue.RepoID, watchType)
			if err != nil {
				return nil, err
			}
			toNotify.AddMultiple(repoWatches...)
		}
		issueParticipants, err := issue.GetParticipantIDsByIssue(ctx)
		if err != nil {
			return nil, err
		}
		toNotify.AddMultiple(issueParticipants...)
		issueAssignees, err := issues_model.GetAssigneeIDsByIssue(ctx, issueID)
		if err != nil {
			return nil, err
		}
		toNotify.AddMultiple(issueAssignees...)
		if issue.IsPull {
			issueReviewers, err := issues_model.GetPullRequestRequestedReviewerIDs(ctx, issueID)
			if err != nil {
				return nil, err
			}
			toNotify.AddMultiple(issueReviewers...)
		}

		// don't notify user who cause notification
		delete(toNotify, notificationAuthorID)
		// explicit unwatch on issue
		issueUnWatches, err := issues_model.GetIssueWatchersIDs(ctx, issueID, false)
		if err != nil {
			return nil, err
		}
		for _, id := range issueUnWatches {
			toNotify.Remove(id)
		}
	}

	return createOrUpdateNotifications(ctx, &Notification{
		RepoID:    issue.RepoID,
		IssueID:   issue.ID,
		CommentID: commentID,
		UpdatedBy: notificationAuthorID,
		Source:    util.Iif(issue.IsPull, NotificationSourcePullRequest, NotificationSourceIssue),
	}, util.Iif(issue.IsPull, unit.TypePullRequests, unit.TypeIssues), FindNotificationOptions{IssueID: issueID}, toNotify)
}

func CreateOrUpdateCommitNotifications(ctx context.Context, repoID int64, commitSHA string, commentID, notificationAuthorID, receiverID int64) ([]int64, error) {
	toNotify := make(container.Set[int64])
	if receiverID > 0 {
		toNotify.Add(receiverID)
	} else {
		posterIDs, err := issues_model.GetCommitCommentPosterIDs(ctx, repoID, commitSHA)
		if err != nil {
			return nil, err
		}
		watcherIDs, err := repo_model.GetRepoAllActivityWatchersIDs(ctx, repoID)
		if err != nil {
			return nil, err
		}
		toNotify.AddMultiple(posterIDs...)
		toNotify.AddMultiple(watcherIDs...)
		toNotify.Remove(notificationAuthorID)
	}

	return createOrUpdateNotifications(ctx, &Notification{
		RepoID:    repoID,
		CommitID:  commitSHA,
		CommentID: commentID,
		UpdatedBy: notificationAuthorID,
		Source:    NotificationSourceCommit,
	}, unit.TypeCode, FindNotificationOptions{UserID: receiverID, RepoID: repoID, CommitID: commitSHA, Source: []NotificationSource{NotificationSourceCommit}}, toNotify)
}

func createOrUpdateNotifications(ctx context.Context, target *Notification, unitType unit.Type, findOpts FindNotificationOptions, toNotify container.Set[int64]) ([]int64, error) {
	// muting the repository outranks every other source, including mentions
	ignorers, err := repo_model.GetRepoIgnorersIDs(ctx, target.RepoID)
	if err != nil {
		return nil, err
	}
	for _, id := range ignorers {
		toNotify.Remove(id)
	}

	if err := target.loadRepo(ctx); err != nil {
		return nil, err
	}
	existing, err := db.Find[Notification](ctx, findOpts)
	if err != nil {
		return nil, err
	}

	notifiedIDs := make([]int64, 0, len(toNotify))
	for userID := range toNotify {
		target.Repository.Units = nil
		user, err := user_model.GetUserByID(ctx, userID)
		if err != nil {
			if user_model.IsErrUserNotExist(err) {
				continue
			}

			return nil, err
		}
		if !access_model.CheckRepoUnitUser(ctx, target.Repository, user, unitType) {
			continue
		}

		var notification *Notification
		if idx := slices.IndexFunc(existing, func(notification *Notification) bool { return notification.UserID == userID }); idx >= 0 {
			notification = existing[idx]
		} else {
			inserted := *target
			inserted.UserID = userID
			inserted.Status = NotificationStatusUnread
			insertErr := db.Insert(ctx, &inserted)
			if insertErr == nil {
				notifiedIDs = append(notifiedIDs, userID)
				continue
			}
			userOpts := findOpts // a concurrent worker may have inserted it first
			userOpts.UserID = userID
			found, err := db.Find[Notification](ctx, userOpts)
			if err != nil || len(found) == 0 {
				return nil, insertErr
			}
			notification = found[0]
		}

		// NOTICE: Only update comment id when the before notification on this issue is read, otherwise you may miss some old comments.
		// Always update so that updated_unix moves the notification to the top of the list
		// Actually, it's unclear what UpdatedBy is used for, or maybe not used at all, or maybe it should just be dropped.
		notification.UpdatedBy = target.UpdatedBy
		cols := []string{"updated_by"}
		if notification.Status == NotificationStatusRead {
			notification.Status = NotificationStatusUnread
			notification.CommentID = target.CommentID
			cols = append(cols, "status", "comment_id")
		}
		if _, err = db.GetEngine(ctx).ID(notification.ID).Cols(cols...).Update(notification); err != nil {
			return nil, err
		}
		notifiedIDs = append(notifiedIDs, userID)
	}
	return notifiedIDs, nil
}

// NotificationList contains a list of notifications
type NotificationList []*Notification

// LoadAttributes load Repo Issue User and Comment if not loaded
func (nl NotificationList) LoadAttributes(ctx context.Context) error {
	if _, _, err := nl.LoadRepos(ctx); err != nil {
		return err
	}
	if _, err := nl.LoadIssues(ctx); err != nil {
		return err
	}
	if _, err := nl.LoadUsers(ctx); err != nil {
		return err
	}
	if _, err := nl.LoadComments(ctx); err != nil {
		return err
	}
	return nil
}

func (nl NotificationList) getPendingRepoIDs() []int64 {
	return container.FilterSlice(nl, func(n *Notification) (int64, bool) {
		if n.Repository != nil {
			return 0, false
		}
		return n.RepoID, true
	})
}

// LoadRepos loads repositories from database
func (nl NotificationList) LoadRepos(ctx context.Context) (repo_model.RepositoryList, []int, error) {
	if len(nl) == 0 {
		return repo_model.RepositoryList{}, []int{}, nil
	}

	repoIDs := nl.getPendingRepoIDs()
	repos := make(map[int64]*repo_model.Repository, len(repoIDs))
	err := db.QueryAndProcessByChunk(repoIDs, func(chunk []int64) (out []*repo_model.Repository, err error) {
		err = db.GetEngine(ctx).In("id", chunk).Find(&out)
		return out, err
	}, func(repo *repo_model.Repository) error {
		repos[repo.ID] = repo
		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	failed := []int{}

	reposList := make(repo_model.RepositoryList, 0, len(repoIDs))
	for i, notification := range nl {
		if notification.Repository == nil {
			notification.Repository = repos[notification.RepoID]
		}
		if notification.Repository == nil {
			log.Error("Notification[%d]: RepoID: %d not found", notification.ID, notification.RepoID)
			failed = append(failed, i)
			continue
		}
		var found bool
		for _, r := range reposList {
			if r.ID == notification.RepoID {
				found = true
				break
			}
		}
		if !found {
			reposList = append(reposList, notification.Repository)
		}
	}
	return reposList, failed, nil
}

func (nl NotificationList) getPendingIssueIDs() []int64 {
	ids := make(container.Set[int64], len(nl))
	for _, notification := range nl {
		if notification.Issue != nil {
			continue
		}
		ids.Add(notification.IssueID)
	}
	return ids.Values()
}

// LoadIssues loads issues from database
func (nl NotificationList) LoadIssues(ctx context.Context) ([]int, error) {
	if len(nl) == 0 {
		return []int{}, nil
	}

	issueIDs := nl.getPendingIssueIDs()
	issues := make(map[int64]*issues_model.Issue, len(issueIDs))
	err := db.QueryAndProcessByChunk(issueIDs, func(chunk []int64) (out []*issues_model.Issue, err error) {
		err = db.GetEngine(ctx).In("id", chunk).Find(&out)
		return out, err
	}, func(issue *issues_model.Issue) error {
		issues[issue.ID] = issue
		return nil
	})
	if err != nil {
		return nil, err
	}

	failures := []int{}

	for i, notification := range nl {
		if notification.Issue == nil {
			notification.Issue = issues[notification.IssueID]
			if notification.Issue == nil {
				if notification.IssueID != 0 {
					log.Error("Notification[%d]: IssueID: %d Not Found", notification.ID, notification.IssueID)
					failures = append(failures, i)
				}
				continue
			}
			notification.Issue.Repo = notification.Repository
		}
	}
	return failures, nil
}

// Without returns the notification list without the failures
func (nl NotificationList) Without(failures []int) NotificationList {
	if len(failures) == 0 {
		return nl
	}
	remaining := make([]*Notification, 0, len(nl))
	last := -1
	var i int
	for _, i = range failures {
		remaining = append(remaining, nl[last+1:i]...)
		last = i
	}
	if len(nl) > i {
		remaining = append(remaining, nl[i+1:]...)
	}
	return remaining
}

func (nl NotificationList) getPendingCommentIDs() []int64 {
	ids := make(container.Set[int64], len(nl))
	for _, notification := range nl {
		if notification.CommentID == 0 || notification.Comment != nil {
			continue
		}
		ids.Add(notification.CommentID)
	}
	return ids.Values()
}

func (nl NotificationList) getUserIDs() []int64 {
	ids := make(container.Set[int64], len(nl))
	for _, notification := range nl {
		if notification.UserID == 0 || notification.User != nil {
			continue
		}
		ids.Add(notification.UserID)
	}
	return ids.Values()
}

// LoadUsers loads users from database
func (nl NotificationList) LoadUsers(ctx context.Context) ([]int, error) {
	if len(nl) == 0 {
		return []int{}, nil
	}

	userIDs := nl.getUserIDs()
	users := make(map[int64]*user_model.User, len(userIDs))
	err := db.QueryAndProcessByChunk(userIDs, func(chunk []int64) (out []*user_model.User, err error) {
		err = db.GetEngine(ctx).In("id", chunk).Find(&out)
		return out, err
	}, func(user *user_model.User) error {
		users[user.ID] = user
		return nil
	})
	if err != nil {
		return nil, err
	}

	failures := []int{}
	for i, notification := range nl {
		if notification.UserID > 0 && notification.User == nil && users[notification.UserID] != nil {
			notification.User = users[notification.UserID]
			if notification.User == nil {
				log.Error("Notification[%d]: UserID[%d] failed to load", notification.ID, notification.UserID)
				failures = append(failures, i)
				continue
			}
		}
	}
	return failures, nil
}

// LoadComments loads comments from database
func (nl NotificationList) LoadComments(ctx context.Context) ([]int, error) {
	if len(nl) == 0 {
		return []int{}, nil
	}

	commentIDs := nl.getPendingCommentIDs()
	comments := make(map[int64]*issues_model.Comment, len(commentIDs))
	err := db.QueryAndProcessByChunk(commentIDs, func(chunk []int64) (out []*issues_model.Comment, err error) {
		err = db.GetEngine(ctx).In("id", chunk).Find(&out)
		return out, err
	}, func(comment *issues_model.Comment) error {
		comments[comment.ID] = comment
		return nil
	})
	if err != nil {
		return nil, err
	}

	failures := []int{}
	for i, notification := range nl {
		if notification.CommentID > 0 && notification.Comment == nil && comments[notification.CommentID] != nil {
			notification.Comment = comments[notification.CommentID]
			if notification.Comment == nil {
				log.Error("Notification[%d]: CommentID[%d] failed to load", notification.ID, notification.CommentID)
				failures = append(failures, i)
				continue
			}
			notification.Comment.Issue = notification.Issue
		}
	}
	return failures, nil
}

// LoadIssuePullRequests loads all issues' pull requests if possible
func (nl NotificationList) LoadIssuePullRequests(ctx context.Context) error {
	issues := make(map[int64]*issues_model.Issue, len(nl))
	for _, notification := range nl {
		if notification.Issue != nil && notification.Issue.IsPull && notification.Issue.PullRequest == nil {
			issues[notification.Issue.ID] = notification.Issue
		}
	}

	if len(issues) == 0 {
		return nil
	}

	pulls, err := issues_model.GetPullRequestByIssueIDs(ctx, util.KeysOfMap(issues))
	if err != nil {
		return err
	}

	for _, pull := range pulls {
		if issue := issues[pull.IssueID]; issue != nil {
			issue.PullRequest = pull
			issue.PullRequest.Issue = issue
		}
	}

	return nil
}
