// Copyright 2016 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package activities

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
	"xorm.io/xorm/schemas"
)

type (
	// NotificationStatus is the status of the notification (read or unread)
	NotificationStatus uint8
	// NotificationSource is the source of the notification (issue, PR, commit, etc)
	NotificationSource uint8
)

const (
	// NotificationStatusUnread represents an unread notification
	NotificationStatusUnread NotificationStatus = iota + 1
	// NotificationStatusRead represents a read notification
	NotificationStatusRead
	// NotificationStatusPinned represents a pinned notification
	NotificationStatusPinned
)

const (
	// NotificationSourceIssue is a notification of an issue
	NotificationSourceIssue NotificationSource = iota + 1
	// NotificationSourcePullRequest is a notification of a pull request
	NotificationSourcePullRequest
	// NotificationSourceCommit is a notification of a commit
	NotificationSourceCommit
	// NotificationSourceRepository is a notification for a repository
	NotificationSourceRepository
	// NotificationSourceRelease is a notification for a release
	NotificationSourceRelease
)

// Notification represents a notification
type Notification struct {
	ID     int64 `xorm:"pk autoincr"`
	UserID int64 `xorm:"NOT NULL"`
	RepoID int64 `xorm:"NOT NULL"`

	Status NotificationStatus `xorm:"SMALLINT NOT NULL"`
	Source NotificationSource `xorm:"SMALLINT NOT NULL"`

	// SubjectID is an issue or release ID, SubjectRef is a commit SHA. A repository notification has neither.
	SubjectID  int64  `xorm:"NOT NULL DEFAULT 0"`
	SubjectRef string `xorm:"VARCHAR(64) NOT NULL DEFAULT ''"`

	// Title is shown when the subject can not be loaded anymore
	Title string `xorm:"VARCHAR(255) NOT NULL DEFAULT ''"`

	CommentID int64

	UpdatedBy int64 `xorm:"NOT NULL"`

	Issue      *issues_model.Issue    `xorm:"-"`
	Repository *repo_model.Repository `xorm:"-"`
	Comment    *issues_model.Comment  `xorm:"-"`
	User       *user_model.User       `xorm:"-"`
	Release    *repo_model.Release    `xorm:"-"`

	CreatedUnix timeutil.TimeStamp `xorm:"created NOT NULL"`
	UpdatedUnix timeutil.TimeStamp `xorm:"updated NOT NULL"`
}

// IssueID returns the issue this notification is about, or 0 for other sources.
func (n *Notification) IssueID() int64 {
	if n.Source == NotificationSourceIssue || n.Source == NotificationSourcePullRequest {
		return n.SubjectID
	}
	return 0
}

// ReleaseID returns the release this notification is about, or 0 for other sources.
func (n *Notification) ReleaseID() int64 {
	if n.Source == NotificationSourceRelease {
		return n.SubjectID
	}
	return 0
}

// CommitID returns the commit sha this notification is about, or "" for other sources.
func (n *Notification) CommitID() string {
	if n.Source == NotificationSourceCommit {
		return n.SubjectRef
	}
	return ""
}

// TableIndices implements xorm's TableIndices interface
func (n *Notification) TableIndices() []*schemas.Index {
	indices := make([]*schemas.Index, 0, 7)
	usuuIndex := schemas.NewIndex("u_s_uu", schemas.IndexType)
	usuuIndex.AddColumn("user_id", "status", "updated_unix")
	indices = append(indices, usuuIndex)

	userIDIndex := schemas.NewIndex("idx_notification_user_id", schemas.IndexType)
	userIDIndex.AddColumn("user_id")
	indices = append(indices, userIDIndex)

	repoIDIndex := schemas.NewIndex("idx_notification_repo_id", schemas.IndexType)
	repoIDIndex.AddColumn("repo_id")
	indices = append(indices, repoIDIndex)

	statusIndex := schemas.NewIndex("idx_notification_status", schemas.IndexType)
	statusIndex.AddColumn("status")
	indices = append(indices, statusIndex)

	updatedByIndex := schemas.NewIndex("idx_notification_updated_by", schemas.IndexType)
	updatedByIndex.AddColumn("updated_by")
	indices = append(indices, updatedByIndex)

	// the unique index below leads with user_id, so subject-only lookups and deletions need their own
	subjectIndex := schemas.NewIndex("idx_notification_subject", schemas.IndexType)
	subjectIndex.AddColumn("source", "subject_id")
	indices = append(indices, subjectIndex)

	uniqueNotificationKey := schemas.NewIndex("unique_notification_subject", schemas.UniqueType)
	uniqueNotificationKey.AddColumn("user_id", "repo_id", "source", "subject_id", "subject_ref")
	indices = append(indices, uniqueNotificationKey)

	return indices
}

