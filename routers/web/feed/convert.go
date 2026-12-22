// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package feed

import (
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/renderhelper"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/services/context"

	"github.com/gorilla/feeds"
)

func toBranchLink(ctx *context.Context, act *activities_model.Action) string {
	return act.GetRepoAbsoluteLink(ctx) + "/src/branch/" + util.PathEscapeSegments(act.GetBranch())
}

func toTagLink(ctx *context.Context, act *activities_model.Action) string {
	return act.GetRepoAbsoluteLink(ctx) + "/src/tag/" + util.PathEscapeSegments(act.GetTag())
}

func toIssueLink(ctx *context.Context, act *activities_model.Action) string {
	return act.GetRepoAbsoluteLink(ctx) + "/issues/" + url.PathEscape(act.GetIssueInfos()[0])
}

func toPullLink(ctx *context.Context, act *activities_model.Action) string {
	return act.GetRepoAbsoluteLink(ctx) + "/pulls/" + url.PathEscape(act.GetIssueInfos()[0])
}

func toSrcLink(ctx *context.Context, act *activities_model.Action) string {
	return act.GetRepoAbsoluteLink(ctx) + "/src/" + util.PathEscapeSegments(act.GetBranch())
}

func toReleaseLink(ctx *context.Context, act *activities_model.Action) string {
	return act.GetRepoAbsoluteLink(ctx) + "/releases/tag/" + util.PathEscapeSegments(act.GetBranch())
}

// toAuthorEmail hides the real email address from anonymous visitors, same as convert.ToUser
func toAuthorEmail(ctx *context.Context, user *user_model.User) string {
	if !ctx.IsSigned {
		return user.GetPlaceholderEmail()
	}
	return user.GetEmail()
}

// renderCommentMarkdown renders the comment markdown to html
func renderCommentMarkdown(ctx *context.Context, act *activities_model.Action, content string, feedExcerpt bool) template.HTML {
	_ = act.LoadRepo(ctx)
	if act.Repo == nil {
		return ""
	}
	rctx := renderhelper.NewRenderContextRepoComment(ctx, act.Repo).WithUseAbsoluteLink(true)
	rctx.RenderOptions.FeedExcerpt = feedExcerpt
	rendered, err := markdown.RenderString(rctx, content)
	if err != nil {
		return ""
	}
	return rendered
}

