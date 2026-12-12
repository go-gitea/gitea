// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	shared_label "gitea.dev/routers/web/shared/label"
	"gitea.dev/services/context"
)

// RetrieveLabels find all the labels of an organization
func RetrieveLabels(ctx *context.Context) {
	labels, err := issues_model.GetLabelsByOrgID(ctx, ctx.Org.Organization.ID, ctx.FormString("sort"), db.ListOptions{})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	for _, l := range labels {
		l.CalOpenIssues()
	}
	ctx.Data["Labels"] = labels
	ctx.Data["NumLabels"] = len(labels)
	ctx.Data["SortType"] = ctx.FormString("sort")
}

// NewLabel create new label for organization
func NewLabel(ctx *context.Context) {
	shared_label.NewLabel(ctx, ctx.Org.Organization.ID, true, ctx.Org.OrgLink+"/settings/labels")
}

// UpdateLabel update a label's name and color
func UpdateLabel(ctx *context.Context) {
	shared_label.UpdateLabel(ctx, ctx.Org.Organization.ID, true, ctx.Org.OrgLink+"/settings/labels")
}

// DeleteLabel delete a label
func DeleteLabel(ctx *context.Context) {
	shared_label.DeleteLabel(ctx, ctx.Org.Organization.ID, true, ctx.Org.OrgLink+"/settings/labels")
}

// InitializeLabels init labels for an organization
func InitializeLabels(ctx *context.Context) {
	shared_label.InitializeLabels(ctx, ctx.Org.Organization.ID, true, ctx.Org.OrgLink+"/settings/labels")
}
