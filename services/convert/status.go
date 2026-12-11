// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"context"
	"net/url"

	git_model "gitea.dev/models/git"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/commitstatus"
	api "gitea.dev/modules/structs"
)

// ToCommitStatus converts git_model.CommitStatus to api.CommitStatus
func ToCommitStatus(ctx context.Context, status *git_model.CommitStatus) *api.CommitStatus {
	apiStatus := &api.CommitStatus{
		Created:     status.CreatedUnix.AsTime(),
		Updated:     status.CreatedUnix.AsTime(),
		State:       status.State,
		TargetURL:   status.TargetURL,
		Description: status.Description,
		ID:          status.Index,
		URL:         status.APIURL(ctx),
		Context:     status.Context,
	}

	if status.CreatorID != 0 {
		creator := status.Creator
		if creator == nil {
			creator = getStatusCreator(ctx, status.CreatorID, nil)
		}
		apiStatus.Creator = ToUser(ctx, creator, nil)
	}

	return apiStatus
}

// getStatusCreator returns the creator from the preloaded map (or the database), system users for id < 0, or nil if it does not exist
func getStatusCreator(ctx context.Context, id int64, preloaded map[int64]*user_model.User) *user_model.User {
	if id < 0 {
		_, u, _ := user_model.GetPossibleUserByID(ctx, id) // system users never hit the database
		return u
	}
	if u, ok := preloaded[id]; ok {
		return u
	}
	if preloaded != nil {
		return nil
	}
	u, _ := user_model.GetUserByID(ctx, id)
	return u
}

func ToCommitStatuses(ctx context.Context, statuses []*git_model.CommitStatus) []*api.CommitStatus {
	// load all creators with one query instead of one per status
	creatorIDs := make([]int64, 0, len(statuses))
	for _, status := range statuses {
		if status.Creator == nil && status.CreatorID > 0 {
			creatorIDs = append(creatorIDs, status.CreatorID)
		}
	}
	if creators, err := user_model.GetUsersMapByIDs(ctx, creatorIDs); err == nil {
		for _, status := range statuses {
			if status.Creator == nil && status.CreatorID != 0 {
				status.Creator = getStatusCreator(ctx, status.CreatorID, creators)
			}
		}
	}

	apiStatuses := make([]*api.CommitStatus, len(statuses))
	for i, status := range statuses {
		apiStatuses[i] = ToCommitStatus(ctx, status)
	}
	return apiStatuses
}

// ToCombinedStatus converts List of CommitStatus to a CombinedStatus
func ToCombinedStatus(ctx context.Context, commitID string, statuses []*git_model.CommitStatus, repo *api.Repository) *api.CombinedStatus {
	status := api.CombinedStatus{
		SHA:        commitID,
		TotalCount: len(statuses),
		Repository: repo,
		CommitURL:  repo.URL + "/commits/" + url.PathEscape(commitID),
		URL:        repo.URL + "/commits/" + url.PathEscape(commitID) + "/status",
	}

	combinedStatus := git_model.CalcCommitStatus(statuses)
	if combinedStatus != nil {
		status.Statuses = ToCommitStatuses(ctx, statuses)
		status.State = combinedStatus.State
	} else {
		status.State = commitstatus.CommitStatusPending
	}
	return &status
}
