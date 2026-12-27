// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"errors"
	"fmt"
	"html/template"
	"maps"
	"net/http"
	"slices"
	"strings"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	pull_model "gitea.dev/models/pull"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/jsonlimit"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/routers/common"
	"gitea.dev/services/context"
	"gitea.dev/services/context/upload"
	"gitea.dev/services/forms"
	"gitea.dev/services/gitdiff"
	issue_service "gitea.dev/services/issue"
	markup_service "gitea.dev/services/markup"
	pull_service "gitea.dev/services/pull"
	files_service "gitea.dev/services/repository/files"
	user_service "gitea.dev/services/user"
)

const (
	tplDiffConversation     templates.TplName = "repo/diff/conversation"
	tplConversationOutdated templates.TplName = "repo/diff/conversation_outdated"
	tplTimelineConversation templates.TplName = "repo/issue/view_content/conversation"
	tplNewComment           templates.TplName = "repo/diff/new_comment"
)

// pullFilesView is which commits the files page shows, "Query" passes it on to handlers that render a part of the page
type pullFilesView struct {
	BeforeCommitID, AfterCommitID string
	IsCommitView                  bool
	Query                         template.URL
}

func preparePullFilesView(ctx *context.Context, beforeCommitID, afterCommitID string, isAllCommits bool) pullFilesView {
	query := templates.QueryBuild("before_commit_id", beforeCommitID, "after_commit_id", afterCommitID, "all_commits", isAllCommits)
	ctx.Data["PageIsPullFiles"] = afterCommitID != ""
	ctx.Data["BeforeCommitID"] = beforeCommitID
	ctx.Data["AfterCommitID"] = afterCommitID
	ctx.Data["IsShowingAllCommits"] = isAllCommits
	ctx.Data["PullFilesQuery"] = query
	return pullFilesView{beforeCommitID, afterCommitID, afterCommitID != "" && !isAllCommits, query}
}

func restorePullFilesView(ctx *context.Context) pullFilesView {
	return preparePullFilesView(ctx, ctx.FormString("before_commit_id"), ctx.FormString("after_commit_id"), ctx.FormBool("all_commits"))
}

// RenderNewCodeCommentForm will render the form for creating a new review comment
func RenderNewCodeCommentForm(ctx *context.Context) {
	issue := GetActionIssue(ctx)
	if ctx.Written() {
		return
	}
	if !issue.IsPull {
		return
	}
	currentReview, err := issues_model.GetCurrentReview(ctx, ctx.Doer, issue)
	if err != nil && !issues_model.IsErrReviewNotExist(err) {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Issue"] = issue
	ctx.Data["CurrentReview"] = currentReview
	view := restorePullFilesView(ctx)
	startLine, line := ctx.FormInt64("start_line"), ctx.FormInt64("line")
	if startLine < 0 && line > 0 && view.IsCommitView {
		startLine = line // ranges across both sides start in the merge base, not in the displayed commit
	}
	ctx.Data["NewReviewComment"] = &issues_model.Comment{
		TreePath: ctx.FormString("path"),
		Line:     line,
		CommentMetaData: &issues_model.CommentMetaData{
			CodeCommitID:  util.Iif(line < 0, view.BeforeCommitID, view.AfterCommitID),
			CodeStartLine: startLine,
		},
	}
	upload.AddUploadContext(ctx, "comment")
	ctx.HTML(http.StatusOK, tplNewComment)
}

func RenderCodeSuggestionSource(ctx *context.Context) {
	original, err := markup_service.ReadCodeSuggestionOriginal(ctx, ctx.Repo.GitRepo, common.CodeSuggestionAnchorFromForm(ctx.Base))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.PlainText(http.StatusOK, original)
}

// CreateCodeComment will create a code comment including an pending review if required
func CreateCodeComment(ctx *context.Context) {
	form := web.GetForm[*forms.CodeCommentForm](ctx)
	issue := GetActionIssue(ctx)
	if ctx.Written() {
		return
	}
	if !issue.IsPull {
		return
	}
	if issue_service.IsLockedForDoer(issue, ctx.Repo.Permission) {
		ctx.JSONError(ctx.Tr("repo.issues.comment_on_locked"))
		return
	}

	if ctx.HasError() {
		ctx.Flash.Error(ctx.GetErrMsg())
		ctx.Redirect(fmt.Sprintf("%s/pulls/%d/files", ctx.Repo.RepoLink, issue.Index))
		return
	}

	var attachments []string
	if setting.Attachment.Enabled {
		attachments = form.Files
	}

	comment, err := createCodeCommentFromForm(ctx, issue, form, attachments)
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}

	if comment == nil {
		log.Trace("Comment not created: %-v #%d[%d]", ctx.Repo.Repository, issue.Index, issue.ID)
		ctx.Redirect(fmt.Sprintf("%s/pulls/%d/files", ctx.Repo.RepoLink, issue.Index))
		return
	}

	log.Trace("Comment created: %-v #%d[%d] Comment[%d]", ctx.Repo.Repository, issue.Index, issue.ID, comment.ID)

	renderConversation(ctx, comment, form.Origin)
}

