// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"context"

	activities_model "gitea.dev/models/activities"
	perm_model "gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	api "gitea.dev/modules/structs"
)

func toActivity(ctx context.Context, ac *activities_model.Action, doer *user_model.User, apiRepo *api.Repository) *api.Activity {
	result := &api.Activity{
		ID:        ac.ID,
		UserID:    ac.UserID,
		OpType:    ac.OpType.String(),
		ActUserID: ac.ActUserID,
		ActUser:   ToUser(ctx, ac.ActUser, doer),
		RepoID:    ac.RepoID,
		Repo:      apiRepo,
		RefName:   ac.RefName,
		IsPrivate: ac.IsPrivate,
		Content:   ac.Content,
		Created:   ac.CreatedUnix.AsTime(),
	}

	if ac.Comment != nil {
		result.CommentID = ac.CommentID
		result.Comment = ToAPIComment(ctx, ac.Repo, ac.Comment)
	}

	return result
}

func convertActivityRepo(ctx context.Context, ac *activities_model.Action, doer *user_model.User) *api.Repository {
	p, err := access_model.GetDoerRepoPermission(ctx, ac.Repo, doer)
	if err != nil {
		log.Error("GetDoerRepoPermission[%d]: %v", ac.RepoID, err)
		p.AccessMode = perm_model.AccessModeNone
	}
	return ToRepo(ctx, ac.Repo, p)
}

func ToActivity(ctx context.Context, ac *activities_model.Action, doer *user_model.User) *api.Activity {
	return toActivity(ctx, ac, doer, convertActivityRepo(ctx, ac, doer))
}

func ToActivities(ctx context.Context, al activities_model.ActionList, doer *user_model.User) []*api.Activity {
	result := make([]*api.Activity, 0, len(al))
	repoCache := make(map[int64]*api.Repository)
	for _, ac := range al {
		apiRepo, ok := repoCache[ac.RepoID]
		if !ok {
			apiRepo = convertActivityRepo(ctx, ac, doer)
			repoCache[ac.RepoID] = apiRepo
		}
		result = append(result, toActivity(ctx, ac, doer, apiRepo))
	}
	return result
}
