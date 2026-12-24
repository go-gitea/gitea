// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package webhook

import (
	"fmt"
	"html"
	"maps"
	"net/url"
	"strings"

	user_model "gitea.dev/models/user"
	webhook_model "gitea.dev/models/webhook"
	"gitea.dev/modules/base"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"
)

type linkFormatter = func(string, string) string

// noneLinkFormatter does not create a link but just returns the text
func noneLinkFormatter(url, text string) string {
	return text
}

// htmlLinkFormatter creates a HTML link
func htmlLinkFormatter(url, text string) string {
	return fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(url), html.EscapeString(text))
}

// pullRequestHTMLURL returns the pull request URL, deriving it from the
// repository and index when the payload carries no pull request (a deleted
// pull request is stored with a null pull_request).
func pullRequestHTMLURL(p *api.PullRequestPayload) string {
	if p.PullRequest != nil && p.PullRequest.HTMLURL != "" {
		return p.PullRequest.HTMLURL
	}
	return fmt.Sprintf("%s/pulls/%d", p.Repository.HTMLURL, p.Index)
}

func pullRequestTitle(p *api.PullRequestPayload) string {
	if p.PullRequest == nil {
		return ""
	}
	return p.PullRequest.Title
}

func pullRequestBody(p *api.PullRequestPayload) string {
	if p.PullRequest == nil {
		return ""
	}
	return p.PullRequest.Body
}

// getPullRequestInfo gets the information for a pull request
func getPullRequestInfo(p *api.PullRequestPayload) (title, link, by, operator, operateResult, assignees string) {
	title = fmt.Sprintf("[PullRequest-%s #%d]: %s\n%s", p.Repository.FullName, p.Index, p.Action, pullRequestTitle(p))
	var assignList []*api.User
	if p.PullRequest != nil {
		assignList = p.PullRequest.Assignees
	}
	assignStringList := make([]string, len(assignList))

	for i, user := range assignList {
		assignStringList[i] = user.UserName
	}
	switch p.Action {
	case api.HookIssueAssigned:
		operateResult = p.Sender.UserName + " assigned this"
		if names := getChangedAssigneeNames(p.Changes, p.Action, noneLinkFormatter); names != "" {
			operateResult = fmt.Sprintf("%s assign this to %s", p.Sender.UserName, names)
		}
	case api.HookIssueUnassigned:
		operateResult = p.Sender.UserName + " unassigned this for someone"
		if names := getChangedAssigneeNames(p.Changes, p.Action, noneLinkFormatter); names != "" {
			operateResult = fmt.Sprintf("%s unassigned this for %s", p.Sender.UserName, names)
		}
	case api.HookIssueMilestoned:
		if p.PullRequest != nil && p.PullRequest.Milestone != nil {
			operateResult = fmt.Sprintf("%s/milestone/%d", p.Repository.HTMLURL, p.PullRequest.Milestone.ID)
		}
	}
	link = pullRequestHTMLURL(p)
	if p.PullRequest != nil && p.PullRequest.Poster != nil {
		by = "PullRequest by " + p.PullRequest.Poster.UserName
	}
	if len(assignStringList) > 0 {
		assignees = "Assignees: " + strings.Join(assignStringList, ", ")
	}
	operator = "Operator: " + p.Sender.UserName
	return title, link, by, operator, operateResult, assignees
}

// getIssuesInfo gets the information for an issue
func getIssuesInfo(p *api.IssuePayload) (issueTitle, link, by, operator, operateResult, assignees string) {
	issueTitle = fmt.Sprintf("[Issue-%s #%d]: %s\n%s", p.Repository.FullName, p.Issue.Index, p.Action, p.Issue.Title)
	assignList := p.Issue.Assignees
	assignStringList := make([]string, len(assignList))

	for i, user := range assignList {
		assignStringList[i] = user.UserName
	}
	switch p.Action {
	case api.HookIssueAssigned:
		operateResult = p.Sender.UserName + " assigned this"
		if names := getChangedAssigneeNames(p.Changes, p.Action, noneLinkFormatter); names != "" {
			operateResult = fmt.Sprintf("%s assign this to %s", p.Sender.UserName, names)
		}
	case api.HookIssueUnassigned:
		operateResult = p.Sender.UserName + " unassigned this for someone"
		if names := getChangedAssigneeNames(p.Changes, p.Action, noneLinkFormatter); names != "" {
			operateResult = fmt.Sprintf("%s unassigned this for %s", p.Sender.UserName, names)
		}
	case api.HookIssueMilestoned:
		operateResult = fmt.Sprintf("%s/milestone/%d", p.Repository.HTMLURL, p.Issue.Milestone.ID)
	}
	link = p.Issue.HTMLURL
	by = "Issue by " + p.Issue.Poster.UserName
	if len(assignStringList) > 0 {
		assignees = "Assignees: " + strings.Join(assignStringList, ", ")
	}
	operator = "Operator: " + p.Sender.UserName
	return issueTitle, link, by, operator, operateResult, assignees
}

