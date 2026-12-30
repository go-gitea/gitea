// Copyright 2014 The Gogs Authors. All rights reserved.
// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"net/http"
	"strings"

	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/routers/common"
	"gitea.dev/services/audit"
	auth_service "gitea.dev/services/auth"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
)

const (
	tplSettingsApplications templates.TplName = "user/settings/applications"
	tplAccessTokens         templates.TplName = "shared/user/access_tokens"
)

// Applications render manage access token page
func Applications(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("settings.applications")
	ctx.Data["PageIsSettingsApplications"] = true

	loadApplicationsData(ctx)
	if ctx.Written() {
		return
	}

	ctx.HTML(http.StatusOK, tplSettingsApplications)
}

type AccessTokensPanel struct {
	Tokens          []*auth_model.AccessToken
	ScopeCategories []string
	ScopePublicOnly auth_model.AccessTokenScope
	Link            string
	IsBot           bool
	NewTokenValue   string
}

func NewAccessTokensPanel(ctx *context.Context, owner *user_model.User, link string) *AccessTokensPanel {
	tokens, err := db.Find[auth_model.AccessToken](ctx, auth_model.ListAccessTokensOptions{UserID: owner.ID})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}
	panel := &AccessTokensPanel{
		Tokens:          tokens,
		ScopeCategories: auth_model.GetAccessTokenCategories(),
		ScopePublicOnly: auth_model.AccessTokenScopePublicOnly,
		Link:            link,
		IsBot:           owner.IsTypeBot(),
	}
	if !owner.IsAdmin {
		panel.ScopeCategories = util.SliceRemoveAll(panel.ScopeCategories, "admin")
	}
	return panel
}

func parseAccessTokenFields(ctx *context.Context) *auth_model.AccessToken {
	form := context.GetFetchActionForm[*forms.NewAccessTokenForm](ctx)
	if form == nil {
		return nil
	}

	var scopeNames []string
	const accessTokenScopePrefix = "scope-"
	for k, v := range ctx.FormValues() {
		if strings.HasPrefix(k, accessTokenScopePrefix) {
			scopeNames = append(scopeNames, v...)
		}
	}

	scope, err := auth_model.AccessTokenScope(strings.Join(scopeNames, ",")).Normalize()
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}
	if !scope.HasPermissionScope() {
		ctx.JSONError(ctx.Tr("settings.at_least_one_permission"))
		return nil
	}
	expiresUnix, ok := common.ParseExpiresField(ctx)
	if !ok {
		return nil
	}
	return &auth_model.AccessToken{Name: form.Name, Scope: scope, ExpiresUnix: expiresUnix}
}

func handleAccessTokenError(ctx *context.Context, name string, err error) {
	if errors.Is(err, util.ErrAlreadyExist) {
		ctx.JSONErrorWithField(ctx.Tr("settings.generate_token_name_duplicate", name), "name")
	} else {
		ctx.ServerErrorAuto(err)
	}
}

// CreateAccessToken handles the panel's create form, which posts to the panel link
func CreateAccessToken(ctx *context.Context, owner *user_model.User) {
	t := parseAccessTokenFields(ctx)
	if t == nil {
		return
	}
	if err := auth_service.CreateAccessToken(ctx, ctx.Doer, owner, t); err != nil {
		handleAccessTokenError(ctx, t.Name, err)
		return
	}

	panel := NewAccessTokensPanel(ctx, owner, ctx.Link)
	if ctx.Written() {
		return
	}
	panel.NewTokenValue = t.Token
	if err := ctx.Render.HTML(ctx.Resp, http.StatusOK, tplAccessTokens, panel, ctx.TemplateContext); err != nil {
		ctx.ServerErrorAuto(err)
	}
}

// ApplicationsPost response for add user's access token
func ApplicationsPost(ctx *context.Context) {
	CreateAccessToken(ctx, ctx.Doer)
}

// DeleteApplication response for delete user access token
func DeleteApplication(ctx *context.Context) {
	DeleteAccessToken(ctx, ctx.Doer)
}

func DeleteAccessToken(ctx *context.Context, owner *user_model.User) {
	t, err := auth_model.GetAccessTokenByID(ctx, ctx.FormInt64("id"), owner.ID)
	if err != nil {
		ctx.Flash.Error("GetAccessTokenByID: " + err.Error())
	} else if err := auth_model.DeleteAccessTokenByID(ctx, t.ID, owner.ID); err != nil {
		ctx.Flash.Error("DeleteAccessTokenByID: " + err.Error())
	} else {
		audit.Record(ctx, audit_model.UserAccessTokenRemove, owner, "token", t.Name)

		ctx.Flash.Success(ctx.Tr("settings.delete_token_success"))
	}

	ctx.JSONRedirect("")
}

// ApplicationsRegenerateToken response for regenerating the current user's access token
func ApplicationsRegenerateToken(ctx *context.Context) {
	RegenerateAccessToken(ctx, ctx.Doer)
}

// RegenerateAccessToken regenerates an access token belonging to owner
func RegenerateAccessToken(ctx *context.Context, owner *user_model.User) {
	fields := parseAccessTokenFields(ctx)
	if fields == nil {
		return
	}
	oldToken, err := auth_model.GetAccessTokenByID(ctx, ctx.FormInt64("id"), owner.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	t, err := auth_model.RegenerateAccessToken(ctx, oldToken.ID, owner.ID, fields.Name, fields.Scope, fields.ExpiresUnix)
	if err != nil {
		handleAccessTokenError(ctx, fields.Name, err)
		return
	}
	if t.Name != oldToken.Name {
		audit.Record(ctx, audit_model.UserAccessTokenRename, owner, "previous_token", oldToken.Name, "token", t.Name)
	}
	audit.Record(ctx, audit_model.UserAccessTokenRegenerate, owner, "token", t.Name, "token_scope", t.Scope)

	common.FlashNewToken(ctx, t.Token)
	ctx.JSONRedirect("")
}

func loadApplicationsData(ctx *context.Context) {
	ctx.Data["AccessTokens"] = NewAccessTokensPanel(ctx, ctx.Doer, ctx.Link)
	if ctx.Written() {
		return
	}
	ctx.Data["EnableOAuth2"] = setting.OAuth2.Enabled

	if setting.OAuth2.Enabled {
		var err error
		ctx.Data["Applications"], err = db.Find[auth_model.OAuth2Application](ctx, auth_model.FindOAuth2ApplicationsOptions{
			OwnerID: ctx.Doer.ID,
		})
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		ctx.Data["Grants"], err = auth_model.GetOAuth2GrantsByUserID(ctx, ctx.Doer.ID)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}
}
