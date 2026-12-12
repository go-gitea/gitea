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

func getIssueOrPRInfo(
	kind string,
	repo *api.Repository,
	index int64,
	title, htmlURL, posterName string,
	assignList []*api.User,
	milestone *api.Milestone,
	action api.HookIssueAction,
	senderName string,
	changes *api.ChangesPayload,
) (resTitle, link, by, operator, operateResult, assignees string) {
	resTitle = fmt.Sprintf("[%s-%s #%d]: %s\n%s", kind, repo.FullName, index, action, title)
	assignStringList := make([]string, len(assignList))
	for i, user := range assignList {
		assignStringList[i] = user.UserName
	}
	switch action {
	case api.HookIssueAssigned:
		operateResult = senderName + " assigned this"
		if names := getChangedAssigneeNames(changes, action, noneLinkFormatter); names != "" {
			operateResult = fmt.Sprintf("%s assign this to %s", senderName, names)
		}
	case api.HookIssueUnassigned:
		operateResult = senderName + " unassigned this for someone"
		if names := getChangedAssigneeNames(changes, action, noneLinkFormatter); names != "" {
			operateResult = fmt.Sprintf("%s unassigned this for %s", senderName, names)
		}
	case api.HookIssueMilestoned:
		operateResult = fmt.Sprintf("%s/milestone/%d", repo.HTMLURL, milestone.ID)
	}
	link = htmlURL
	by = kind + " by " + posterName
	if len(assignStringList) > 0 {
		assignees = "Assignees: " + strings.Join(assignStringList, ", ")
	}
	operator = "Operator: " + senderName
	return resTitle, link, by, operator, operateResult, assignees
}

// getPullRequestInfo gets the information for a pull request
func getPullRequestInfo(p *api.PullRequestPayload) (title, link, by, operator, operateResult, assignees string) {
	return getIssueOrPRInfo("PullRequest", p.Repository, p.PullRequest.Index, p.PullRequest.Title, p.PullRequest.HTMLURL, p.PullRequest.Poster.UserName, p.PullRequest.Assignees, p.PullRequest.Milestone, p.Action, p.Sender.UserName, p.Changes)
}

