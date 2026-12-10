// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package oauth2

import (
	"context"
	"time"

	"gitea.dev/models/auth"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/services/audit"
	user_service "gitea.dev/services/user"

	"github.com/markbates/goth"
	"golang.org/x/oauth2"
)

// Sync causes this OAuth2 source to synchronize its users with the db.
func (source *Source) Sync(ctx context.Context, updateExisting bool) error {
	log.Trace("Doing: SyncExternalUsers[%s] %d", source.AuthSource.Name, source.AuthSource.ID)

	if !updateExisting {
		log.Info("SyncExternalUsers[%s] not running since updateExisting is false", source.AuthSource.Name)
		return nil
	}

	provider, err := createProvider(source.AuthSource.Name, source)
	if err != nil {
		return err
	}

	if !provider.RefreshTokenAvailable() {
		log.Trace("SyncExternalUsers[%s] provider doesn't support refresh tokens, can't synchronize", source.AuthSource.Name)
		return nil
	}

	opts := user_model.FindExternalUserOptions{
		HasRefreshToken: true,
		Expired:         true,
		LoginSourceID:   source.AuthSource.ID,
	}
	return db.IterateByColumn(ctx, "external_id", opts.ToConds(), func(ctx context.Context, u *user_model.ExternalLoginUser) error {
		return source.refresh(ctx, provider, u)
	})
}

func (source *Source) refresh(ctx context.Context, provider goth.Provider, u *user_model.ExternalLoginUser) error {
	log.Trace("Syncing login_source_id=%d external_id=%s expiration=%s", u.LoginSourceID, u.ExternalID, u.ExpiresAt)

	token, refreshErr := provider.RefreshToken(u.RefreshToken)
	if retrieveErr, ok := refreshErr.(*oauth2.RetrieveError); refreshErr != nil && (!ok || retrieveErr.ErrorCode != "invalid_grant") {
		return refreshErr
	}

	user, hasUser, err := user_model.GetIndividualUserByLoginSource(ctx, auth.OAuth2, u.LoginSourceID, u.ExternalID)
	if err != nil {
		return err
	}

	if refreshErr != nil {
		u.RefreshToken = ""
		if !hasUser || !user.IsActive {
			return user_model.UpdateExternalUserByExternalID(ctx, u) // keep the access token so sign-in only reactivates accounts disabled by this sync
		}
		return db.WithTx(ctx, func(ctx context.Context) error {
			log.Info("SyncExternalUsers[%s] disabling user %d", source.AuthSource.Name, user.ID)
			opts := &user_service.UpdateOptions{IsActive: optional.Some(false)}
			if err := user_service.UpdateUser(audit.WithDoer(ctx, user_model.NewAuthSourceUser()), user, opts); err != nil {
				return err
			}

			u.AccessToken = ""
			u.ExpiresAt = time.Time{}

			return user_model.UpdateExternalUserByExternalID(ctx, u)
		})
	}

	u.AccessToken = token.AccessToken
	u.ExpiresAt = token.Expiry

	if token.RefreshToken != "" { // some providers only issue a new access token
		u.RefreshToken = token.RefreshToken
	}

	return user_model.UpdateExternalUserByExternalID(ctx, u)
}
