// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strings"

	audit_model "gitea.dev/models/audit"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	issue_indexer "gitea.dev/modules/indexer/issues"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/routers/api/v1/utils"
	"gitea.dev/services/audit"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"
	issue_service "gitea.dev/services/issue"
	pull_service "gitea.dev/services/pull"
)

// ListPullReviews lists all reviews of a pull request
func ListPullReviews(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/pulls/{index}/reviews repository repoListPullReviews
	// ---
	// summary: List all reviews for a pull request
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: page
	//   in: query
	//   description: page number of results to return (1-based)
	//   type: integer
	// - name: limit
	//   in: query
	//   description: page size of results
	//   type: integer
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullReviewList"
	//   default:
	//     "$ref": "#/responses/error"

	pr, err := issues_model.GetPullRequestByIndex(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("index"))
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}

	if err = pr.LoadIssue(ctx); err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	if err = pr.Issue.LoadRepo(ctx); err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	opts := issues_model.FindReviewOptions{
		ListOptions:       utils.GetListOptions(ctx),
		IssueID:           pr.IssueID,
		Doer:              ctx.Doer,
		HideOthersPending: true,
	}

	allReviews, err := issues_model.FindReviews(ctx, opts)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	count, err := issues_model.CountReviews(ctx, opts)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	apiReviews, err := convert.ToPullReviewList(ctx, allReviews, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	ctx.SetTotalCountHeader(count)
	ctx.JSON(http.StatusOK, &apiReviews)
}

