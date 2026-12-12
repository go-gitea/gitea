// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"context"
	"net/url"

	activities_model "gitea.dev/models/activities"
	access_model "gitea.dev/models/perm/access"
	"gitea.dev/modules/log"
	api "gitea.dev/modules/structs"
)

type notifRepoCacheKey struct {
	repoID int64
	userID int64
}

func convertNotificationRepo(ctx context.Context, n *activities_model.Notification) *api.Repository {
	perm, err := access_model.GetIndividualUserRepoPermission(ctx, n.Repository, n.User)
	if err != nil {
		log.Error("GetIndividualUserRepoPermission failed: %v", err)
		return nil
	}
	// if the user has been revoked access to the repo, do not leak repo or subject info
	if !perm.HasAnyUnitAccessOrPublicAccess() {
		return nil
	}
	apiRepo := ToRepo(ctx, n.Repository, perm)
	// This permission is not correct and we should not be reporting it
	for repository := apiRepo; repository != nil; repository = repository.Parent {
		repository.Permissions = nil
	}
	return apiRepo
}

func toNotificationThread(ctx context.Context, n *activities_model.Notification, repoCache map[notifRepoCacheKey]*api.Repository) *api.NotificationThread {
	result := &api.NotificationThread{
		ID:        n.ID,
		Unread:    !(n.Status == activities_model.NotificationStatusRead || n.Status == activities_model.NotificationStatusPinned),
		Pinned:    n.Status == activities_model.NotificationStatusPinned,
		UpdatedAt: n.UpdatedUnix.AsTime(),
		URL:       n.APIURL(),
	}

	// since user only get notifications when he has access to use minimal access mode
	if n.Repository == nil {
		return result
	}
	var apiRepo *api.Repository
	if repoCache != nil {
		var uid int64
		if n.User != nil {
			uid = n.User.ID
		}
		key := notifRepoCacheKey{repoID: n.Repository.ID, userID: uid}
		var ok bool
		if apiRepo, ok = repoCache[key]; !ok {
			apiRepo = convertNotificationRepo(ctx, n)
			repoCache[key] = apiRepo
		}
	} else {
		apiRepo = convertNotificationRepo(ctx, n)
	}
	if apiRepo == nil {
		return result
	}
	result.Repository = apiRepo

	// handle Subject
	switch n.Source {
	case activities_model.NotificationSourceIssue, activities_model.NotificationSourcePullRequest:
		subjectType := api.NotifySubjectIssue
		if n.Source == activities_model.NotificationSourcePullRequest {
			subjectType = api.NotifySubjectPull
		}
		result.Subject = &api.NotificationSubject{Type: subjectType}
		if n.Issue != nil {
			result.Subject.Title = n.Issue.Title
			result.Subject.URL = n.Issue.APIURL(ctx)
			result.Subject.HTMLURL = n.Issue.HTMLURL(ctx)
			result.Subject.State = api.NotifySubjectStateType(n.Issue.State())
			if comment, err := n.Issue.GetLastComment(ctx); err == nil && comment != nil {
				result.Subject.LatestCommentURL = comment.APIURL(ctx)
				result.Subject.LatestCommentHTMLURL = comment.HTMLURL(ctx)
			}
			if n.Source == activities_model.NotificationSourcePullRequest {
				if err := n.Issue.LoadPullRequest(ctx); err == nil &&
					n.Issue.PullRequest != nil &&
					n.Issue.PullRequest.HasMerged {
					result.Subject.State = api.NotifySubjectStateMerged
				}
			}
		}
	case activities_model.NotificationSourceCommit:
		commitURL := n.Repository.HTMLURL() + "/commit/" + url.PathEscape(n.CommitID)
		result.Subject = &api.NotificationSubject{
			Type:    api.NotifySubjectCommit,
			Title:   n.CommitID,
			URL:     commitURL,
			HTMLURL: commitURL,
		}
	case activities_model.NotificationSourceRepository:
		result.Subject = &api.NotificationSubject{
			Type:  api.NotifySubjectRepository,
			Title: n.Repository.FullName(),
			// FIXME: this is a relative URL, rather useless and inconsistent, but keeping for backwards compat
			URL:     n.Repository.Link(),
			HTMLURL: n.Repository.HTMLURL(),
		}
	}

	return result
}

// ToNotificationThread convert a Notification to api.NotificationThread
func ToNotificationThread(ctx context.Context, n *activities_model.Notification) *api.NotificationThread {
	return toNotificationThread(ctx, n, nil)
}

// ToNotifications convert list of Notification to api.NotificationThread list
func ToNotifications(ctx context.Context, nl activities_model.NotificationList) []*api.NotificationThread {
	result := make([]*api.NotificationThread, 0, len(nl))
	repoCache := make(map[notifRepoCacheKey]*api.Repository)
	for _, n := range nl {
		result = append(result, toNotificationThread(ctx, n, repoCache))
	}
	return result
}
