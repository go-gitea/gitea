// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"cmp"
	"errors"
	"net/http"
	"slices"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	shared_label "gitea.dev/routers/web/shared/label"
	"gitea.dev/services/context"
	issue_service "gitea.dev/services/issue"
)

const (
	tplLabels templates.TplName = "repo/issue/labels"
)

// Labels render issue's labels page
func Labels(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("repo.labels")
	ctx.Data["PageIsIssueList"] = true
	ctx.Data["PageIsLabels"] = true
	ctx.Data["LabelTemplateFiles"] = repo_module.LabelTemplateFiles
	ctx.HTML(http.StatusOK, tplLabels)
}

// InitializeLabels init labels for a repository
func InitializeLabels(ctx *context.Context) {
	shared_label.InitializeLabels(ctx, ctx.Repo.Repository.ID, false, ctx.Repo.RepoLink+"/labels")
}

// RetrieveLabelsForList find all the labels of a repository and organization, it is only used by "/labels" page to list all labels
func RetrieveLabelsForList(ctx *context.Context) {
	labels, err := issues_model.GetLabelsByRepoID(ctx, ctx.Repo.Repository.ID, ctx.FormString("sort"), db.ListOptions{})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	for _, l := range labels {
		l.CalOpenIssues()
	}

	ctx.Data["Labels"] = labels

	if ctx.Repo.Owner.IsOrganization() {
		orgLabels, err := issues_model.GetLabelsByOrgID(ctx, ctx.Repo.Owner.ID, ctx.FormString("sort"), db.ListOptions{})
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		for _, l := range orgLabels {
			l.CalOpenOrgIssues(ctx, ctx.Repo.Repository.ID, l.ID)
		}
		switch ctx.FormString("sort") {
		case "leastissues":
			slices.SortStableFunc(orgLabels, func(label1, label2 *issues_model.Label) int {
				return cmp.Compare(label1.NumOpenRepoIssues, label2.NumOpenRepoIssues)
			})
		case "mostissues":
			slices.SortStableFunc(orgLabels, func(label1, label2 *issues_model.Label) int {
				return cmp.Compare(label2.NumOpenRepoIssues, label1.NumOpenRepoIssues)
			})
		}
		ctx.Data["OrgLabels"] = orgLabels

		org, err := organization.GetOrgByName(ctx, ctx.Repo.Owner.LowerName)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		if ctx.Doer != nil {
			ctx.Org.IsOwner, err = org.IsOwnedBy(ctx, ctx.Doer.ID)
			if err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			ctx.Org.OrgLink = org.AsUser().OrganisationLink()
			ctx.Data["IsOrganizationOwner"] = ctx.Org.IsOwner
			ctx.Data["OrganizationLink"] = ctx.Org.OrgLink
		}
	}
	ctx.Data["NumLabels"] = len(labels)
	ctx.Data["SortType"] = ctx.FormString("sort")
}

// NewLabel create new label for repository
func NewLabel(ctx *context.Context) {
	shared_label.NewLabel(ctx, ctx.Repo.Repository.ID, false, ctx.Repo.RepoLink+"/labels")
}

// UpdateLabel update a label's name and color
func UpdateLabel(ctx *context.Context) {
	shared_label.UpdateLabel(ctx, ctx.Repo.Repository.ID, false, ctx.Repo.RepoLink+"/labels")
}

// DeleteLabel delete a label
func DeleteLabel(ctx *context.Context) {
	shared_label.DeleteLabel(ctx, ctx.Repo.Repository.ID, false, ctx.Repo.RepoLink+"/labels")
}

// UpdateIssueLabel change issue's labels
func UpdateIssueLabel(ctx *context.Context) {
	issues := getActionIssues(ctx, perm.AccessModeWrite)
	if ctx.Written() {
		return
	}

	switch action := ctx.FormString("action"); action {
	case "clear":
		for _, issue := range issues {
			if err := issue_service.ClearLabels(ctx, issue, ctx.Doer); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
		}
	case "attach", "detach", "toggle", "toggle-alt":
		// scope the label to this repo (or its org) so a foreign label ID is 404, not an oracle
		labelID := ctx.FormInt64("id")
		label, err := issues_model.GetLabelInRepoOrOrgByID(ctx, ctx.Repo.Repository.ID, ctx.Repo.Owner.ID, ctx.Repo.Owner.IsOrganization(), labelID)
		if err != nil {
			if errors.Is(err, util.ErrNotExist) {
				ctx.HTTPError(http.StatusNotFound, "GetLabelByID")
			} else {
				ctx.ServerErrorAuto(err)
			}
			return
		}

		if action == "toggle" {
			// detach if any issues already have label, otherwise attach
			action = "attach"
			if label.ExclusiveScope() == "" {
				for _, issue := range issues {
					if issues_model.HasIssueLabel(ctx, issue.ID, label.ID) {
						action = "detach"
						break
					}
				}
			}
		} else if action == "toggle-alt" {
			// always detach with alt key pressed, to be able to remove
			// scoped labels
			action = "detach"
		}

		if action == "attach" {
			for _, issue := range issues {
				if err = issue_service.AddLabel(ctx, issue, ctx.Doer, label); err != nil {
					ctx.ServerErrorAuto(err)
					return
				}
			}
		} else {
			for _, issue := range issues {
				if err = issue_service.RemoveLabel(ctx, issue, ctx.Doer, label); err != nil {
					ctx.ServerErrorAuto(err)
					return
				}
			}
		}
	default:
		ctx.JSONError("invalid action: " + action)
		return
	}

	ctx.JSONOK()
}
