// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"net/http"

	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"
)

// SearchCandidates searches candidate users for dropdown list
func SearchCandidates(ctx *context.Context) {
	searchUserTypes := []user_model.UserType{user_model.UserTypeIndividual}
	if ctx.FormBool("orgs") {
		searchUserTypes = append(searchUserTypes, user_model.UserTypeOrganization)
	}
	if ctx.FormBool("bots") {
		searchUserTypes = append(searchUserTypes, user_model.UserTypeBot)
	}
	users, _, err := user_model.SearchUsers(ctx, user_model.SearchUserOptions{
		Actor:       ctx.Doer,
		Keyword:     ctx.FormTrim("q"),
		Types:       searchUserTypes,
		IsActive:    optional.Some(true),
		ListOptions: db.ListOptions{PageSize: setting.UI.MembersPagingNum},
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.JSON(http.StatusOK, map[string]any{"data": convert.ToUsers(ctx, ctx.Doer, users)})
}
