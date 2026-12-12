// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package label

import (
	"errors"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/modules/label"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
)

func GetLabelEditForm(ctx *context.Context) *forms.CreateLabelForm {
	form := web.GetForm[*forms.CreateLabelForm](ctx)
	if ctx.HasError() {
		ctx.JSONError(ctx.GetErrMsg())
		return nil
	}
	var err error
	form.Color, err = label.NormalizeColor(form.Color)
	if err != nil {
		ctx.JSONError(ctx.Tr("repo.issues.label_color_invalid"))
		return nil
	}
	return form
}

// NewLabel creates a new label for either an organization or repository.
func NewLabel(ctx *context.Context, ownerID int64, isOrg bool, redirectLink string) {
	form := GetLabelEditForm(ctx)
	if ctx.Written() {
		return
	}

	l := &issues_model.Label{
		Name:           form.Title,
		Exclusive:      form.Exclusive,
		ExclusiveOrder: form.ExclusiveOrder,
		Description:    form.Description,
		Color:          form.Color,
	}
	if isOrg {
		l.OrgID = ownerID
	} else {
		l.RepoID = ownerID
	}
	if err := issues_model.NewLabel(ctx, l); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.JSONRedirect(redirectLink)
}

// UpdateLabel updates an existing label for either an organization or repository.
func UpdateLabel(ctx *context.Context, ownerID int64, isOrg bool, redirectLink string) {
	form := GetLabelEditForm(ctx)
	if ctx.Written() {
		return
	}

	var (
		l   *issues_model.Label
		err error
	)
	if isOrg {
		l, err = issues_model.GetLabelInOrgByID(ctx, ownerID, form.ID)
	} else {
		l, err = issues_model.GetLabelInRepoByID(ctx, ownerID, form.ID)
	}
	if errors.Is(err, util.ErrNotExist) {
		ctx.JSONErrorNotFound()
		return
	} else if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	l.Name = form.Title
	l.Exclusive = form.Exclusive
	l.ExclusiveOrder = form.ExclusiveOrder
	l.Description = form.Description
	l.Color = form.Color
	l.SetArchived(form.IsArchived)
	if err := issues_model.UpdateLabel(ctx, l); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.JSONRedirect(redirectLink)
}

// DeleteLabel deletes a label for either an organization or repository.
func DeleteLabel(ctx *context.Context, ownerID int64, isOrg bool, redirectLink string) {
	var err error
	if isOrg {
		err = issues_model.DeleteOrgLabel(ctx, ownerID, ctx.FormInt64("id"))
	} else {
		err = issues_model.DeleteRepoLabel(ctx, ownerID, ctx.FormInt64("id"))
	}
	if err != nil {
		ctx.Flash.Error("DeleteLabel: " + err.Error())
	} else {
		ctx.Flash.Success(ctx.Tr("repo.issues.label_deletion_success"))
	}

	ctx.JSONRedirect(redirectLink)
}

// InitializeLabels initializes labels from a template for either an organization or repository.
func InitializeLabels(ctx *context.Context, ownerID int64, isOrg bool, redirectLink string) {
	form := web.GetForm[*forms.InitializeLabelsForm](ctx)
	if ctx.HasError() {
		ctx.Redirect(redirectLink)
		return
	}

	if err := repo_module.InitializeLabels(ctx, ownerID, form.TemplateName, isOrg); err != nil {
		if errTemplateLoad, ok := err.(label.ErrTemplateLoad); ok {
			ctx.Flash.Error(ctx.Tr("repo.issues.label_templates.fail_to_load_file", form.TemplateName, errTemplateLoad.OriginalError))
			ctx.Redirect(redirectLink)
			return
		}
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Redirect(redirectLink)
}