// getIssuesCommentInfo gets the information for a comment
func getIssuesCommentInfo(p *api.IssueCommentPayload) (title, link, by, operator string) {
	title = fmt.Sprintf("[Comment-%s #%d]: %s\n%s", p.Repository.FullName, p.Issue.Index, p.Action, p.Issue.Title)
	link = p.Issue.HTMLURL
	if p.IsPull {
		by = "PullRequest by " + p.Issue.Poster.UserName
	} else {
		by = "Issue by " + p.Issue.Poster.UserName
	}
	operator = "Operator: " + p.Sender.UserName
	return title, link, by, operator
}

func getChangedAssigneeNames(changes *api.ChangesPayload, action api.HookIssueAction, linkFormatter linkFormatter) string {
	if changes == nil {
		return ""
	}
	assignees := changes.AddedAssignees
	if action == api.HookIssueUnassigned {
		assignees = changes.RemovedAssignees
	}
	list := make([]string, len(assignees))
	for i, user := range assignees {
		list[i] = linkFormatter(setting.AppURL+url.PathEscape(user.UserName), user.UserName)
	}
	return strings.Join(list, ", ")
}

func getIssuesPayloadInfo(p *api.IssuePayload, linkFormatter linkFormatter, withSender bool) (text, issueTitle, extraMarkdown string, color int) {
	color = yellowColor
	issueTitle = fmt.Sprintf("#%d %s", p.Index, p.Issue.Title)
	titleLink := linkFormatter(fmt.Sprintf("%s/issues/%d", p.Repository.HTMLURL, p.Index), issueTitle)
	repoLink := linkFormatter(p.Repository.HTMLURL, p.Repository.FullName)

	switch p.Action {
	case api.HookIssueOpened:
		text = fmt.Sprintf("[%s] Issue opened: %s", repoLink, titleLink)
		color = orangeColor
	case api.HookIssueClosed:
		text = fmt.Sprintf("[%s] Issue closed: %s", repoLink, titleLink)
		color = redColor
	case api.HookIssueReOpened:
		text = fmt.Sprintf("[%s] Issue re-opened: %s", repoLink, titleLink)
	case api.HookIssueEdited:
		text = fmt.Sprintf("[%s] Issue edited: %s", repoLink, titleLink)
	case api.HookIssueAssigned:
		text = fmt.Sprintf("[%s] Issue assigned: %s", repoLink, titleLink)
		if names := getChangedAssigneeNames(p.Changes, p.Action, linkFormatter); names != "" {
			text = fmt.Sprintf("[%s] Issue assigned to %s: %s", repoLink, names, titleLink)
		}
		color = greenColor
	case api.HookIssueUnassigned:
		text = fmt.Sprintf("[%s] Issue unassigned: %s", repoLink, titleLink)
		if names := getChangedAssigneeNames(p.Changes, p.Action, linkFormatter); names != "" {
			text = fmt.Sprintf("[%s] Issue unassigned from %s: %s", repoLink, names, titleLink)
		}
	case api.HookIssueLabelUpdated:
		text = fmt.Sprintf("[%s] Issue labels updated: %s", repoLink, titleLink)
	case api.HookIssueLabelCleared:
		text = fmt.Sprintf("[%s] Issue labels cleared: %s", repoLink, titleLink)
	case api.HookIssueSynchronized:
		text = fmt.Sprintf("[%s] Issue synchronized: %s", repoLink, titleLink)
	case api.HookIssueMilestoned:
		mileStoneLink := fmt.Sprintf("%s/milestone/%d", p.Repository.HTMLURL, p.Issue.Milestone.ID)
		text = fmt.Sprintf("[%s] Issue milestoned to %s: %s", repoLink,
			linkFormatter(mileStoneLink, p.Issue.Milestone.Title), titleLink)
	case api.HookIssueDemilestoned:
		text = fmt.Sprintf("[%s] Issue milestone cleared: %s", repoLink, titleLink)
	case api.HookIssueDeleted:
		text = fmt.Sprintf("[%s] Issue deleted: %s", repoLink, titleLink)
		color = redColor
	}
	if withSender {
		text += " by " + linkFormatter(setting.AppURL+url.PathEscape(p.Sender.UserName), p.Sender.UserName)
	}

	if p.Action == api.HookIssueOpened || p.Action == api.HookIssueEdited {
		extraMarkdown = p.Issue.Body
	}

	return text, issueTitle, extraMarkdown, color
}

