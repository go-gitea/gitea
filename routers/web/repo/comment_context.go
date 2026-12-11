// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	issues_model "gitea.dev/models/issues"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/services/context"
	"gitea.dev/services/context/upload"
	user_service "gitea.dev/services/user"
)

type commentContext struct {
	NewFormURL       string
	CreateURL        string
	ConversationURL  string
	PermalinkBaseURL string
	Origin           string
	CanAddComment    bool
	canModerate      bool
	doer             *user_model.User
}

func (c commentContext) CanEdit(posterID int64) bool {
	return c.canModerate || c.doer != nil && c.doer.ID == posterID
}

func prepareIssueCommentContext(ctx *context.Context, issue *issues_model.Issue, origin string) {
	issueLink := issue.Link()
	ctx.Data["CommentContext"] = commentContext{
		NewFormURL:       issueLink + "/files/reviews/new_comment",
		CreateURL:        issueLink + "/files/reviews/comments",
		ConversationURL:  issueLink,
		PermalinkBaseURL: issue.HTMLURL(ctx) + util.Iif(origin == "diff", "/files", ""),
		Origin:           origin,
		CanAddComment:    ctx.IsSigned && !ctx.Repo.Repository.IsArchived,
		canModerate:      ctx.Repo.Permission.IsAdmin() || ctx.Repo.Permission.CanWriteIssuesOrPulls(issue.IsPull),
		doer:             ctx.Doer,
	}
	ctx.Data["AllowedIssueReactions"] = setting.UI.Reactions
	ctx.Data["CanBlockUser"] = func(blocker, blockee *user_model.User) bool {
		return user_service.CanBlockUser(ctx, ctx.Doer, blocker, blockee)
	}
	upload.AddUploadContext(ctx, "comment")
}