// feedActionsToFeedItems convert gitea's Action feed to feeds Item
func feedActionsToFeedItems(ctx *context.Context, actions activities_model.ActionList) (items []*feeds.Item, err error) {
	renderUtils := templates.NewRenderUtils(ctx)
	for _, act := range actions {
		act.LoadActUser(ctx)

		// TODO: the code seems quite strange (maybe not right)
		// sometimes it uses text content but sometimes it uses HTML content
		// it should clearly defines which kind of content it should use for the feed items: plan text or rich HTML
		var title, desc string
		var content template.HTML

		link := &feeds.Link{Href: act.GetCommentHTMLURL(ctx)}

		issueRef := act.ShortRepoPath(ctx) + "#" + act.GetIssueInfos()[0]

		// title
		title = act.ActUser.GetDisplayName() + " "
		switch act.OpType {
		case activities_model.ActionCreateRepo:
			title += ctx.Locale.TrString("action.create_repo", map[string]any{"repo": act.ShortRepoPath(ctx)})
			link.Href = act.GetRepoAbsoluteLink(ctx)
		case activities_model.ActionRenameRepo:
			title += ctx.Locale.TrString("action.rename_repo", map[string]any{"oldRepo": act.GetContent(), "newRepo": act.ShortRepoPath(ctx)})
			link.Href = act.GetRepoAbsoluteLink(ctx)
		case activities_model.ActionCommitRepo:
			link.Href = toBranchLink(ctx, act)
			if len(act.Content) != 0 {
				title += ctx.Locale.TrString("action.commit_repo", map[string]any{"branch": act.GetBranch(), "repo": act.ShortRepoPath(ctx)})
			} else {
				title += ctx.Locale.TrString("action.create_branch", map[string]any{"branch": act.GetBranch(), "repo": act.ShortRepoPath(ctx)})
			}
		case activities_model.ActionCreateIssue:
			link.Href = toIssueLink(ctx, act)
			title += ctx.Locale.TrString("action.create_issue", map[string]any{"issue": issueRef})
		case activities_model.ActionCreatePullRequest:
			link.Href = toPullLink(ctx, act)
			title += ctx.Locale.TrString("action.create_pull_request", map[string]any{"pull": issueRef})
		case activities_model.ActionTransferRepo:
			link.Href = act.GetRepoAbsoluteLink(ctx)
			title += ctx.Locale.TrString("action.transfer_repo", map[string]any{"oldRepo": act.GetContent(), "newRepo": act.ShortRepoPath(ctx)})
		case activities_model.ActionPushTag:
			link.Href = toTagLink(ctx, act)
			title += ctx.Locale.TrString("action.push_tag", map[string]any{"tag": act.GetTag(), "repo": act.ShortRepoPath(ctx)})
		case activities_model.ActionCommentIssue:
			if link.Href == "#" {
				link.Href = toIssueLink(ctx, act)
			}
			title += ctx.Locale.TrString("action.comment_issue", map[string]any{"issue": issueRef})
		case activities_model.ActionMergePullRequest:
			if link.Href == "#" {
				link.Href = toPullLink(ctx, act)
			}
			title += ctx.Locale.TrString("action.merge_pull_request", map[string]any{"pull": issueRef})
		case activities_model.ActionAutoMergePullRequest:
			if link.Href == "#" {
				link.Href = toPullLink(ctx, act)
			}
			title += ctx.Locale.TrString("action.auto_merge_pull_request", map[string]any{"pull": issueRef})
		case activities_model.ActionCloseIssue:
			if link.Href == "#" {
				link.Href = toIssueLink(ctx, act)
			}
			title += ctx.Locale.TrString("action.close_issue", map[string]any{"issue": issueRef})
		case activities_model.ActionReopenIssue:
			if link.Href == "#" {
				link.Href = toIssueLink(ctx, act)
			}
			title += ctx.Locale.TrString("action.reopen_issue", map[string]any{"issue": issueRef})
		case activities_model.ActionClosePullRequest:
			if link.Href == "#" {
				link.Href = toPullLink(ctx, act)
			}
			title += ctx.Locale.TrString("action.close_pull_request", map[string]any{"pull": issueRef})
		case activities_model.ActionReopenPullRequest:
			if link.Href == "#" {
				link.Href = toPullLink(ctx, act)
			}
			title += ctx.Locale.TrString("action.reopen_pull_request", map[string]any{"pull": issueRef})
		case activities_model.ActionDeleteTag:
			link.Href = act.GetRepoAbsoluteLink(ctx)
			title += ctx.Locale.TrString("action.delete_tag", map[string]any{"tag": act.GetTag(), "repo": act.ShortRepoPath(ctx)})
		case activities_model.ActionDeleteBranch:
			link.Href = act.GetRepoAbsoluteLink(ctx)
			title += ctx.Locale.TrString("action.delete_branch", map[string]any{"branch": act.GetBranch(), "repo": act.ShortRepoPath(ctx)})
		case activities_model.ActionMirrorSyncPush:
			if link.Href == "#" {
				link.Href = toSrcLink(ctx, act)
			}
			title += ctx.Locale.TrString("action.mirror_sync_push", map[string]any{"branch": act.RefName, "repo": act.ShortRepoPath(ctx)})
		case activities_model.ActionMirrorSyncCreate:
			if link.Href == "#" {
				link.Href = toSrcLink(ctx, act)
			}
			title += ctx.Locale.TrString("action.mirror_sync_create", map[string]any{"ref": act.RefName, "repo": act.ShortRepoPath(ctx)})
		case activities_model.ActionMirrorSyncDelete:
			link.Href = act.GetRepoAbsoluteLink(ctx)
			title += ctx.Locale.TrString("action.mirror_sync_delete", map[string]any{"ref": act.RefName, "repo": act.ShortRepoPath(ctx)})
		case activities_model.ActionApprovePullRequest:
			title += ctx.Locale.TrString("action.approve_pull_request", map[string]any{"pull": issueRef})
		case activities_model.ActionRejectPullRequest:
			title += ctx.Locale.TrString("action.reject_pull_request", map[string]any{"pull": issueRef})
		case activities_model.ActionCommentPull:
			title += ctx.Locale.TrString("action.comment_pull", map[string]any{"pull": issueRef})
		case activities_model.ActionPublishRelease:
			if link.Href == "#" {
				link.Href = toReleaseLink(ctx, act)
			}
			title += ctx.Locale.TrString("action.publish_release", map[string]any{"release": act.Content, "repo": act.ShortRepoPath(ctx)})
		case activities_model.ActionPullReviewDismissed:
			title += ctx.Locale.TrString("action.review_dismissed", map[string]any{"reviewer": act.GetIssueInfos()[1], "pull": issueRef})
		case activities_model.ActionStarRepo:
			link.Href = act.GetRepoAbsoluteLink(ctx)
			title += ctx.Locale.TrString("action.starred_repo", map[string]any{"repo": act.GetRepoPath(ctx)})
		case activities_model.ActionWatchRepo:
			link.Href = act.GetRepoAbsoluteLink(ctx)
			title += ctx.Locale.TrString("action.watched_repo", map[string]any{"repo": act.GetRepoPath(ctx)})
		default:
			return nil, fmt.Errorf("unknown action type: %v", act.OpType)
		}

		// description & content
		{
			switch act.OpType {
			case activities_model.ActionCommitRepo, activities_model.ActionMirrorSyncPush:
				push := templates.ActionContent2Commits(act)
				_ = act.LoadRepo(ctx)
				for _, commit := range push.Commits {
					if len(desc) != 0 {
						desc += "\n\n"
					}
					desc += fmt.Sprintf("<a href=\"%s\">%s</a>\n%s",
						html.EscapeString(fmt.Sprintf("%s/commit/%s", act.GetRepoAbsoluteLink(ctx), commit.Sha1)),
						commit.Sha1,
						renderUtils.RenderCommitMessage(commit.Message, act.Repo),
					)
				}

				if push.Len > 1 {
					link = &feeds.Link{Href: fmt.Sprintf("%s/%s", setting.AppSubURL, push.CompareURL)}
				} else if push.Len == 1 {
					link = &feeds.Link{Href: fmt.Sprintf("%s/commit/%s", act.GetRepoAbsoluteLink(ctx), push.Commits[0].Sha1)}
				}

			case activities_model.ActionCreateIssue, activities_model.ActionCreatePullRequest:
				desc = strings.Join(act.GetIssueInfos(), "#")
				content = renderCommentMarkdown(ctx, act, act.GetIssueContent(ctx), false)
			case activities_model.ActionCommentIssue, activities_model.ActionApprovePullRequest, activities_model.ActionRejectPullRequest, activities_model.ActionCommentPull:
				desc = act.GetIssueTitle(ctx)
				comment := act.GetIssueInfos()[1]
				if len(comment) != 0 {
					desc += "\n\n" + string(renderCommentMarkdown(ctx, act, comment, true))
				}
			case activities_model.ActionMergePullRequest, activities_model.ActionAutoMergePullRequest:
				desc = act.GetIssueInfos()[1]
			case activities_model.ActionCloseIssue, activities_model.ActionReopenIssue, activities_model.ActionClosePullRequest, activities_model.ActionReopenPullRequest:
				desc = act.GetIssueTitle(ctx)
			case activities_model.ActionPullReviewDismissed:
				desc = ctx.Locale.TrString("action.review_dismissed_reason") + "\n\n" + act.GetIssueInfos()[2]
			}
		}
		if len(content) == 0 {
			content = markup.Sanitize(desc)
		}

		items = append(items, &feeds.Item{
			Title:       title,
			Link:        link,
			Description: desc,
			IsPermaLink: "false",
			Author: &feeds.Author{
				Name:  act.ActUser.GetDisplayName(),
				Email: toAuthorEmail(ctx, act.ActUser),
			},
			Id:      fmt.Sprintf("%v: %v", strconv.FormatInt(act.ID, 10), link.Href),
			Created: act.CreatedUnix.AsTime(),
			Content: string(content),
		})
	}
	return items, err
}