func getPullRequestPayloadInfo(p *api.PullRequestPayload, linkFormatter linkFormatter, withSender bool) (text, issueTitle, extraMarkdown string, color int) {
	color = yellowColor
	issueTitle = fmt.Sprintf("#%d %s", p.Index, pullRequestTitle(p))
	titleLink := linkFormatter(pullRequestHTMLURL(p), issueTitle)
	repoLink := linkFormatter(p.Repository.HTMLURL, p.Repository.FullName)

	switch p.Action {
	case api.HookIssueOpened:
		text = fmt.Sprintf("[%s] Pull request opened: %s", repoLink, titleLink)
		extraMarkdown = pullRequestBody(p)
		color = greenColor
	case api.HookIssueClosed:
		if p.PullRequest != nil && p.PullRequest.HasMerged {
			text = fmt.Sprintf("[%s] Pull request merged: %s", repoLink, titleLink)
			color = purpleColor
		} else {
			text = fmt.Sprintf("[%s] Pull request closed: %s", repoLink, titleLink)
			color = redColor
		}
	case api.HookIssueReOpened:
		text = fmt.Sprintf("[%s] Pull request re-opened: %s", repoLink, titleLink)
	case api.HookIssueEdited:
		text = fmt.Sprintf("[%s] Pull request edited: %s", repoLink, titleLink)
		extraMarkdown = pullRequestBody(p)
	case api.HookIssueAssigned:
		text = fmt.Sprintf("[%s] Pull request assigned: %s", repoLink, titleLink)
		if names := getChangedAssigneeNames(p.Changes, p.Action, linkFormatter); names != "" {
			text = fmt.Sprintf("[%s] Pull request assigned to %s: %s", repoLink, names, titleLink)
		}
		color = greenColor
	case api.HookIssueUnassigned:
		text = fmt.Sprintf("[%s] Pull request unassigned: %s", repoLink, titleLink)
		if names := getChangedAssigneeNames(p.Changes, p.Action, linkFormatter); names != "" {
			text = fmt.Sprintf("[%s] Pull request unassigned from %s: %s", repoLink, names, titleLink)
		}
	case api.HookIssueLabelUpdated:
		text = fmt.Sprintf("[%s] Pull request labels updated: %s", repoLink, titleLink)
	case api.HookIssueLabelCleared:
		text = fmt.Sprintf("[%s] Pull request labels cleared: %s", repoLink, titleLink)
	case api.HookIssueSynchronized:
		text = fmt.Sprintf("[%s] Pull request synchronized: %s", repoLink, titleLink)
	case api.HookIssueMilestoned:
		text = fmt.Sprintf("[%s] Pull request milestoned: %s", repoLink, titleLink)
		if p.PullRequest != nil && p.PullRequest.Milestone != nil {
			mileStoneLink := fmt.Sprintf("%s/milestone/%d", p.Repository.HTMLURL, p.PullRequest.Milestone.ID)
			text = fmt.Sprintf("[%s] Pull request milestoned to %s: %s", repoLink,
				linkFormatter(mileStoneLink, p.PullRequest.Milestone.Title), titleLink)
		}
	case api.HookIssueDemilestoned:
		text = fmt.Sprintf("[%s] Pull request milestone cleared: %s", repoLink, titleLink)
	case api.HookIssueReviewed:
		text = fmt.Sprintf("[%s] Pull request reviewed: %s", repoLink, titleLink)
		extraMarkdown = p.Review.Content
	case api.HookIssueReviewRequested, api.HookIssueReviewRequestRemoved:
		action := util.Iif(p.Action == api.HookIssueReviewRequested, "review requested", "review request removed")
		if p.RequestedReviewer != nil {
			action += " from " + linkFormatter(setting.AppURL+url.PathEscape(p.RequestedReviewer.UserName), p.RequestedReviewer.UserName)
		}
		text = fmt.Sprintf("[%s] Pull request %s: %s", repoLink, action, titleLink)
	case api.HookIssueEnqueued:
		text = fmt.Sprintf("[%s] Pull request added to merge queue: %s", repoLink, titleLink)
	case api.HookIssueDequeued:
		text = fmt.Sprintf("[%s] Pull request removed from merge queue: %s", repoLink, titleLink)
	case api.HookIssueDeleted:
		text = fmt.Sprintf("[%s] Pull request deleted: %s", repoLink, titleLink)
		color = redColor
	}
	if withSender {
		text += " by " + linkFormatter(setting.AppURL+p.Sender.UserName, p.Sender.UserName)
	}

	return text, issueTitle, extraMarkdown, color
}

