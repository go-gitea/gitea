// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"context"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"
)

// LimitNewAccessTokenExpiry prevents a new token from outliving the expiring access token the doer authenticated with.
func LimitNewAccessTokenExpiry(ctx context.Context, doer *user_model.User, t *auth_model.AccessToken) error {
	doerTokenID, ok := user_model.GetDoerAccessTokenID(doer)
	if !ok {
		return nil
	}
	doerToken, exist, err := db.GetByID[auth_model.AccessToken](ctx, doerTokenID) // under sudo the token belongs to the admin, not to the doer
	if err != nil {
		return err
	} else if !exist {
		return util.NewNotExistErrorf("access token not found")
	}
	if doerToken.ExpiresUnix == 0 {
		return nil
	}
	if t.ExpiresUnix == 0 {
		t.ExpiresUnix = doerToken.ExpiresUnix
	}
	if t.ExpiresUnix > doerToken.ExpiresUnix {
		return util.NewPermissionDeniedErrorf("cannot create an access token that expires later than the authenticating token")
	}
	return nil
}