func init() {
	db.RegisterModel(new(Notification))
}

// NotificationSourceForIssue returns the notification source matching the issue type
func NotificationSourceForIssue(issue *issues_model.Issue) NotificationSource {
	return util.Iif(issue.IsPull, NotificationSourcePullRequest, NotificationSourceIssue)
}

// CreateOrReopenNotification notifies a user about a repository, commit or release, and reports whether
// the user's unread count changed. A known commit stays as it is, because merging pushes the same commit again.
func CreateOrReopenNotification(ctx context.Context, n *Notification) (bool, error) {
	existing, err := findNotificationBySubject(ctx, n)
	if err != nil {
		return false, err
	}
	if existing == nil {
		n.Status = NotificationStatusUnread
		insertErr := db.Insert(ctx, n)
		if insertErr == nil {
			return true, nil
		}
		// another queue worker may have inserted the same notification
		if existing, err = findNotificationBySubject(ctx, n); err != nil || existing == nil {
			return false, insertErr
		}
	}
	if existing.Source == NotificationSourceCommit {
		return false, nil
	}

	cols := []string{"updated_by", "title"}
	reopen := existing.Status == NotificationStatusRead
	if reopen {
		cols = append(cols, "status")
	}
	_, err = db.GetEngine(ctx).ID(existing.ID).Cols(cols...).
		Update(&Notification{UpdatedBy: n.UpdatedBy, Title: n.Title, Status: NotificationStatusUnread})
	return reopen && err == nil, err
}

// findNotificationBySubject returns nil if the user has no notification for the subject
func findNotificationBySubject(ctx context.Context, subject *Notification) (*Notification, error) {
	notification := new(Notification)
	has, err := db.GetEngine(ctx).Where(builder.Eq{
		"user_id":     subject.UserID,
		"repo_id":     subject.RepoID,
		"source":      subject.Source,
		"subject_id":  subject.SubjectID,
		"subject_ref": subject.SubjectRef,
	}).Get(notification)
	if err != nil || !has {
		return nil, err
	}
	return notification, nil
}

func createIssueNotification(ctx context.Context, userID int64, issue *issues_model.Issue, commentID, updatedByID int64) error {
	notification := &Notification{
		Source:    NotificationSourceForIssue(issue),
		UserID:    userID,
		RepoID:    issue.RepoID,
		SubjectID: issue.ID,
		Title:     issue.Title,
		Status:    NotificationStatusUnread,
		CommentID: commentID,
		UpdatedBy: updatedByID,
	}
	insertErr := db.Insert(ctx, notification)
	if insertErr == nil {
		return nil
	}
	// another queue worker may have inserted the same notification
	existing, err := findNotificationBySubject(ctx, notification)
	if err != nil || existing == nil {
		return insertErr
	}
	return updateIssueNotification(ctx, existing, issue, commentID, updatedByID)
}

func updateIssueNotification(ctx context.Context, notification *Notification, issue *issues_model.Issue, commentID, updatedByID int64) error {
	// NOTICE: Only update comment id when the before notification on this issue is read, otherwise you may miss some old comments.
	// Always update so that updated_unix moves the notification to the top of the list
	// Actually, it's unclear what UpdatedBy is used for, or maybe not used at all, or maybe it should just be dropped.
	cols := []string{"updated_by", "title"}
	notification.UpdatedBy = updatedByID
	notification.Title = issue.Title
	if notification.Status == NotificationStatusRead {
		notification.Status = NotificationStatusUnread
		notification.CommentID = commentID
		cols = append(cols, "status", "comment_id")
	}

	_, err := db.GetEngine(ctx).ID(notification.ID).Cols(cols...).Update(notification)
	return err
}

func issueNotificationCond(issueID int64) builder.Cond {
	return builder.In("source", NotificationSourceIssue, NotificationSourcePullRequest).And(builder.Eq{"subject_id": issueID})
}

// GetIssueNotification return the notification about an issue
func GetIssueNotification(ctx context.Context, userID, issueID int64) (*Notification, error) {
	notification := new(Notification)
	has, err := db.GetEngine(ctx).Where(issueNotificationCond(issueID)).And("user_id = ?", userID).Get(notification)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, db.ErrNotExist{Resource: "notification", ID: issueID}
	}
	return notification, nil
}

// LoadAttributes loads the repo, subject, user and comment of a notification. A missing issue or release
// is not an error, the notification is then rendered from its stored title.
func (n *Notification) LoadAttributes(ctx context.Context) error {
	if err := n.loadRepo(ctx); err != nil {
		return err
	}
	if err := n.loadIssue(ctx); err != nil && !errors.Is(err, util.ErrNotExist) {
		return err
	}
	if err := n.loadRelease(ctx); err != nil && !errors.Is(err, util.ErrNotExist) {
		return err
	}
	if err := n.loadUser(ctx); err != nil {
		return err
	}
	return n.loadComment(ctx)
}

