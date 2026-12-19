// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package codespace

import (
	"errors"
	"net/http"
	"strconv"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	codespace_service "gitea.dev/services/codespace"
	"gitea.dev/services/context"
)

const (
	tplAdminCodespaceManagers      templates.TplName = "codespace/admin_managers"
	tplAdminCodespaceManagerDetail templates.TplName = "codespace/admin_manager_detail"
	tplUserCodespaceSettings       templates.TplName = "codespace/user_settings"
	tplUserCodespaceManagerDetail  templates.TplName = "codespace/user_manager_detail"
)

const (
	adminManagerSettingsPath = "/-/admin/codespaces/managers"
	userManagerSettingsPath  = "/user/settings/codespaces/managers"
)

// AdminManagers renders site-wide Manager settings.
func AdminManagers(ctx *context.Context) {
	renderManagerSettings(ctx, adminManagerSettings(), tplAdminCodespaceManagers)
}

// AdminManager renders one site-visible Manager and its bound Codespaces.
func AdminManager(ctx *context.Context) {
	renderManagerDetail(ctx, adminManagerSettings(), tplAdminCodespaceManagerDetail)
}

// AdminManagerDelete removes one site-visible Manager from its management page.
func AdminManagerDelete(ctx *context.Context) {
	handleManagerDelete(ctx, adminManagerSettings())
}

func AdminManagerUpdate(ctx *context.Context) {
	handleManagerUpdate(ctx, adminManagerSettings().ManagerSettingsOptions)
}

// AdminRegistrationTokenReset rotates the site-wide registration token.
func AdminRegistrationTokenReset(ctx *context.Context) {
	handleRegistrationTokenReset(ctx, adminManagerSettings())
}

// UserSettings renders current user's Manager settings.
func UserSettings(ctx *context.Context) {
	renderManagerSettings(ctx, userManagerSettings(ctx), tplUserCodespaceSettings)
}

// UserManager renders one Manager owned by the current user and its bound Codespaces.
func UserManager(ctx *context.Context) {
	renderManagerDetail(ctx, userManagerSettings(ctx), tplUserCodespaceManagerDetail)
}

// UserManagerDelete removes one Manager owned by the current user.
func UserManagerDelete(ctx *context.Context) {
	handleManagerDelete(ctx, userManagerSettings(ctx))
}

func UserManagerUpdate(ctx *context.Context) {
	handleManagerUpdate(ctx, userManagerSettings(ctx).ManagerSettingsOptions)
}

// UserRegistrationTokenReset rotates the current user's registration token.
func UserRegistrationTokenReset(ctx *context.Context) {
	handleRegistrationTokenReset(ctx, userManagerSettings(ctx))
}

type managerSettingsPage struct {
	codespace_service.ManagerSettingsOptions
	actionBase string
	pageFlag   string
}

func adminManagerSettings() managerSettingsPage {
	return managerSettingsPage{
		ManagerSettingsOptions: codespace_service.ManagerSettingsOptions{Scope: codespace_service.ManagerSettingsScopeSite},
		actionBase:             setting.AppSubURL + adminManagerSettingsPath,
		pageFlag:               "PageIsAdminCodespaceManagers",
	}
}

func userManagerSettings(ctx *context.Context) managerSettingsPage {
	return managerSettingsPage{
		ManagerSettingsOptions: codespace_service.ManagerSettingsOptions{Scope: codespace_service.ManagerSettingsScopeUser, UserID: ctx.Doer.ID},
		actionBase:             setting.AppSubURL + userManagerSettingsPath,
		pageFlag:               "PageIsCodespaceSettings",
	}
}

func renderManagerSettings(ctx *context.Context, opts managerSettingsPage, template templates.TplName) {
	settingsView, err := codespace_service.ListManagerSettings(ctx, opts.ManagerSettingsOptions)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Title"] = ctx.Tr("codespace.managers")
	ctx.Data[opts.pageFlag] = true
	ctx.Data["ManagerSettings"] = settingsView
	ctx.Data["ManagerTotal"] = len(settingsView.Managers)
	ctx.Data["ActionBase"] = opts.actionBase
	ctx.Data["IsSiteManagerSettings"] = opts.Scope == codespace_service.ManagerSettingsScopeSite
	if opts.Scope == codespace_service.ManagerSettingsScopeSite {
		page := max(ctx.FormInt("page"), 1)
		unassigned, err := codespace_service.ListGovernanceCodespaces(ctx, codespace_service.GovernanceListOptions{
			Unassigned: true,
			Page:       page,
			PageSize:   setting.UI.Admin.UserPagingNum,
		})
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		ctx.Data["Codespaces"] = unassigned.Rows
		ctx.Data["CodespaceTotal"] = unassigned.Total
		ctx.Data["CodespaceEmptyMessage"] = ctx.Tr("codespace.no_unassigned_codespaces")
		ctx.Data["CodespaceActionBase"] = opts.actionBase + "/unassigned"
		ctx.Data["Page"] = context.NewPagerBuilder(ctx).TotalCount(unassigned.Total).PerPageLimit(setting.UI.Admin.UserPagingNum).CurPage(page).Build()
	}
	ctx.HTML(http.StatusOK, template)
}

