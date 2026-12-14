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

	// If the grant is no longer valid, disable the user and delete local tokens. If the OAuth2 provider still
	// recognizes them as a valid user, they will be able to login via their provider and reactivate their account.
	if refreshErr != nil {
		return db.WithTx(ctx, func(ctx context.Context) error {
			// HINT: OAUTH-AUTO-SYNC-USER-ACTIVATION
			// Only accounts disabled here get the empty-token signature that allows reactivation at OAuth2 sign-in,
			// accounts that were already inactive (e.g. disabled by an admin) must stay disabled.
			if hasUser && user.IsActive {
				log.Info("SyncExternalUsers[%s] disabling user %d", source.AuthSource.Name, user.ID)
				opts := &user_service.UpdateOptions{IsActive: optional.Some(false)}
				if err := user_service.UpdateUser(audit.WithDoer(ctx, user_model.NewAuthSourceUser()), user, opts); err != nil {
					return err
				}
				u.AccessToken = ""
				u.ExpiresAt = time.Time{}
			}
			u.RefreshToken = "" // also prevents us from checking this in subsequent runs
			return user_model.UpdateExternalUserByExternalID(ctx, u)
		})
	}

	u.AccessToken = token.AccessToken
	u.ExpiresAt = token.Expiry

	// Some providers only update access tokens and don't provide a new refresh token, so keep the old one if it's empty
	if token.RefreshToken != "" {
		u.RefreshToken = token.RefreshToken
	}

	return user_model.UpdateExternalUserByExternalID(ctx, u)
}
