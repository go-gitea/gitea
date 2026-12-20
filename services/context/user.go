// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package context

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"gitea.dev/models/organization"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/session"
	"gitea.dev/modules/util"
)

func isProfileVisibleToDoer(ctx context.Context, user, doer *user_model.User) bool {
	if user.IsOrganization() {
		return organization.HasOrgOrUserVisible(ctx, user, doer)
	} else {
		return user_model.IsUserVisibleToViewer(ctx, user, doer)
	}
}

func ReqContextUserVisibleToDoer() func(ctx *Context) {
	return func(ctx *Context) {
		if !isProfileVisibleToDoer(ctx, ctx.ContextUser, ctx.Doer) {
			ctx.NotFound()
		}
	}
}

// UserAssignmentWeb returns a middleware to handle context-user assignment for web routes
func UserAssignmentWeb() func(ctx *Context) {
	return func(ctx *Context) {
		ctx.ContextUser = userAssignment(ctx.Base, ctx.Doer, ctx.ServerErrorAuto)
		ctx.Data["ContextUser"] = ctx.ContextUser
		// redirect user/org pages like "/{username}" and "/{username}/-/..." to the canonical letter casing,
		// requests with a repository name are handled by RepoAssignment or are git requests which shouldn't be redirected
		if username := ctx.PathParam("username"); ctx.ContextUser != nil && ctx.PathParam("reponame") == "" &&
			username != ctx.ContextUser.Name && isProfileVisibleToDoer(ctx, ctx.ContextUser, ctx.Doer) {
			redirectToCanonicalPathPrefix(ctx.Base, "/"+url.PathEscape(username), "/"+url.PathEscape(ctx.ContextUser.Name))
		}
	}
}

// UserAssignmentAPI returns a middleware to handle context-user assignment for api routes
func UserAssignmentAPI() func(ctx *APIContext) {
	return func(ctx *APIContext) {
		ctx.ContextUser = userAssignment(ctx.Base, ctx.Doer, ctx.APIErrorAuto)
	}
}

func userAssignment(ctx *Base, doer *user_model.User, errCb func(error)) (contextUser *user_model.User) {
	username := ctx.PathParam("username")

	if doer != nil && strings.EqualFold(doer.LowerName, username) {
		contextUser = doer
	} else {
		var err error
		contextUser, err = user_model.GetUserByName(ctx, username)
		if err != nil {
			if errors.Is(err, util.ErrNotExist) {
				if redirectUserID, err := user_model.LookupUserRedirect(ctx, username); err == nil {
					RedirectToUser(ctx, doer, username, redirectUserID)
				} else if errors.Is(err, util.ErrNotExist) {
					errCb(util.NewNotExistErrorf("user not found"))
				} else {
					errCb(fmt.Errorf("LookupUserRedirect: %w", err))
				}
			} else {
				errCb(fmt.Errorf("GetUserByName: %w", err))
			}
			return nil
		}
	}
	if !user_model.DoerTokenAllowsOwner(doer, contextUser) {
		errCb(util.NewNotExistErrorf("user not found"))
		return nil
	}
	return contextUser
}

func IsDoerSessionImpersonated(sess session.Store) bool {
	return sess.Get(session.KeyImpersonatorData) != nil
}
