// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"context"
	"strings"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
	gitea_context "gitea.dev/services/context"

	"xorm.io/builder"
)

func FormalRenderHelperFuncs() *markup.RenderHelperFuncs {
	return &markup.RenderHelperFuncs{
		RenderRepoFileCodePreview: renderRepoFileCodePreview,
		RenderRepoIssueIconTitle:  renderRepoIssueIconTitle,
		IsRepoIssueIndexExisting: func(ctx context.Context, repoID, index int64) bool {
			exist, err := db.Exist[issues_model.Issue](ctx, builder.Eq{"repo_id": repoID, "`index`": index})
			if err != nil {
				log.Error("IsRepoIssueIndexExisting: %v", err)
				return true // keep the link when it can't be checked
			}
			return exist
		},
		IsUsernameMentionable: func(ctx context.Context, username string) bool {
			mentionedUser, err := user.GetUserByName(ctx, username)
			if err != nil {
				return false
			}

			giteaCtx := gitea_context.GetWebContext(ctx)
			if giteaCtx == nil {
				// when using general context, use user's visibility to check
				return mentionedUser.Visibility.IsPublic()
			}

			// when using gitea context (web context), use user's visibility and user's permission to check
			return user.IsUserVisibleToViewer(giteaCtx, mentionedUser, giteaCtx.Doer)
		},
		IsCurrentUsername: func(ctx context.Context, username string) bool {
			giteaCtx := gitea_context.GetWebContext(ctx)
			return giteaCtx != nil && giteaCtx.Doer != nil && strings.EqualFold(giteaCtx.Doer.Name, username)
		},
	}
}
