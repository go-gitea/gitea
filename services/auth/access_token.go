// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"context"

	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
)

func CreateAccessToken(ctx context.Context, doer, owner *user_model.User, token *auth_model.AccessToken) error {
	if err := restrictNewAccessToken(doer, token); err != nil {
		return err
	}
	token.UID = owner.ID
	if exist, err := auth_model.AccessTokenByNameExists(ctx, token); err != nil {
		return err
	} else if exist {
		return util.NewAlreadyExistErrorf("access token name has been used already")
	}
	if err := auth_model.NewAccessToken(ctx, token); err != nil {
		return err
	}
	audit.Record(ctx, audit_model.UserAccessTokenAdd, owner, "token", token.Name, "token_scope", token.Scope)
	return nil
}

// restrictNewAccessToken keeps a token-authenticated doer from creating a token that can do more or lives longer than its own
func restrictNewAccessToken(doer *user_model.User, token *auth_model.AccessToken) error {
	doerScope, ok := user_model.GetDoerTokenScope(doer)
	if !ok {
		return nil
	}
	hasScope, err := doerScope.CanCreateChildScope(token.Scope)
	if err != nil {
		return err
	}
	if !hasScope {
		return util.NewPermissionDeniedErrorf("cannot create an access token with a broader scope than the authenticating token")
	}
	if token.Scope, err = token.Scope.EnforcePublicOnlyFrom(doerScope); err != nil {
		return err
	}

	doerExpiry := user_model.GetDoerTokenExpiry(doer)
	if token.ExpiresUnix == 0 {
		token.ExpiresUnix = doerExpiry
	} else if doerExpiry != 0 && token.ExpiresUnix > doerExpiry {
		return util.NewPermissionDeniedErrorf("cannot create an access token that expires later than the authenticating token")
	}
	return nil
}
