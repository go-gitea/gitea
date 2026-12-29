// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"context"
	"net/url"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/commitstatus"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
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
		creator, _ := user_model.GetUserByID(ctx, status.CreatorID)
		apiStatus.Creator = ToUser(ctx, creator, nil)
	}

	return apiStatus
}

func ToCommitStatuses(ctx context.Context, statuses []*git_model.CommitStatus) []*api.CommitStatus {
	apiStatuses := make([]*api.CommitStatus, len(statuses))
	for i, status := range statuses {
		apiStatuses[i] = ToCommitStatus(ctx, status)
	}
	return apiStatuses
}

// ToCombinedStatus combines all statuses of a commit, listOptions only limits the ones it lists
func ToCombinedStatus(ctx context.Context, commitID string, statuses []*git_model.CommitStatus, listOptions db.ListOptions, repo *api.Repository) *api.CombinedStatus {
	status := api.CombinedStatus{
		State:      commitstatus.CommitStatusPending,
		SHA:        commitID,
		TotalCount: len(statuses),
		Statuses:   ToCommitStatuses(ctx, util.PaginateSlice(statuses, listOptions.Page, listOptions.PageSize)),
		Repository: repo,
		CommitURL:  repo.URL + "/commits/" + url.PathEscape(commitID),
		URL:        repo.URL + "/commits/" + url.PathEscape(commitID) + "/status",
	}

	if combinedStatus := git_model.CalcCommitStatus(statuses); combinedStatus != nil {
		status.State = combinedStatus.State
	}
	return &status
}