// getIssuesInfo gets the information for an issue
func getIssuesInfo(p *api.IssuePayload) (issueTitle, link, by, operator, operateResult, assignees string) {
	return getIssueOrPRInfo("Issue", p.Repository, p.Issue.Index, p.Issue.Title, p.Issue.HTMLURL, p.Issue.Poster.UserName, p.Issue.Assignees, p.Issue.Milestone, p.Action, p.Sender.UserName, p.Changes)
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

type issueOrPRPayloadView struct {
	kind       string
	openColor  int
	index      int64
	title      string
	body       string
	itemURL    string
	repo       *api.Repository
	action     api.HookIssueAction
	changes    *api.ChangesPayload
	milestone  *api.Milestone
	senderName string
	escapeUser bool
	hasMerged  bool
	review     *api.ReviewPayload
}

func getIssueOrPRPayloadInfo(v issueOrPRPayloadView, linkFormatter linkFormatter, withSender bool) (text, issueTitle, extraMarkdown string, color int) {
	color = yellowColor
	issueTitle = fmt.Sprintf("#%d %s", v.index, v.title)
	titleLink := linkFormatter(v.itemURL, issueTitle)
	repoLink := linkFormatter(v.repo.HTMLURL, v.repo.FullName)

	switch v.action {
	case api.HookIssueOpened:
		text = fmt.Sprintf("[%s] %s opened: %s", repoLink, v.kind, titleLink)
		extraMarkdown = v.body
		color = v.openColor
	case api.HookIssueClosed:
		if v.hasMerged {
			text = fmt.Sprintf("[%s] %s merged: %s", repoLink, v.kind, titleLink)
			color = purpleColor
		} else {
			text = fmt.Sprintf("[%s] %s closed: %s", repoLink, v.kind, titleLink)
			color = redColor
		}
	case api.HookIssueReOpened:
		text = fmt.Sprintf("[%s] %s re-opened: %s", repoLink, v.kind, titleLink)
	case api.HookIssueEdited:
		text = fmt.Sprintf("[%s] %s edited: %s", repoLink, v.kind, titleLink)
		extraMarkdown = v.body
	case api.HookIssueAssigned:
		text = fmt.Sprintf("[%s] %s assigned: %s", repoLink, v.kind, titleLink)
		if names := getChangedAssigneeNames(v.changes, v.action, linkFormatter); names != "" {
			text = fmt.Sprintf("[%s] %s assigned to %s: %s", repoLink, v.kind, names, titleLink)
		}
		color = greenColor
	case api.HookIssueUnassigned:
		text = fmt.Sprintf("[%s] %s unassigned: %s", repoLink, v.kind, titleLink)
		if names := getChangedAssigneeNames(v.changes, v.action, linkFormatter); names != "" {
			text = fmt.Sprintf("[%s] %s unassigned from %s: %s", repoLink, v.kind, names, titleLink)
		}
	case api.HookIssueLabelUpdated:
		text = fmt.Sprintf("[%s] %s labels updated: %s", repoLink, v.kind, titleLink)
	case api.HookIssueLabelCleared:
		text = fmt.Sprintf("[%s] %s labels cleared: %s", repoLink, v.kind, titleLink)
	case api.HookIssueSynchronized:
		text = fmt.Sprintf("[%s] %s synchronized: %s", repoLink, v.kind, titleLink)
	case api.HookIssueMilestoned:
		mileStoneLink := fmt.Sprintf("%s/milestone/%d", v.repo.HTMLURL, v.milestone.ID)
		text = fmt.Sprintf("[%s] %s milestoned to %s: %s", repoLink, v.kind,
			linkFormatter(mileStoneLink, v.milestone.Title), titleLink)
	case api.HookIssueDemilestoned:
		text = fmt.Sprintf("[%s] %s milestone cleared: %s", repoLink, v.kind, titleLink)
	case api.HookIssueReviewed:
		text = fmt.Sprintf("[%s] %s reviewed: %s", repoLink, v.kind, titleLink)
		extraMarkdown = v.review.Content
	case api.HookIssueReviewRequested:
		text = fmt.Sprintf("[%s] %s review requested: %s", repoLink, v.kind, titleLink)
	case api.HookIssueReviewRequestRemoved:
		text = fmt.Sprintf("[%s] %s review request removed: %s", repoLink, v.kind, titleLink)
	case api.HookIssueEnqueued:
		text = fmt.Sprintf("[%s] %s added to merge queue: %s", repoLink, v.kind, titleLink)
	case api.HookIssueDequeued:
		text = fmt.Sprintf("[%s] %s removed from merge queue: %s", repoLink, v.kind, titleLink)
	}
	if withSender {
		senderPath := v.senderName
		if v.escapeUser {
			senderPath = url.PathEscape(senderPath)
		}
		text += " by " + linkFormatter(setting.AppURL+senderPath, v.senderName)
	}

	return text, issueTitle, extraMarkdown, color
}

func getIssuesPayloadInfo(p *api.IssuePayload, linkFormatter linkFormatter, withSender bool) (text, issueTitle, extraMarkdown string, color int) {
	return getIssueOrPRPayloadInfo(issueOrPRPayloadView{
		kind:       "Issue",
		openColor:  orangeColor,
		index:      p.Index,
		title:      p.Issue.Title,
		body:       p.Issue.Body,
		itemURL:    fmt.Sprintf("%s/issues/%d", p.Repository.HTMLURL, p.Index),
		repo:       p.Repository,
		action:     p.Action,
		changes:    p.Changes,
		milestone:  p.Issue.Milestone,
		senderName: p.Sender.UserName,
		escapeUser: true,
	}, linkFormatter, withSender)
}

func getPullRequestPayloadInfo(p *api.PullRequestPayload, linkFormatter linkFormatter, withSender bool) (text, issueTitle, extraMarkdown string, color int) {
	return getIssueOrPRPayloadInfo(issueOrPRPayloadView{
		kind:       "Pull request",
		openColor:  greenColor,
		index:      p.Index,
		title:      p.PullRequest.Title,
		body:       p.PullRequest.Body,
		itemURL:    p.PullRequest.URL,
		repo:       p.Repository,
		action:     p.Action,
		changes:    p.Changes,
		milestone:  p.PullRequest.Milestone,
		senderName: p.Sender.UserName,
		hasMerged:  p.PullRequest.HasMerged,
		review:     p.Review,
	}, linkFormatter, withSender)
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
	pageLink := linkFormatter(p.Repository.HTMLURL+"/wiki/"+url.PathEscape(p.Page), p.Page)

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

func getWorkflowPayloadInfo(kind, name string, id int64, headSHA, htmlURL, status, conclusion, action, senderName string, linkFormatter linkFormatter, withSender bool) (text string, color int) {
	description := conclusion
	if description == "" {
		description = status
	}
	refLink := linkFormatter(htmlURL, fmt.Sprintf("%s(#%d)", name, id)+"["+base.ShortSha(headSHA)+"]:"+description)

	text = fmt.Sprintf("%s %s: %s", kind, action, refLink)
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
		text += " by " + linkFormatter(setting.AppURL+url.PathEscape(senderName), senderName)
	}

	return text, color
}

func getWorkflowRunPayloadInfo(p *api.WorkflowRunPayload, linkFormatter linkFormatter, withSender bool) (text string, color int) {
	return getWorkflowPayloadInfo("Workflow Run", p.WorkflowRun.DisplayTitle, p.WorkflowRun.ID, p.WorkflowRun.HeadSha, p.WorkflowRun.HTMLURL, p.WorkflowRun.Status, p.WorkflowRun.Conclusion, p.Action, p.Sender.UserName, linkFormatter, withSender)
}

func getWorkflowJobPayloadInfo(p *api.WorkflowJobPayload, linkFormatter linkFormatter, withSender bool) (text string, color int) {
	return getWorkflowPayloadInfo("Workflow Job", p.WorkflowJob.Name, p.WorkflowJob.RunID, p.WorkflowJob.HeadSha, p.WorkflowJob.HTMLURL, p.WorkflowJob.Status, p.WorkflowJob.Conclusion, p.Action, p.Sender.UserName, linkFormatter, withSender)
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