// GetPullReview gets a specific review of a pull request
func GetPullReview(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/pulls/{index}/reviews/{id} repository repoGetPullReview
	// ---
	// summary: Get a specific review for a pull request
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the review
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullReview"
	//   default:
	//     "$ref": "#/responses/error"

	review, _, statusSet := prepareSingleReview(ctx)
	if statusSet {
		return
	}

	apiReview, err := convert.ToPullReview(ctx, review, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	ctx.JSON(http.StatusOK, apiReview)
}

// GetPullReviewComments lists all comments of a pull request review
func GetPullReviewComments(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments repository repoGetPullReviewComments
	// ---
	// summary: Get a specific review for a pull request
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the review
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullReviewCommentList"
	//   default:
	//     "$ref": "#/responses/error"

	review, _, statusSet := prepareSingleReview(ctx)
	if statusSet {
		return
	}

	comments, err := issues_model.FindComments(ctx, &issues_model.FindCommentsOptions{Type: issues_model.CommentTypeCode, ReviewID: review.ID})
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	apiComments, err := convert.ToPullReviewCommentList(ctx, review.Issue, comments, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	ctx.JSON(http.StatusOK, apiComments)
}

// ListPullReviewComments lists the review comments of a pull request
func ListPullReviewComments(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/pulls/{index}/comments repository repoListPullReviewComments
	// ---
	// summary: List all review comments of a pull request, except for those of pending reviews
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: since
	//   in: query
	//   description: if provided, only comments updated since the specified time are returned.
	//   type: string
	//   format: date-time
	// - name: before
	//   in: query
	//   description: if provided, only comments updated before the provided time are returned.
	//   type: string
	//   format: date-time
	// - name: page
	//   in: query
	//   description: page number of results to return (1-based)
	//   type: integer
	// - name: limit
	//   in: query
	//   description: page size of results
	//   type: integer
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullReviewCommentList"
	//   default:
	//     "$ref": "#/responses/error"

	before, since, err := context.GetQueryBeforeSince(ctx.Base)
	if err != nil {
		ctx.APIError(http.StatusUnprocessableEntity, err.Error())
		return
	}
	pr, err := issues_model.GetPullRequestByIndex(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("index"))
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	pr.Issue.Repo = ctx.Repo.Repository

	opts := &issues_model.FindCommentsOptions{
		ListOptions:           utils.GetListOptions(ctx),
		IssueID:               pr.IssueID,
		Type:                  issues_model.CommentTypeCode,
		Since:                 since,
		Before:                before,
		ExcludePendingReviews: true,
	}
	comments, err := issues_model.FindComments(ctx, opts)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	totalCount, err := issues_model.CountComments(ctx, opts)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	apiComments, err := convert.ToPullReviewCommentList(ctx, pr.Issue, comments, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	ctx.SetLinkHeader(totalCount, opts.PageSize)
	ctx.SetTotalCountHeader(totalCount)
	ctx.JSON(http.StatusOK, apiComments)
}

// CreatePullReviewCommentReply replies to a pull request review comment.
// The URL mirrors GitHub's endpoint, {index} is verified against the parent comment's pull request.
func CreatePullReviewCommentReply(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/pulls/{index}/comments/{id}/replies repository repoCreatePullReviewCommentReply
	// ---
	// summary: Reply to a pull request review comment
	// consumes:
	// - application/json
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the review comment to reply to
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/CreatePullReviewCommentReplyOptions"
	// responses:
	//   "201":
	//     "$ref": "#/responses/PullReviewComment"
	//   default:
	//     "$ref": "#/responses/error"

	opts := web.GetForm[*api.CreatePullReviewCommentReplyOptions](ctx)

	parent := getPullReviewCommentToResolve(ctx)
	if parent == nil {
		return
	}
	if parent.Issue.Index != ctx.PathParamInt64("index") {
		ctx.APIErrorNotFound()
		return
	}
	if parent.ReviewID == 0 {
		ctx.APIError(http.StatusBadRequest, "comment is not a review comment")
		return
	}
	if isIssueLockedForDoer(ctx, parent.Issue) {
		return
	}

	comment, err := pull_service.ReplyToCodeComment(ctx, ctx.Doer, parent.Issue, parent, opts.Body, "", nil)
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	if err := comment.LoadPoster(ctx); err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	comment.Issue = parent.Issue

	ctx.JSON(http.StatusCreated, convert.ToPullReviewComment(ctx, comment, ctx.Doer))
}

// ResolvePullReviewComment resolves a review comment in a pull request
func ResolvePullReviewComment(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/pulls/comments/{id}/resolve repository repoResolvePullReviewComment
	// ---
	// summary: Resolve a pull request review comment
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the review comment
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	updatePullReviewCommentResolve(ctx, true)
}

// UnresolvePullReviewComment unresolves a review comment in a pull request
func UnresolvePullReviewComment(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/pulls/comments/{id}/unresolve repository repoUnresolvePullReviewComment
	// ---
	// summary: Unresolve a pull request review comment
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the review comment
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	updatePullReviewCommentResolve(ctx, false)
}

func updatePullReviewCommentResolve(ctx *context.APIContext, isResolve bool) {
	comment := getPullReviewCommentToResolve(ctx)
	if comment == nil {
		return
	}

	canMarkConv, err := issues_model.CanMarkConversation(ctx, comment.Issue, ctx.Doer, ctx.Repo.Permission)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	if !canMarkConv {
		ctx.APIError(http.StatusForbidden, "user should have permission to resolve comment")
		return
	}

	if err = issues_model.MarkConversation(ctx, comment, ctx.Doer, isResolve); err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	ctx.Status(http.StatusNoContent)
}

func getPullReviewCommentToResolve(ctx *context.APIContext) *issues_model.Comment {
	comment, err := issues_model.GetCommentWithRepoID(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("id"))
	if err != nil {
		ctx.APIErrorAuto(err)
		return nil
	}

	if !comment.Issue.IsPull {
		ctx.APIError(http.StatusBadRequest, "comment does not belong to a pull request")
		return nil
	}

	if comment.Type != issues_model.CommentTypeCode {
		ctx.APIError(http.StatusBadRequest, "comment is not a review comment")
		return nil
	}

	return comment
}

// DeletePullReview delete a specific review from a pull request
func DeletePullReview(ctx *context.APIContext) {
	// swagger:operation DELETE /repos/{owner}/{repo}/pulls/{index}/reviews/{id} repository repoDeletePullReview
	// ---
	// summary: Delete a specific review from a pull request
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the review
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	review, pr, statusSet := prepareSingleReview(ctx)
	if statusSet {
		return
	}

	if ctx.Doer == nil {
		ctx.APIErrorNotFound()
		return
	}
	if !ctx.Doer.IsAdmin && !ctx.Repo.Permission.CanActAsAuthorOf(ctx.Doer, review.ReviewerID, pr.Issue.IsPull) {
		ctx.APIError(http.StatusForbidden, "no permission to delete comment")
		return
	}

	if err := issues_model.DeleteReview(ctx, review); err != nil {
		ctx.APIErrorInternal(fmt.Errorf("can not delete ReviewID: %d", review.ID))
		return
	}
	issue_indexer.UpdateIssueIndexer(ctx, review.IssueID)
	audit.Record(ctx, audit_model.PullRequestReviewDelete, ctx.Repo.Repository, "pull_request", fmt.Sprintf("#%d", pr.Index), "review_id", review.ID)

	ctx.Status(http.StatusNoContent)
}

func reviewCommentLines(comment api.CreatePullReviewComment) issues_model.CodeLines {
	if comment.Line == 0 && comment.StartLine == 0 {
		return issues_model.CodeLines{End: cmp.Or(-max(comment.OldLineNum, 0), max(comment.NewLineNum, 0))}
	}
	signedLine := func(line uint32, side api.DiffSide) int64 {
		return util.Iif(side == api.DiffSideLeft, -int64(line), int64(line))
	}
	return issues_model.CodeLines{
		Start: signedLine(comment.StartLine, cmp.Or(comment.StartSide, comment.Side)),
		End:   signedLine(comment.Line, comment.Side),
	}
}

// CreatePullReview create a review to a pull request
func CreatePullReview(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/pulls/{index}/reviews repository repoCreatePullReview
	// ---
	// summary: Create a review to a pull request
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/CreatePullReviewOptions"
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullReview"
	//   default:
	//     "$ref": "#/responses/error"

	opts := web.GetForm[*api.CreatePullReviewOptions](ctx)
	for _, comment := range opts.Comments {
		if comment.Path == "" || !reviewCommentLines(comment).Valid() {
			ctx.APIError(http.StatusUnprocessableEntity, "review comments require a path and a valid line or range of lines")
			return
		}
	}

	pr, err := issues_model.GetPullRequestByIndex(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("index"))
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}

	// determine review type
	reviewType := preparePullReviewType(ctx, pr, opts.Event, opts.Body)
	if reviewType == issues_model.ReviewTypeUnknown {
		return
	}

	if isIssueLockedForDoer(ctx, pr.Issue) {
		return
	}

	if err := pr.Issue.LoadRepo(ctx); err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	// if CommitID is empty, set it as lastCommitID
	if opts.CommitID == "" {
		gitRepo, err := git.OpenRepositoryFromContext(ctx, pr.Issue.Repo)
		if err != nil {
			ctx.APIErrorInternal(err)
			return
		}
		defer gitRepo.Close()

		headCommitID, err := gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
		if err != nil {
			ctx.APIErrorInternal(err)
			return
		}

		opts.CommitID = headCommitID
	}

	// create review comments
	for _, c := range opts.Comments {
		if _, err := pull_service.CreateCodeComment(ctx,
			ctx.Doer,
			ctx.Repo.GitRepo,
			pr.Issue,
			reviewCommentLines(c),
			c.Body,
			c.Path,
			true, // pending review
			opts.CommitID,
			nil,
		); err != nil {
			ctx.APIErrorAuto(err)
			return
		}
	}

	// create review and associate all pending review comments
	review, _, err := pull_service.SubmitReview(ctx, ctx.Doer, ctx.Repo.GitRepo, pr.Issue, reviewType, opts.Body, opts.CommitID, nil)
	if err != nil {
		if errors.Is(err, pull_service.ErrSubmitReviewOnClosedPR) || issues_model.IsContentEmptyErr(err) {
			ctx.APIError(http.StatusUnprocessableEntity, err.Error())
		} else {
			ctx.APIErrorAuto(err)
		}
		return
	}

	// convert response
	apiReview, err := convert.ToPullReview(ctx, review, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.JSON(http.StatusOK, apiReview)
}

// SubmitPullReview submit a pending review to a pull request
func SubmitPullReview(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/pulls/{index}/reviews/{id} repository repoSubmitPullReview
	// ---
	// summary: Submit a pending review to a pull request
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the review
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/SubmitPullReviewOptions"
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullReview"
	//   default:
	//     "$ref": "#/responses/error"

	opts := web.GetForm[*api.SubmitPullReviewOptions](ctx)
	review, pr, isWrong := prepareSingleReview(ctx)
	if isWrong {
		return
	}

	if review.Type != issues_model.ReviewTypePending {
		ctx.APIError(http.StatusUnprocessableEntity, "only a pending review can be submitted")
		return
	}

	// determine review type
	reviewType := preparePullReviewType(ctx, pr, opts.Event, opts.Body)
	if reviewType == issues_model.ReviewTypeUnknown {
		return
	}

	if isIssueLockedForDoer(ctx, pr.Issue) {
		return
	}

	// if review stay pending return
	if reviewType == issues_model.ReviewTypePending {
		ctx.APIError(http.StatusUnprocessableEntity, "review stay pending")
		return
	}

	headCommitID, err := ctx.Repo.GitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	// create review and associate all pending review comments
	review, _, err = pull_service.SubmitReview(ctx, ctx.Doer, ctx.Repo.GitRepo, pr.Issue, reviewType, opts.Body, headCommitID, nil)
	if err != nil {
		if errors.Is(err, pull_service.ErrSubmitReviewOnClosedPR) || issues_model.IsContentEmptyErr(err) {
			ctx.APIError(http.StatusUnprocessableEntity, err.Error())
		} else {
			ctx.APIErrorAuto(err)
		}
		return
	}

	// convert response
	apiReview, err := convert.ToPullReview(ctx, review, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.JSON(http.StatusOK, apiReview)
}

// UpdatePullReview updates the body of a submitted review
func UpdatePullReview(ctx *context.APIContext) {
	// swagger:operation PUT /repos/{owner}/{repo}/pulls/{index}/reviews/{id} repository repoUpdatePullReview
	// ---
	// summary: Update the body of a submitted review
	// consumes:
	// - application/json
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the review
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/UpdatePullReviewOptions"
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullReview"
	//   default:
	//     "$ref": "#/responses/error"

	opts := web.GetForm[*api.UpdatePullReviewOptions](ctx)
	review, _, isWrong := prepareSingleReview(ctx)
	if isWrong {
		return
	}

	if !issue_service.CanSelfChangeOrAccessContent(ctx.Doer, ctx.Repo.Permission, review.Issue, review.ReviewerID, perm.AccessModeWrite) {
		ctx.APIError(http.StatusForbidden, "no permission to update review")
		return
	}

	comments, err := issues_model.FindComments(ctx, &issues_model.FindCommentsOptions{
		Type:     issues_model.CommentTypeReview,
		IssueID:  review.IssueID,
		ReviewID: review.ID,
	})
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	if review.Type == issues_model.ReviewTypePending || len(comments) == 0 {
		ctx.APIError(http.StatusUnprocessableEntity, "only a submitted review can be updated")
		return
	}
	comment := comments[len(comments)-1] // older reviews created pending via the API also carry an earlier one

	if opts.Body != comment.Content || opts.Body != review.Content {
		oldContent := comment.Content
		comment.Content = opts.Body
		if err := issue_service.UpdateComment(ctx, comment, comment.ContentVersion, ctx.Doer, oldContent); err != nil {
			ctx.APIErrorAuto(err)
			return
		}
		review.Content = opts.Body
	}

	apiReview, err := convert.ToPullReview(ctx, review, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.JSON(http.StatusOK, apiReview)
}

func isIssueLockedForDoer(ctx *context.APIContext, issue *issues_model.Issue) bool {
	if issue_service.IsLockedForDoer(issue, ctx.Repo.Permission) {
		ctx.APIError(http.StatusForbidden, "cannot comment on a locked issue")
		return true
	}
	return false
}

func preparePullReviewType(ctx *context.APIContext, pr *issues_model.PullRequest, event api.ReviewStateType, body string) issues_model.ReviewType {
	if err := pr.LoadIssue(ctx); err != nil {
		ctx.APIErrorInternal(err)
		return issues_model.ReviewTypeUnknown
	}

	switch event {
	case api.ReviewStateApproved:
		// can not approve your own PR
		if pr.Issue.IsPoster(ctx.Doer.ID) {
			ctx.APIError(http.StatusUnprocessableEntity, "approve your own pull is not allowed")
			return issues_model.ReviewTypeUnknown
		}
		return issues_model.ReviewTypeApprove

	case api.ReviewStateRequestChanges:
		// can not reject your own PR
		if pr.Issue.IsPoster(ctx.Doer.ID) {
			ctx.APIError(http.StatusUnprocessableEntity, "reject your own pull is not allowed")
			return issues_model.ReviewTypeUnknown
		}
		if strings.TrimSpace(body) == "" {
			ctx.APIError(http.StatusUnprocessableEntity, "review event REQUEST_CHANGES requires a body")
			return issues_model.ReviewTypeUnknown
		}
		return issues_model.ReviewTypeReject

	case api.ReviewStateComment:
		return issues_model.ReviewTypeComment
	case api.ReviewStatePending, "":
		return issues_model.ReviewTypePending
	default:
		ctx.APIError(http.StatusUnprocessableEntity, "review event must be one of APPROVED, PENDING, COMMENT, REQUEST_CHANGES")
		return issues_model.ReviewTypeUnknown
	}
}

// prepareSingleReview return review, related pull and false or nil, nil and true if an error happen
func prepareSingleReview(ctx *context.APIContext) (*issues_model.Review, *issues_model.PullRequest, bool) {
	pr, err := issues_model.GetPullRequestByIndex(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("index"))
	if err != nil {
		ctx.APIErrorAuto(err)
		return nil, nil, true
	}

	review, err := issues_model.GetReviewByID(ctx, ctx.PathParamInt64("id"))
	if err != nil {
		ctx.APIErrorAuto(err)
		return nil, nil, true
	}

	// validate the review is for the given PR
	if review.IssueID != pr.IssueID {
		ctx.APIErrorNotFound()
		return nil, nil, true
	}

	// make sure that the user has access to this review if it is pending
	if review.Type == issues_model.ReviewTypePending && (ctx.Doer == nil || review.ReviewerID != ctx.Doer.ID && !ctx.Doer.IsAdmin) {
		ctx.APIErrorNotFound()
		return nil, nil, true
	}

	pr.Issue.Repo = ctx.Repo.Repository
	review.Issue = pr.Issue
	return review, pr, false
}

// CreateReviewRequests create review requests to a pull request
func CreateReviewRequests(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/pulls/{index}/requested_reviewers repository repoCreatePullReviewRequests
	// ---
	// summary: create review requests for a pull request
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/PullReviewRequestOptions"
	// responses:
	//   "201":
	//     "$ref": "#/responses/PullReviewList"
	//   default:
	//     "$ref": "#/responses/error"

	opts := web.GetForm[*api.PullReviewRequestOptions](ctx)
	apiReviewRequest(ctx, *opts, true)
}

// DeleteReviewRequests delete review requests to a pull request
func DeleteReviewRequests(ctx *context.APIContext) {
	// swagger:operation DELETE /repos/{owner}/{repo}/pulls/{index}/requested_reviewers repository repoDeletePullReviewRequests
	// ---
	// summary: cancel review requests for a pull request
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/PullReviewRequestOptions"
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	opts := web.GetForm[*api.PullReviewRequestOptions](ctx)
	apiReviewRequest(ctx, *opts, false)
}

func parseReviewersByNames(ctx *context.APIContext, reviewerNames, teamReviewerNames []string) (reviewers []*user_model.User, teamReviewers []*organization.Team) {
	var err error
	for _, r := range reviewerNames {
		var reviewer *user_model.User
		if strings.Contains(r, "@") {
			reviewer, err = user_model.GetUserByEmail(ctx, r)
		} else {
			reviewer, err = user_model.GetUserByName(ctx, r)
		}

		if err != nil {
			if user_model.IsErrUserNotExist(err) {
				ctx.APIErrorNotFound("user doesn't exist: " + r)
				return nil, nil
			}
			ctx.APIErrorInternal(err)
			return nil, nil
		}

		reviewers = append(reviewers, reviewer)
	}

	if ctx.Repo.Repository.Owner.IsOrganization() && len(teamReviewerNames) > 0 {
		for _, t := range teamReviewerNames {
			var teamReviewer *organization.Team
			teamReviewer, err = organization.GetTeam(ctx, ctx.Repo.Owner.ID, t)
			if err != nil {
				if organization.IsErrTeamNotExist(err) {
					ctx.APIErrorNotFound("team doesn't exist: " + t)
					return nil, nil
				}
				ctx.APIErrorInternal(err)
				return nil, nil
			}

			teamReviewers = append(teamReviewers, teamReviewer)
		}
	}
	return reviewers, teamReviewers
}

func apiReviewRequest(ctx *context.APIContext, opts api.PullReviewRequestOptions, isAdd bool) {
	pr, err := issues_model.GetPullRequestByIndex(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("index"))
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}

	if err := pr.Issue.LoadRepo(ctx); err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	permDoer, err := access_model.GetDoerRepoPermission(ctx, pr.Issue.Repo, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	reviewers, teamReviewers := parseReviewersByNames(ctx, opts.Reviewers, opts.TeamReviewers)
	if ctx.Written() {
		return
	}

	writeReviewRequestError := func(err error) {
		switch {
		case issues_model.IsErrReviewRequestOnClosedPR(err):
			ctx.APIError(http.StatusForbidden, err.Error())
		case issues_model.IsErrNotValidReviewRequest(err):
			ctx.APIError(http.StatusUnprocessableEntity, err.Error())
		default:
			ctx.APIErrorInternal(err)
		}
	}

	var reviews []*issues_model.Review
	if isAdd {
		if err := issue_service.CheckReviewerTeams(ctx, pr.Issue, ctx.Doer, teamReviewers...); err != nil {
			writeReviewRequestError(err)
			return
		}
		reviews = make([]*issues_model.Review, 0, len(reviewers)+len(teamReviewers))
	}

	for _, reviewer := range reviewers {
		comment, err := issue_service.ReviewRequest(ctx, pr.Issue, ctx.Doer, &permDoer, reviewer, isAdd)
		if err != nil {
			writeReviewRequestError(err)
			return
		}

		if comment != nil && isAdd {
			if err = comment.LoadReview(ctx); err != nil {
				ctx.APIErrorInternal(err)
				return
			}
			reviews = append(reviews, comment.Review)
		}
	}

	if !isAdd {
		if err := issue_service.RemoveTeamReviewRequests(ctx, pr.Issue, ctx.Doer, teamReviewers...); err != nil {
			writeReviewRequestError(err)
			return
		}
		ctx.Status(http.StatusNoContent)
		return
	}

	comments, err := issue_service.AddTeamReviewRequests(ctx, pr.Issue, ctx.Doer, teamReviewers...)
	if err != nil {
		writeReviewRequestError(err)
		return
	}
	for _, comment := range comments {
		if err := comment.LoadReview(ctx); err != nil {
			ctx.APIErrorInternal(err)
			return
		}
		reviews = append(reviews, comment.Review)
	}
	apiReviews, err := convert.ToPullReviewList(ctx, reviews, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.JSON(http.StatusCreated, apiReviews)
}

// DismissPullReview dismiss a review for a pull request
func DismissPullReview(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/pulls/{index}/reviews/{id}/dismissals repository repoDismissPullReview
	// ---
	// summary: Dismiss a review for a pull request
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the review
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/DismissPullReviewOptions"
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullReview"
	//   default:
	//     "$ref": "#/responses/error"
	opts := web.GetForm[*api.DismissPullReviewOptions](ctx)
	dismissReview(ctx, opts.Message, true, opts.Priors)
}

// UnDismissPullReview cancel to dismiss a review for a pull request
func UnDismissPullReview(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/pulls/{index}/reviews/{id}/undismissals repository repoUnDismissPullReview
	// ---
	// summary: Cancel to dismiss a review for a pull request
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the review
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullReview"
	//   default:
	//     "$ref": "#/responses/error"
	dismissReview(ctx, "", false, false)
}

func dismissReview(ctx *context.APIContext, msg string, isDismiss, dismissPriors bool) {
	if !ctx.Repo.Permission.IsAdmin() {
		ctx.APIError(http.StatusForbidden, "Must be repo admin")
		return
	}
	review, _, isWrong := prepareSingleReview(ctx)
	if isWrong {
		return
	}

	if review.Type != issues_model.ReviewTypeApprove && review.Type != issues_model.ReviewTypeReject {
		ctx.APIError(http.StatusForbidden, "not need to dismiss this review because it's type is not Approve or change request")
		return
	}

	_, err := pull_service.DismissReview(ctx, review.ID, ctx.Repo.Repository.ID, msg, ctx.Doer, isDismiss, dismissPriors)
	if err != nil {
		if pull_service.IsErrDismissRequestOnClosedPR(err) {
			ctx.APIError(http.StatusForbidden, err.Error())
			return
		}
		ctx.APIErrorInternal(err)
		return
	}

	if review, err = issues_model.GetReviewByID(ctx, review.ID); err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	// convert response
	apiReview, err := convert.ToPullReview(ctx, review, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.JSON(http.StatusOK, apiReview)
}