func getReleasePayloadInfo(p *api.ReleasePayload, linkFormatter linkFormatter, withSender bool) (text string, color int) {
	repoLink := linkFormatter(p.Repository.HTMLURL, p.Repository.FullName)
	refLink := linkFormatter(p.Repository.HTMLURL+"/releases/tag/"+util.PathEscapeSegments(p.Release.TagName), p.Release.TagName)

	switch p.Action {
	case api.HookReleasePublished:
		text = fmt.Sprintf("[%s] Release created: %s", repoLink, refLink)
		color = greenColor
	case api.HookReleaseUpdated:
		text = fmt.Sprintf("[%s] Release updated: %s", repoLink, refLink)
		color = yellowColor
	case api.HookReleaseDeleted:
		text = fmt.Sprintf("[%s] Release deleted: %s", repoLink, refLink)
		color = redColor
	}
	if withSender {
		text += " by " + linkFormatter(setting.AppURL+url.PathEscape(p.Sender.UserName), p.Sender.UserName)
	}

	if p.Action != api.HookReleaseDeleted && len(p.Release.Attachments) > 0 {
		text += fmt.Sprintf(" (assets: %d)", len(p.Release.Attachments))
	}

	return text, color
}

func getWikiPayloadInfo(p *api.WikiPayload, linkFormatter linkFormatter, withSender bool) (string, int, string) {
	repoLink := linkFormatter(p.Repository.HTMLURL, p.Repository.FullName)
	pageLink := linkFormatter(p.Repository.HTMLURL+"/wiki/"+p.Page, p.Page)

	var text string
	color := greenColor

	switch p.Action {
	case api.HookWikiCreated:
		text = fmt.Sprintf("[%s] New wiki page '%s'", repoLink, pageLink)
	case api.HookWikiEdited:
		text = fmt.Sprintf("[%s] Wiki page '%s' edited", repoLink, pageLink)
		color = yellowColor
	case api.HookWikiDeleted:
		text = fmt.Sprintf("[%s] Wiki page '%s' deleted", repoLink, pageLink)
		color = redColor
	}

	if p.Action != api.HookWikiDeleted && p.Comment != "" {
		text += fmt.Sprintf(" (%s)", p.Comment)
	}

	if withSender {
		text += " by " + linkFormatter(setting.AppURL+url.PathEscape(p.Sender.UserName), p.Sender.UserName)
	}

	return text, color, pageLink
}

