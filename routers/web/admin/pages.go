// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package admin

import (
	"net/http"

	pages_model "gitea.dev/models/pages"
	"gitea.dev/modules/templates"
	"gitea.dev/services/context"
	pages_service "gitea.dev/services/pages"
)

const tplPages templates.TplName = "admin/pages"

const pagesOneTimeTokenSessionKey = "admin_pages_one_time_token"

// Pages shows registered Pages instances.
func Pages(ctx *context.Context) {
	instances, err := pages_model.ListInstances(ctx)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Title"] = ctx.Tr("admin.pages")
	ctx.Data["PageIsAdminPages"] = true
	ctx.Data["PagesInstances"] = instances
	if token := ctx.Session.Get(pagesOneTimeTokenSessionKey); token != nil {
		if err := ctx.Session.Delete(pagesOneTimeTokenSessionKey); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		if token, ok := token.(string); ok {
			ctx.Data["PagesOneTimeToken"] = token
		}
	}
	ctx.HTML(http.StatusOK, tplPages)
}

// PagesPost manages Pages instances.
func PagesPost(ctx *context.Context) {
	var token string
	var err error
	switch ctx.FormString("action") {
	case "create":
		_, token, err = pages_service.CreateInstance(ctx)
		if err != nil {
			ctx.Flash.Error(ctx.Tr("admin.pages.create_error"))
		}
	case "reset":
		token, err = pages_service.ResetInstanceCredential(ctx, ctx.FormInt64("instance_id"))
		if err != nil {
			ctx.Flash.Error(ctx.Tr("admin.pages.reset_error"))
		}
	case "remove":
		if err := pages_service.RemoveInstance(ctx, ctx.FormInt64("instance_id")); err != nil {
			ctx.Flash.Error(ctx.Tr("admin.pages.remove_error"))
		} else {
			ctx.Flash.Success(ctx.Tr("admin.pages.remove_success"))
		}
	default:
		ctx.Flash.Error(ctx.Tr("admin.pages.invalid_action"))
	}
	if token != "" {
		if err := ctx.Session.Set(pagesOneTimeTokenSessionKey, token); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}
	ctx.Redirect(ctx.Link)
}
