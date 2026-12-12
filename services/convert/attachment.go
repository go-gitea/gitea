// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"context"

	repo_model "gitea.dev/models/repo"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
)

// ToAPIAttachment converts models.Attachment to api.Attachment for API usage
func ToAPIAttachment(ctx context.Context, _ *repo_model.Repository, a *repo_model.Attachment) *api.Attachment {
	return &api.Attachment{
		ID:            a.ID,
		Name:          a.Name,
		Created:       a.CreatedUnix.AsTime(),
		DownloadCount: a.DownloadCount,
		Size:          a.Size,
		Digest:        util.Iif(a.HashSHA256 != "", "sha256:"+a.HashSHA256, ""),
		UUID:          a.UUID,
		DownloadURL:   a.DownloadURL(ctx),
	}
}

func ToAPIAttachments(ctx context.Context, repo *repo_model.Repository, attachments []*repo_model.Attachment) []*api.Attachment {
	converted := make([]*api.Attachment, 0, len(attachments))
	for _, attachment := range attachments {
		converted = append(converted, ToAPIAttachment(ctx, repo, attachment))
	}
	return converted
}