func getIssueCommentPayloadInfo(p *api.IssueCommentPayload, linkFormatter linkFormatter, withSender bool) (string, string, int) {
	repoLink := linkFormatter(p.Repository.HTMLURL, p.Repository.FullName)
	issueTitle := fmt.Sprintf("#%d %s", p.Issue.Index, p.Issue.Title)

	var text, typ, titleLink string
	color := yellowColor

	if p.IsPull {
		typ = "pull request"
		titleLink = linkFormatter(p.Comment.PRURL, issueTitle)
	} else {
		typ = "issue"
		titleLink = linkFormatter(p.Comment.IssueURL, issueTitle)
	}

	switch p.Action {
	case api.HookIssueCommentCreated:
		text = fmt.Sprintf("[%s] New comment on %s %s", repoLink, typ, titleLink)
		if p.IsPull {
			color = greenColorLight
		} else {
			color = orangeColorLight
		}
	case api.HookIssueCommentEdited:
		text = fmt.Sprintf("[%s] Comment edited on %s %s", repoLink, typ, titleLink)
	case api.HookIssueCommentDeleted:
		text = fmt.Sprintf("[%s] Comment deleted on %s %s", repoLink, typ, titleLink)
		color = redColor
	}
	if withSender {
		text += " by " + linkFormatter(setting.AppURL+url.PathEscape(p.Sender.UserName), p.Sender.UserName)
	}

	return text, issueTitle, color
}

func getRepoChangedFrom(p *api.RepositoryPayload) string {
	if p.Action == api.HookRepoTransferred {
		if org := p.Changes.Owner.From.Organization; org != nil {
			return org.UserName
		}
		return p.Changes.Owner.From.User.UserName
	}
	if p.Changes == nil || p.Changes.Name == nil {
		return ""
	}
	return p.Changes.Name.From
}

func getPackagePayloadInfo(p *api.PackagePayload, linkFormatter linkFormatter, withSender bool) (text string, color int) {
	refLink := linkFormatter(p.Package.HTMLURL, p.Package.Name+":"+p.Package.Version)

	switch p.Action {
	case api.HookPackageCreated:
		text = "Package created: " + refLink
		color = greenColor
	case api.HookPackageDeleted:
		text = "Package deleted: " + refLink
		color = redColor
	}
	if withSender {
		text += " by " + linkFormatter(setting.AppURL+url.PathEscape(p.Sender.UserName), p.Sender.UserName)
	}

	return text, color
}

func getStatusPayloadInfo(p *api.CommitStatusPayload, linkFormatter linkFormatter, withSender bool) (text string, color int) {
	refLink := linkFormatter(p.TargetURL, fmt.Sprintf("%s [%s]", p.Context, base.ShortSha(p.SHA)))

	text = fmt.Sprintf("Commit Status changed: %s - %s", refLink, p.Description)
	color = greenColor
	if withSender {
		if user_model.GetSystemUserByName(p.Sender.UserName) != nil {
			text += " by " + p.Sender.FullName
		} else {
			text += " by " + linkFormatter(setting.AppURL+url.PathEscape(p.Sender.UserName), p.Sender.UserName)
		}
	}

	return text, color
}

func getMergeGroupPayloadInfo(payload *api.MergeGroupPayload, linkFormatter linkFormatter, withSender bool) (text string, color int, commitURL string) {
	commitURL = payload.Repo.HTMLURL + "/commit/" + payload.MergeGroup.HeadSHA
	repoLink := linkFormatter(payload.Repo.HTMLURL, payload.Repo.FullName)
	commitLink := linkFormatter(commitURL, base.ShortSha(payload.MergeGroup.HeadSHA))
	baseRef := git.RefName(payload.MergeGroup.BaseRef)
	branchLink := linkFormatter(payload.Repo.HTMLURL+"/src/"+baseRef.RefWebLinkPath(), baseRef.ShortName())
	description := payload.Reason
	color = util.Iif(description == "merged", greenColor, greyColor)
	if payload.Action == api.HookMergeGroupChecksRequested {
		description, color = "checks requested", orangeColor
	}
	text = fmt.Sprintf("[%s:%s] Merge group %s: %s", repoLink, branchLink, description, commitLink)
	if withSender {
		text += " by " + linkFormatter(setting.AppURL+url.PathEscape(payload.Sender.UserName), payload.Sender.UserName)
	}
	return text, color, commitURL
}