func (n *Notification) loadRepo(ctx context.Context) (err error) {
	if n.Repository == nil {
		n.Repository, err = repo_model.GetRepositoryByID(ctx, n.RepoID)
		if err != nil {
			return fmt.Errorf("getRepositoryByID [%d]: %w", n.RepoID, err)
		}
	}
	return nil
}

func (n *Notification) loadIssue(ctx context.Context) (err error) {
	if n.Issue == nil && n.IssueID() != 0 {
		n.Issue, err = issues_model.GetIssueByID(ctx, n.IssueID())
		if err != nil {
			return fmt.Errorf("getIssueByID [%d]: %w", n.IssueID(), err)
		}
		return n.Issue.LoadAttributes(ctx)
	}
	return nil
}

func (n *Notification) loadComment(ctx context.Context) (err error) {
	if n.Comment == nil && n.CommentID != 0 {
		n.Comment, err = issues_model.GetCommentByID(ctx, n.CommentID)
		if err != nil {
			if issues_model.IsErrCommentNotExist(err) {
				return issues_model.ErrCommentNotExist{
					ID:      n.CommentID,
					IssueID: n.IssueID(),
				}
			}
			return err
		}
	}
	return nil
}

func (n *Notification) loadRelease(ctx context.Context) error {
	if n.Release != nil || n.ReleaseID() == 0 {
		return nil
	}
	release, err := repo_model.GetReleaseByID(ctx, n.ReleaseID())
	if err != nil {
		return fmt.Errorf("GetReleaseByID [%d]: %w", n.ReleaseID(), err)
	}
	n.setRelease(release)
	return nil
}

func (n *Notification) setRelease(release *repo_model.Release) {
	if release.IsDraft { // only writers may see drafts, and a published release can become one again
		return
	}
	n.Release = release
	n.Release.Repo = n.Repository
}

func (n *Notification) loadUser(ctx context.Context) (err error) {
	if n.User == nil {
		n.User, err = user_model.GetUserByID(ctx, n.UserID)
		if err != nil {
			return fmt.Errorf("getUserByID [%d]: %w", n.UserID, err)
		}
	}
	return nil
}

// GetRepo returns the repo of the notification
func (n *Notification) GetRepo(ctx context.Context) (*repo_model.Repository, error) {
	return n.Repository, n.loadRepo(ctx)
}

// GetIssue returns the issue of the notification
func (n *Notification) GetIssue(ctx context.Context) (*issues_model.Issue, error) {
	return n.Issue, n.loadIssue(ctx)
}

// HTMLURL formats a URL-string to the notification, or to its repository if the subject is gone
func (n *Notification) HTMLURL(ctx context.Context) string {
	switch n.Source {
	case NotificationSourceIssue, NotificationSourcePullRequest:
		if n.Issue != nil && n.Comment != nil {
			return n.Comment.HTMLURL(ctx)
		} else if n.Issue != nil {
			return n.Issue.HTMLURL(ctx)
		}
	case NotificationSourceCommit:
		return n.Repository.HTMLURL(ctx) + "/commit/" + url.PathEscape(n.SubjectRef)
	case NotificationSourceRelease:
		if n.Release != nil {
			return n.Release.HTMLURL()
		}
	}
	return n.Repository.HTMLURL(ctx)
}

// Link formats a relative URL-string to the notification, or to its repository if the subject is gone
func (n *Notification) Link(ctx context.Context) string {
	switch n.Source {
	case NotificationSourceIssue, NotificationSourcePullRequest:
		if n.Issue != nil && n.Comment != nil {
			return n.Comment.Link(ctx)
		} else if n.Issue != nil {
			return n.Issue.Link()
		}
	case NotificationSourceCommit:
		return n.Repository.Link() + "/commit/" + url.PathEscape(n.SubjectRef)
	case NotificationSourceRelease:
		if n.Release != nil {
			return n.Release.Link()
		}
	}
	return n.Repository.Link()
}

// IconName returns the icon for a notification whose live issue is not available
func (n *Notification) IconName() string {
	switch n.Source {
	case NotificationSourceIssue:
		return "octicon-issue-opened"
	case NotificationSourcePullRequest:
		return "octicon-git-pull-request"
	case NotificationSourceCommit:
		return "octicon-git-commit"
	case NotificationSourceRelease:
		return "octicon-tag"
	default:
		return "octicon-repo"
	}
}

// DisplayTitle returns the current title of the subject, or the stored one if the subject is gone
func (n *Notification) DisplayTitle() string {
	switch {
	case n.Issue != nil:
		return n.Issue.Title
	case n.Release != nil:
		return util.IfZero(n.Release.Title, n.Release.TagName)
	case n.Title != "":
		return n.Title
	default:
		return n.Repository.FullName()
	}
}

