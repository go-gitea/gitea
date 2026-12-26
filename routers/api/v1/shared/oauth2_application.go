// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package shared

import (
	"net/http"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/web"
	"gitea.dev/routers/api/v1/utils"
	"gitea.dev/services/audit"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"
	"gitea.dev/services/forms"
)

// oauth2ApplicationOwnerID returns 0 for a nil owner, which means system-wide applications
func oauth2ApplicationOwnerID(owner *user_model.User) int64 {
	if owner == nil {
		return 0
	}
	return owner.ID
}

func ListOAuth2Applications(ctx *context.APIContext, owner *user_model.User) {
	apps, total, err := db.FindAndCount[auth_model.OAuth2Application](ctx, auth_model.FindOAuth2ApplicationsOptions{
		ListOptions: utils.GetListOptions(ctx),
		OwnerID:     oauth2ApplicationOwnerID(owner),
		IsGlobal:    owner == nil,
	})
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	apiApps := make([]*api.OAuth2Application, len(apps))
	for i := range apps {
		apiApps[i] = convert.ToOAuth2Application(apps[i])
		apiApps[i].ClientSecret = "" // Hide secret on application list
	}

	ctx.SetTotalCountHeader(total)
	ctx.JSON(http.StatusOK, &apiApps)
}

func CreateOAuth2Application(ctx *context.APIContext, owner *user_model.User) {
	data := web.GetForm[*api.CreateOAuth2ApplicationOptions](ctx)
	if invalidURI := forms.DetectInvalidOAuth2ApplicationRedirectURI(data.RedirectURIs); invalidURI != "" {
		ctx.APIError(http.StatusBadRequest, "invalid redirect URI: "+invalidURI)
		return
	}
	app, err := auth_model.CreateOAuth2Application(ctx, auth_model.CreateOAuth2ApplicationOptions{
		Name:                       data.Name,
		UserID:                     oauth2ApplicationOwnerID(owner),
		RedirectURIs:               data.RedirectURIs,
		ConfidentialClient:         data.ConfidentialClient,
		SkipSecondaryAuthorization: data.SkipSecondaryAuthorization,
		EnableDeviceFlow:           data.EnableDeviceFlow,
	})
	if err != nil {
		ctx.APIError(http.StatusBadRequest, "error creating oauth2 application")
		return
	}
	secret, err := app.GenerateClientSecret(ctx)
	if err != nil {
		ctx.APIError(http.StatusBadRequest, "error creating application secret")
		return
	}
	app.ClientSecret = secret

	audit.RecordScoped(ctx, owner, nil, audit.OAuth2ApplicationAdd, "oauth2_application", app.Name)

	ctx.JSON(http.StatusCreated, convert.ToOAuth2Application(app))
}

func GetOAuth2Application(ctx *context.APIContext, owner *user_model.User) {
	app, err := auth_model.GetOAuth2ApplicationByID(ctx, ctx.PathParamInt64("id"))
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	if app.UID != oauth2ApplicationOwnerID(owner) {
		ctx.APIErrorAuto(auth_model.ErrOAuthApplicationNotFound{ID: app.ID})
		return
	}

	app.ClientSecret = ""

	ctx.JSON(http.StatusOK, convert.ToOAuth2Application(app))
}

func UpdateOAuth2Application(ctx *context.APIContext, owner *user_model.User) {
	data := web.GetForm[*api.CreateOAuth2ApplicationOptions](ctx)
	if invalidURI := forms.DetectInvalidOAuth2ApplicationRedirectURI(data.RedirectURIs); invalidURI != "" {
		ctx.APIError(http.StatusBadRequest, "invalid redirect URI: "+invalidURI)
		return
	}

	app, err := auth_model.UpdateOAuth2Application(ctx, auth_model.UpdateOAuth2ApplicationOptions{
		Name:                       data.Name,
		UserID:                     oauth2ApplicationOwnerID(owner),
		ID:                         ctx.PathParamInt64("id"),
		RedirectURIs:               data.RedirectURIs,
		ConfidentialClient:         data.ConfidentialClient,
		EnableDeviceFlow:           data.EnableDeviceFlow,
		SkipSecondaryAuthorization: data.SkipSecondaryAuthorization,
	})
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	app.ClientSecret, err = app.GenerateClientSecret(ctx)
	if err != nil {
		ctx.APIError(http.StatusBadRequest, "error updating application secret")
		return
	}

	audit.RecordScoped(ctx, owner, nil, audit.OAuth2ApplicationUpdate, "oauth2_application", app.Name)
	audit.RecordScoped(ctx, owner, nil, audit.OAuth2ApplicationSecret, "oauth2_application", app.Name)

	ctx.JSON(http.StatusOK, convert.ToOAuth2Application(app))
}

func DeleteOAuth2Application(ctx *context.APIContext, owner *user_model.User) {
	app, err := auth_model.GetOAuth2ApplicationByID(ctx, ctx.PathParamInt64("id"))
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	if err := auth_model.DeleteOAuth2Application(ctx, app.ID, oauth2ApplicationOwnerID(owner)); err != nil {
		ctx.APIErrorAuto(err)
		return
	}

	audit.RecordScoped(ctx, owner, nil, audit.OAuth2ApplicationRemove, "oauth2_application", app.Name)

	ctx.Status(http.StatusNoContent)
}