func getWorkflowRunPayloadInfo(p *api.WorkflowRunPayload, linkFormatter linkFormatter, withSender bool) (text string, color int) {
	description := p.WorkflowRun.Conclusion
	if description == "" {
		description = p.WorkflowRun.Status
	}
	refLink := linkFormatter(p.WorkflowRun.HTMLURL, fmt.Sprintf("%s(#%d)", p.WorkflowRun.DisplayTitle, p.WorkflowRun.ID)+"["+base.ShortSha(p.WorkflowRun.HeadSha)+"]:"+description)

	text = fmt.Sprintf("Workflow Run %s: %s", p.Action, refLink)
	switch description {
	case "waiting", "pending":
		color = orangeColor
	case "queued":
		color = orangeColorLight
	case "success":
		color = greenColor
	case "failure":
		color = redColor
	case "cancelled":
		color = yellowColor
	case "skipped":
		color = purpleColor
	default:
		color = greyColor
	}
	if withSender {
		text += " by " + linkFormatter(setting.AppURL+url.PathEscape(p.Sender.UserName), p.Sender.UserName)
	}

	return text, color
}

func getWorkflowJobPayloadInfo(p *api.WorkflowJobPayload, linkFormatter linkFormatter, withSender bool) (text string, color int) {
	description := p.WorkflowJob.Conclusion
	if description == "" {
		description = p.WorkflowJob.Status
	}
	refLink := linkFormatter(p.WorkflowJob.HTMLURL, fmt.Sprintf("%s(#%d)", p.WorkflowJob.Name, p.WorkflowJob.RunID)+"["+base.ShortSha(p.WorkflowJob.HeadSha)+"]:"+description)

	text = fmt.Sprintf("Workflow Job %s: %s", p.Action, refLink)
	switch description {
	case "waiting":
		color = orangeColor
	case "queued":
		color = orangeColorLight
	case "success":
		color = greenColor
	case "failure":
		color = redColor
	case "cancelled":
		color = yellowColor
	case "skipped":
		color = purpleColor
	default:
		color = greyColor
	}
	if withSender {
		text += " by " + linkFormatter(setting.AppURL+url.PathEscape(p.Sender.UserName), p.Sender.UserName)
	}

	return text, color
}

// ToHook convert models.Webhook to api.Hook
// This function is not part of the convert package to prevent an import cycle
func ToHook(repoLink string, w *webhook_model.Webhook) (*api.Hook, error) {
	config := map[string]string{
		"url":          w.URL,
		"content_type": w.ContentType.Name(),
	}
	if w.Type == webhook_module.SLACK {
		s := GetSlackHook(w)
		config["channel"] = s.Channel
		config["username"] = s.Username
		config["icon_url"] = s.IconURL
		config["color"] = s.Color
	}

	return &api.Hook{
		ID:     w.ID,
		Name:   w.Name,
		Type:   w.Type,
		URL:    fmt.Sprintf("%s/settings/hooks/%d", repoLink, w.ID),
		Active: w.IsActive,
		Config: config,
		Events: w.EventsArray(),
		// the stored authorization header is a secret and must never be returned by the API,
		// consistent with the webhook secret which is also omitted from the response
		AuthorizationHeader: "",
		Updated:             w.UpdatedUnix.AsTime(),
		Created:             w.CreatedUnix.AsTime(),
		BranchFilter:        w.BranchFilter,
	}, nil
}

func ToHookDelivery(t *webhook_model.HookTask) *api.HookDelivery {
	delivery := &api.HookDelivery{
		UUID:        t.UUID,
		EventType:   string(t.EventType),
		IsDelivered: t.IsDelivered,
		IsSucceeded: t.IsSucceed,
	}
	if t.IsDelivered {
		delivery.Delivered = new(t.Delivered.AsTime())
	}
	if t.RequestInfo != nil {
		delivery.Request = &api.HookDeliveryRequest{
			URL:        t.RequestInfo.URL,
			HTTPMethod: t.RequestInfo.HTTPMethod,
			Headers:    maps.Clone(t.RequestInfo.Headers),
			Body:       t.RequestInfo.Body,
		}
		for name := range delivery.Request.Headers {
			if strings.EqualFold(name, "Authorization") {
				delivery.Request.Headers[name] = "******"
			}
		}
		if t.PayloadVersion == 1 && delivery.Request.Body == "" {
			delivery.Request.Body = t.PayloadContent
		}
	}
	if t.ResponseInfo != nil {
		delivery.Response = &api.HookDeliveryResponse{
			Status:  t.ResponseInfo.Status,
			Headers: t.ResponseInfo.Headers,
			Body:    t.ResponseInfo.Body,
		}
	}
	return delivery
}