func createCodeCommentFromForm(ctx *context.Context, issue *issues_model.Issue, form *forms.CodeCommentForm, attachments []string) (*issues_model.Comment, error) {
	if form.Reply != 0 {
		parent, err := issues_model.GetCommentByID(ctx, form.Reply)
		if err != nil {
			return nil, err
		}
		return pull_service.ReplyToCodeComment(ctx, ctx.Doer, issue, parent, form.Content, form.CodeCommitID, attachments)
	}
	lines := issues_model.CodeLines{CommitID: form.CodeCommitID, Start: form.StartLine, End: form.Line}
	return pull_service.CreateCodeComment(ctx, ctx.Doer, ctx.Repo.GitRepo, issue, lines, form.Content, form.TreePath,
		!form.SingleReview, ctx.FormString("after_commit_id"), attachments)
}

// UpdateResolveConversation add or remove an Conversation resolved mark
func UpdateResolveConversation(ctx *context.Context) {
	origin := ctx.FormString("origin")
	action := ctx.FormString("action")
	commentID := ctx.FormInt64("comment_id")

	comment, err := issues_model.GetCommentByID(ctx, commentID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if err = comment.LoadIssue(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if comment.Issue.RepoID != ctx.Repo.Repository.ID {
		ctx.NotFound()
		return
	}

	var permResult bool
	if permResult, err = issues_model.CanMarkConversation(ctx, comment.Issue, ctx.Doer, ctx.Repo.Permission); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if !permResult {
		ctx.HTTPError(http.StatusForbidden)
		return
	}

	if !comment.Issue.IsPull {
		ctx.HTTPError(http.StatusBadRequest)
		return
	}

	if action == "Resolve" || action == "UnResolve" {
		err = issues_model.MarkConversation(ctx, comment, ctx.Doer, action == "Resolve")
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	} else {
		ctx.HTTPError(http.StatusBadRequest)
		return
	}

	renderConversation(ctx, comment, origin)
}

func renderCodeComments(ctx *context.Context, issue *issues_model.Issue, comments issues_model.CommentList, isCommitView bool) error {
	for _, comment := range comments {
		if err := comment.RenderContent(ctx, ctx.Repo.Repository); err != nil {
			return err
		}
	}
	pull_service.LoadCodeSuggestionStates(ctx, ctx.Doer, issue, comments, isCommitView)
	for _, comment := range comments {
		for index, reason := range comment.CodeSuggestionReasons {
			footer, err := ctx.RenderToHTML("repo/diff/code_suggestion_footer", map[string]any{"Comment": comment, "Index": index, "Reason": reason})
			if err != nil {
				return err
			}
			comment.RenderedContent = template.HTML(strings.Replace(string(comment.RenderedContent), fmt.Sprintf(`<div class="code-suggestion-footer-%d"></div>`, index), string(footer), 1))
		}
	}
	return nil
}

func renderConversation(ctx *context.Context, comment *issues_model.Comment, origin string) {
	comments, err := issues_model.FetchCodeCommentsByLine(ctx, comment.Issue, ctx.Doer, comment.TreePath, comment.Line)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	comments = comments.CodeConversation(comment)
	view := restorePullFilesView(ctx)
	if origin == "diff" {
		lineComments, err := gitdiff.FollowCodeComments(ctx, ctx.Repo.GitRepo, map[int64]issues_model.CommentList{comment.Line: comments},
			view.BeforeCommitID, view.AfterCommitID, !view.IsCommitView && GetShowOutdatedComments(ctx))
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		comments = slices.Concat(slices.Collect(maps.Values(lineComments))...)
	}
	if len(comments) == 0 {
		// if the comments are empty (deleted, outdated, etc), it's better to tell the users that it is outdated
		ctx.HTML(http.StatusOK, tplConversationOutdated)
		return
	}

	if err := renderCodeComments(ctx, comment.Issue, comments, view.IsCommitView); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.Data["AllowedIssueReactions"] = setting.UI.Reactions
	upload.AddUploadContext(ctx, "comment")

	ctx.Data["comments"] = comments
	if ctx.Data["CanMarkConversation"], err = issues_model.CanMarkConversation(ctx, comment.Issue, ctx.Doer, ctx.Repo.Permission); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Issue"] = comment.Issue
	ctx.Data["HasIssuesOrPullsWritePermission"] = ctx.Repo.Permission.CanWriteIssuesOrPulls(true)
	ctx.Data["CanBlockUser"] = func(blocker, blockee *user_model.User) bool {
		return user_service.CanBlockUser(ctx, ctx.Doer, blocker, blockee)
	}

	switch origin {
	case "diff":
		ctx.HTML(http.StatusOK, tplDiffConversation)
	case "timeline":
		ctx.HTML(http.StatusOK, tplTimelineConversation)
	default:
		ctx.HTTPError(http.StatusBadRequest, "Unknown origin: "+origin)
	}
}

// SubmitReview creates a review out of the existing pending review or creates a new one if no pending review exist
func SubmitReview(ctx *context.Context) {
	form := web.GetForm[*forms.SubmitReviewForm](ctx)
	issue := GetActionIssue(ctx)
	if ctx.Written() {
		return
	}
	if !issue.IsPull {
		return
	}
	if issue_service.IsLockedForDoer(issue, ctx.Repo.Permission) {
		ctx.JSONError(ctx.Tr("repo.issues.comment_on_locked"))
		return
	}
	if ctx.HasError() {
		ctx.Flash.Error(ctx.GetErrMsg())
		ctx.JSONRedirect(fmt.Sprintf("%s/pulls/%d/files", ctx.Repo.RepoLink, issue.Index))
		return
	}

	reviewType := form.ReviewType()
	switch reviewType {
	case issues_model.ReviewTypeUnknown:
		ctx.ServerErrorAuto(fmt.Errorf("unknown ReviewType: %s", form.Type))
		return

	// can not approve/reject your own PR
	case issues_model.ReviewTypeApprove, issues_model.ReviewTypeReject:
		if issue.IsPoster(ctx.Doer.ID) {
			var translated string
			if reviewType == issues_model.ReviewTypeApprove {
				translated = ctx.Locale.TrString("repo.issues.review.self.approval")
			} else {
				translated = ctx.Locale.TrString("repo.issues.review.self.rejection")
			}

			ctx.Flash.Error(translated)
			ctx.JSONRedirect(fmt.Sprintf("%s/pulls/%d/files", ctx.Repo.RepoLink, issue.Index))
			return
		}
	}

	var attachments []string
	if setting.Attachment.Enabled {
		attachments = form.Files
	}

	_, comm, err := pull_service.SubmitReview(ctx, ctx.Doer, ctx.Repo.GitRepo, issue, reviewType, form.Content, form.CommitID, attachments)
	if err != nil {
		if issues_model.IsContentEmptyErr(err) {
			ctx.Flash.Error(ctx.Tr("repo.issues.review.content.empty"))
			ctx.JSONRedirect(fmt.Sprintf("%s/pulls/%d/files", ctx.Repo.RepoLink, issue.Index))
		} else if errors.Is(err, pull_service.ErrSubmitReviewOnClosedPR) {
			ctx.Status(http.StatusUnprocessableEntity)
		} else {
			ctx.JSONErrorAuto(err)
		}
		return
	}
	ctx.JSONRedirect(fmt.Sprintf("%s/pulls/%d#%s", ctx.Repo.RepoLink, issue.Index, comm.HashTag()))
}

// DismissReview dismissing stale review by repo admin
func DismissReview(ctx *context.Context) {
	form := web.GetForm[*forms.DismissReviewForm](ctx)
	comm, err := pull_service.DismissReview(ctx, form.ReviewID, ctx.Repo.Repository.ID, form.Message, ctx.Doer, true, true)
	if err != nil {
		if pull_service.IsErrDismissRequestOnClosedPR(err) {
			ctx.Status(http.StatusForbidden)
			return
		}
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.Redirect(fmt.Sprintf("%s/pulls/%d#%s", ctx.Repo.RepoLink, comm.Issue.Index, comm.HashTag()))
}

// viewedFilesUpdate Struct to parse the body of a request to update the reviewed files of a PR
// If you want to implement an API to update the review, simply move this struct into modules.
type viewedFilesUpdate struct {
	Files         map[string]bool `json:"files"`
	HeadCommitSHA string          `json:"headCommitSHA"`
}

func UpdateViewedFiles(ctx *context.Context) {
	// Find corresponding PR
	issue, ok := getPullInfo(ctx)
	if !ok {
		return
	}
	pull := issue.PullRequest

	var data *viewedFilesUpdate
	err := jsonlimit.DecodeFromRequest(ctx.Resp, ctx.Req, 10*1024*1024, &data)
	if err != nil {
		ctx.JSONError("invalid request body")
		return
	}

	// Expect the review to have been now if no head commit was supplied
	if data.HeadCommitSHA == "" {
		data.HeadCommitSHA = pull.HeadCommitID
	}

	updatedFiles := make(map[string]pull_model.ViewedState, len(data.Files))
	for file, viewed := range data.Files {
		// Only unviewed and viewed are possible, has-changed can not be set from the outside
		state := pull_model.Unviewed
		if viewed {
			state = pull_model.Viewed
		}
		updatedFiles[file] = state
	}

	if _, err := pull_model.UpdateReviewState(ctx, ctx.Doer.ID, pull.ID, data.HeadCommitSHA, updatedFiles); err != nil {
		ctx.ServerErrorAuto(err)
	}
}

// UpdatePullReviewRequest add or remove review request
func UpdatePullReviewRequest(ctx *context.Context) {
	issues := getActionIssues(ctx, perm.AccessModeRead)
	if ctx.Written() {
		return
	}

	reviewID := ctx.FormInt64("id")
	action := ctx.FormString("action")

	// TODO: Not support 'clear' now
	if action != "attach" && action != "detach" {
		ctx.Status(http.StatusForbidden)
		return
	}

	for _, issue := range issues {
		if err := issue.LoadRepo(ctx); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}

		if !issue.IsPull {
			log.Warn(
				"UpdatePullReviewRequest: refusing to add review request for non-PR issue %-v#%d",
				issue.Repo, issue.Index,
			)
			ctx.Status(http.StatusForbidden)
			return
		}
		if reviewID < 0 {
			// negative reviewIDs represent team requests
			if err := issue.Repo.LoadOwner(ctx); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}

			if !issue.Repo.Owner.IsOrganization() {
				log.Warn(
					"UpdatePullReviewRequest: refusing to add team review request for %s#%d owned by non organization UID[%d]",
					issue.Repo.FullName(), issue.Index, issue.Repo.ID,
				)
				ctx.Status(http.StatusForbidden)
				return
			}

			team, err := organization.GetTeamByID(ctx, -reviewID)
			if err != nil {
				ctx.ServerErrorAuto(err)
				return
			}

			if team.OrgID != issue.Repo.OwnerID {
				log.Warn(
					"UpdatePullReviewRequest: refusing to add team review request for UID[%d] team %s to %s#%d owned by UID[%d]",
					team.OrgID, team.Name, issue.Repo.FullName(), issue.Index, issue.Repo.ID)
				ctx.Status(http.StatusForbidden)
				return
			}

			if action == "attach" {
				if err = issue_service.CheckReviewerTeams(ctx, issue, ctx.Doer, team); err == nil {
					_, err = issue_service.AddTeamReviewRequests(ctx, issue, ctx.Doer, team)
				}
			} else {
				err = issue_service.RemoveTeamReviewRequests(ctx, issue, ctx.Doer, team)
			}
			if err != nil {
				if issues_model.IsErrNotValidReviewRequest(err) {
					log.Warn(
						"UpdatePullReviewRequest: refusing to add invalid team review request for UID[%d] team %s to %s#%d owned by UID[%d]: Error: %v",
						team.OrgID, team.Name, issue.Repo.FullName(), issue.Index, issue.Repo.ID,
						err,
					)
					ctx.Status(http.StatusForbidden)
					return
				}
				ctx.ServerErrorAuto(err)
				return
			}
			continue
		}

		reviewer, err := user_model.GetUserByID(ctx, reviewID)
		if err != nil {
			if user_model.IsErrUserNotExist(err) {
				log.Warn(
					"UpdatePullReviewRequest: requested reviewer [%d] for %-v to %-v#%d is not exist: Error: %v",
					reviewID, issue.Repo, issue.Index,
					err,
				)
				ctx.Status(http.StatusForbidden)
				return
			}
			ctx.ServerErrorAuto(err)
			return
		}

		_, err = issue_service.ReviewRequest(ctx, issue, ctx.Doer, &ctx.Repo.Permission, reviewer, action == "attach")
		if err != nil {
			if issues_model.IsErrNotValidReviewRequest(err) {
				log.Warn(
					"UpdatePullReviewRequest: refusing to add invalid review request for %-v to %-v#%d: Error: %v",
					reviewer, issue.Repo, issue.Index,
					err,
				)
				ctx.Status(http.StatusForbidden)
				return
			}
			if issues_model.IsErrReviewRequestOnClosedPR(err) {
				ctx.Status(http.StatusForbidden)
				return
			}
			ctx.ServerErrorAuto(err)
			return
		}
	}

	ctx.JSONOK()
}

func ApplyCodeSuggestions(ctx *context.Context) {
	pr, err := issues_model.GetPullRequestByIndex(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("index"))
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	pr.Issue.Repo = ctx.Repo.Repository

	form := context.GetFetchActionForm[*forms.ApplyCodeSuggestionsForm](ctx)
	if form == nil {
		return
	}
	var suggestions []pull_service.CodeSuggestionVersion
	for item := range strings.SplitSeq(form.CommentIDs, ",") {
		var suggestion pull_service.CodeSuggestionVersion
		_, _ = fmt.Sscanf(item, "%d:%d:%d", &suggestion.CommentID, &suggestion.ContentVersion, &suggestion.Index)
		suggestions = append(suggestions, suggestion)
	}
	changes, err := pull_service.PrepareCodeSuggestionChanges(ctx, ctx.Doer, pr, suggestions, form.HeadCommitID)
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	message := form.CommitSummary + "\n\n" + form.CommitMessage
	if err := files_service.ApplyCodeSuggestions(ctx, ctx.Doer, ctx.Repo.Permission, pr, changes, form.HeadCommitID, message); err != nil {
		editorHandleFileOperationError(ctx, pr.HeadBranch, err)
		return
	}

	ctx.JSONRedirect("")
}
