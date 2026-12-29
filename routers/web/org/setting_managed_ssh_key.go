// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"errors"
	"net/http"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	shared_user "gitea.dev/routers/web/shared/user"
	"gitea.dev/services/context"
	repo_service "gitea.dev/services/repository"
)

const tplSettingsManagedSSHKey templates.TplName = "org/settings/managed_ssh_key"

func ManagedSSHKey(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("settings.managed_ssh_title")
	ctx.Data["PageIsOrgSettings"] = true
	ctx.Data["PageIsOrgSettingsManagedSSHKey"] = true

	if _, err := shared_user.RenderUserOrgHeader(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	keypair, err := user_model.GetSSHKeypairByOwner(ctx, ctx.Org.Organization.ID)
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["ManagedSSHKey"] = keypair
	ctx.HTML(http.StatusOK, tplSettingsManagedSSHKey)
}

func RegenerateManagedSSHKey(ctx *context.Context) {
	if _, err := repo_service.RegenerateManagedSSHKey(ctx, ctx.Org.Organization.AsUser()); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Flash.Success(ctx.Tr("settings.managed_ssh_generated"))
	ctx.JSONRedirect(ctx.Org.OrgLink + "/settings/managed_ssh_key")
}