func renderManagerDetail(ctx *context.Context, opts managerSettingsPage, template templates.TplName) {
	page := max(ctx.FormInt("page"), 1)
	detail, err := codespace_service.GetManagerDetail(ctx, codespace_service.ManagerDetailOptions{
		ManagerSettingsOptions: opts.ManagerSettingsOptions,
		ManagerID:              ctx.PathParamInt64("manager_id"),
		Page:                   page,
		PageSize:               setting.UI.Admin.UserPagingNum,
	})
	if err != nil {
		if errors.Is(err, codespace_service.ErrManagerSettingsNotFound) {
			ctx.NotFound()
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}
	ctx.Data["Title"] = detail.Manager.Name
	ctx.Data[opts.pageFlag] = true
	ctx.Data["Manager"] = detail.Manager
	ctx.Data["Codespaces"] = detail.Codespaces
	ctx.Data["CodespaceTotal"] = detail.Total
	ctx.Data["CodespaceEmptyMessage"] = ctx.Tr("codespace.no_bound_codespaces")
	ctx.Data["ActionBase"] = opts.actionBase
	ctx.Data["IsSiteManagerSettings"] = opts.Scope == codespace_service.ManagerSettingsScopeSite
	ctx.Data["CodespaceActionBase"] = opts.actionBase + "/" + strconv.FormatInt(detail.Manager.ID, 10) + "/codespaces"
	ctx.Data["Page"] = context.NewPagerBuilder(ctx).TotalCount(detail.Total).PerPageLimit(setting.UI.Admin.UserPagingNum).CurPage(page).Build()
	ctx.HTML(http.StatusOK, template)
}

func handleManagerDelete(ctx *context.Context, opts managerSettingsPage) {
	err := codespace_service.DeleteManager(ctx, codespace_service.DeleteManagerOptions{
		Scope:     opts.Scope,
		UserID:    opts.UserID,
		ManagerID: ctx.PathParamInt64("manager_id"),
		Confirm:   ctx.FormString("confirm") == "delete-manager",
	})
	if err != nil {
		handleManagerActionError(ctx, err)
		return
	}
	ctx.JSONRedirect(opts.actionBase)
}

func handleRegistrationTokenReset(ctx *context.Context, opts managerSettingsPage) {
	_, err := codespace_service.RotateManagerRegistrationToken(ctx, opts.ManagerSettingsOptions)
	if err != nil {
		handleManagerActionError(ctx, err)
		return
	}
	ctx.Flash.Success(ctx.Tr("codespace.registration_token_reset_success"))
	ctx.JSONRedirect(opts.actionBase)
}

func handleManagerUpdate(ctx *context.Context, opts codespace_service.ManagerSettingsOptions) {
	if err := codespace_service.UpdateManagerName(ctx, opts, ctx.PathParamInt64("manager_id"), ctx.FormString("name")); err != nil {
		handleManagerActionError(ctx, err)
		return
	}
	ctx.Flash.Success(ctx.Tr("settings.saved_successfully"))
	ctx.JSONRedirect(ctx.Req.URL.Path)
}

func handleManagerActionError(ctx *context.Context, err error) {
	switch {
	case errors.Is(err, codespace_service.ErrManagerSettingsNotFound):
		ctx.JSONErrorNotFound()
	case errors.Is(err, codespace_service.ErrManagerSettingsNameInvalid):
		ctx.JSONErrorWithField(ctx.Tr("codespace.manager_name_invalid"), "name")
	case errors.Is(err, codespace_service.ErrManagerSettingsConfirmRequired):
		ctx.JSONError(ctx.Tr("codespace.error.confirm_required"))
	case errors.Is(err, codespace_service.ErrManagerSettingsOwnershipConflict):
		ctx.JSONError(ctx.Tr("codespace.manager_ownership_conflict"))
	case errors.Is(err, codespace_service.ErrManagerSettingsChanged):
		ctx.JSONError(ctx.Tr("codespace.manager_settings_changed"))
	default:
		ctx.JSONErrorAuto(err)
	}
}