const (
	ExtNameRss         = ".rss"
	ExtNameAtom        = ".atom"
	ContentTypeRssXml  = "application/rss+xml"
	ContentTypeAtomXml = "application/atom+xml"
)

// GetFeedType return if it is a feed request and altered name and feed type.
func GetFeedType(name string, req *http.Request) (showFeed bool, feedType string) {
	if strings.HasSuffix(name, ExtNameRss) || strings.Contains(req.Header.Get("Accept"), ContentTypeRssXml) {
		return true, "rss"
	}
	if strings.HasSuffix(name, ExtNameAtom) || strings.Contains(req.Header.Get("Accept"), ContentTypeAtomXml) {
		return true, "atom"
	}
	return false, ""
}

// feedActionsToFeedItems convert gitea's Repo's Releases to feeds Item
func releasesToFeedItems(ctx *context.Context, releases []*repo_model.Release) (items []*feeds.Item, err error) {
	canReadReleases := ctx.Repo.Permission.CanRead(unit.TypeReleases)
	for _, rel := range releases {
		err := rel.LoadAttributes(ctx)
		if err != nil {
			return nil, err
		}

		var content template.HTML
		title := rel.TagName
		link := &feeds.Link{Href: rel.HTMLURL()}

		if !canReadReleases {
			// the tags feed only requires code access, so list releases as plain tags like the tags page does
			link.Href = rel.Repo.HTMLURL() + "/src/tag/" + util.PathEscapeSegments(rel.TagName)
		} else {
			if !rel.IsTag {
				title = rel.Title
			}
			rctx := renderhelper.NewRenderContextRepoComment(ctx, rel.Repo).WithUseAbsoluteLink(true)
			content, err = markdown.RenderString(rctx, rel.Note)
			if err != nil {
				return nil, err
			}
		}

		items = append(items, &feeds.Item{
			Title:   title,
			Link:    link,
			Created: rel.PublishedUnix.AsTime(),
			Author: &feeds.Author{
				Name:  rel.Publisher.GetDisplayName(),
				Email: toAuthorEmail(ctx, rel.Publisher),
			},
			Id:      fmt.Sprintf("%v: %v", strconv.FormatInt(rel.ID, 10), link.Href),
			Content: string(content),
		})
	}

	return items, err
}