// CanBeReadWith returns whether the permission of the notified user still allows to read the subject
func (n *Notification) CanBeReadWith(perm access_model.Permission) bool {
	switch n.Source {
	case NotificationSourceIssue, NotificationSourcePullRequest:
		return perm.CanReadIssuesOrPulls(n.Source == NotificationSourcePullRequest)
	case NotificationSourceCommit:
		return perm.CanRead(unit.TypeCode)
	case NotificationSourceRelease:
		return perm.CanRead(unit.TypeReleases)
	default:
		return perm.HasAnyUnitAccessOrPublicAccess()
	}
}

// APIURL formats a URL-string to the notification
func (n *Notification) APIURL() string {
	return setting.AppURL + "api/v1/notifications/threads/" + strconv.FormatInt(n.ID, 10)
}

// UserIDCount is a simple coalition of UserID and Count
type UserIDCount struct {
	UserID int64
	Count  int64
}

// SetIssueReadBy sets issue to be read by given user. The bool result is true
// when the unread count actually decreased, so callers can skip a push on no-op.
func SetIssueReadBy(ctx context.Context, issueID, userID int64) (bool, error) {
	if err := issues_model.UpdateIssueUserByRead(ctx, userID, issueID); err != nil {
		return false, err
	}

	return markNotificationRead(ctx, userID, issueNotificationCond(issueID))
}

// SetRepoReadBy sets repo to be visited by given user.
func SetRepoReadBy(ctx context.Context, userID, repoID int64) (bool, error) {
	return markNotificationRead(ctx, userID, builder.Eq{"repo_id": repoID, "source": NotificationSourceRepository})
}

// SetReleaseReadBy sets release to be read by given user.
func SetReleaseReadBy(ctx context.Context, userID, repoID, releaseID int64) (bool, error) {
	return markNotificationRead(ctx, userID, builder.Eq{"repo_id": repoID, "source": NotificationSourceRelease, "subject_id": releaseID})
}

// SetCommitReadBy sets commit to be read by given user.
func SetCommitReadBy(ctx context.Context, userID, repoID int64, commitID string) (bool, error) {
	return markNotificationRead(ctx, userID, builder.Eq{"repo_id": repoID, "source": NotificationSourceCommit, "subject_ref": commitID})
}

// markNotificationRead reports whether an unread notification was changed
func markNotificationRead(ctx context.Context, userID int64, subject builder.Cond) (bool, error) {
	count, err := db.GetEngine(ctx).
		Where(builder.Eq{"user_id": userID, "status": NotificationStatusUnread}.And(subject)).
		Cols("status").
		Update(&Notification{Status: NotificationStatusRead})
	return count > 0, err
}

// SetNotificationStatus change the notification status
func SetNotificationStatus(ctx context.Context, notificationID int64, user *user_model.User, status NotificationStatus) (*Notification, error) {
	notification, err := GetNotificationByID(ctx, notificationID)
	if err != nil {
		return notification, err
	}

	if notification.UserID != user.ID {
		return nil, fmt.Errorf("Can't change notification of another user: %d, %d", notification.UserID, user.ID)
	}

	notification.Status = status

	_, err = db.GetEngine(ctx).ID(notificationID).Cols("status").Update(notification)
	return notification, err
}

// GetNotificationByID return notification by ID
func GetNotificationByID(ctx context.Context, notificationID int64) (*Notification, error) {
	notification := new(Notification)
	ok, err := db.GetEngine(ctx).
		Where("id = ?", notificationID).
		Get(notification)
	if err != nil {
		return nil, err
	}

	if !ok {
		return nil, db.ErrNotExist{Resource: "notification", ID: notificationID}
	}

	return notification, nil
}

func GetNotificationsByIDs(ctx context.Context, ids []int64, userID int64) (ret NotificationList, _ error) {
	err := db.GetEngine(ctx).
		Where("user_id = ?", userID).And(builder.In("id", ids)).
		Find(&ret)
	return ret, err
}

// UpdateNotificationStatuses updates the statuses of all of a user's notifications
// that are of the currentStatus type to the desiredStatus. Returns the number of
// rows actually changed so callers can skip downstream work on a no-op.
func UpdateNotificationStatuses(ctx context.Context, user *user_model.User, currentStatus, desiredStatus NotificationStatus) (int64, error) {
	n := &Notification{Status: desiredStatus, UpdatedBy: user.ID}
	return db.GetEngine(ctx).
		Where("user_id = ? AND status = ?", user.ID, currentStatus).
		Cols("status", "updated_by", "updated_unix").
		Update(n)
}
