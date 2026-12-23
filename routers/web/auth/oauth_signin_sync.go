// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"fmt"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
	asymkey_service "gitea.dev/services/asymkey"
	"gitea.dev/services/audit"
	"gitea.dev/services/auth/source/oauth2"
	"gitea.dev/services/context"
	user_service "gitea.dev/services/user"

	"github.com/markbates/goth"
)

// must not run before a required second factor passed, see finishTwoFactorSignIn
func oauth2SignInSync(ctx *context.Context, source *oauth2.Source, u *user_model.User, gothUser *goth.User) {
	oauth2UpdateAvatarIfNeed(ctx, gothUser.AvatarURL, u)

	// sync full name
	fullNameKey := util.IfZero(source.FullNameClaimName, "name")
	fullName, _ := gothUser.RawData[fullNameKey].(string)
	fullName = util.IfZero(fullName, gothUser.Name)

	// need to update if the user has no full name set
	shouldUpdateFullName := u.FullName == ""
	// force to update if the attribute is set
	shouldUpdateFullName = shouldUpdateFullName || source.FullNameClaimName != ""
	// only update if the full name is different
	shouldUpdateFullName = shouldUpdateFullName && u.FullName != fullName
	if shouldUpdateFullName {
		u.FullName = fullName
		if err := user_model.UpdateUserCols(ctx, u, "full_name"); err != nil {
			log.Error("Unable to sync OAuth2 user full name %s: %v", gothUser.Provider, err)
		}
	}

	// sync user flags (admin/restricted)
	isAdmin, isRestricted := getUserAdminAndRestrictedFromGroupClaims(source, gothUser)
	if isAdmin.Has() || isRestricted.Has() {
		if err := user_service.UpdateUser(audit.WithDoer(ctx, user_model.NewAuthSourceUser()), u, &user_service.UpdateOptions{IsAdmin: isAdmin, IsRestricted: isRestricted}); err != nil {
			log.Error("Unable to sync OAuth2 user admin or restricted status %s: %v", gothUser.Provider, err)
		}
	}

	if err := oauth2UpdateSSHPubIfNeed(ctx, source, gothUser, u); err != nil {
		log.Error("Unable to sync OAuth2 SSH public key %s: %v", gothUser.Provider, err)
	}
}

func oauth2SyncGetSSHKeys(source *oauth2.Source, gothUser *goth.User) ([]string, error) {
	value, exists := gothUser.RawData[source.SSHPublicKeyClaimName]
	if !exists {
		return []string{}, nil
	}
	rawSlice, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("invalid SSH public key value type: %T", value)
	}

	sshKeys := make([]string, 0, len(rawSlice))
	for _, v := range rawSlice {
		str, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("invalid SSH public key value item type: %T", v)
		}
		sshKeys = append(sshKeys, str)
	}
	return sshKeys, nil
}

func oauth2UpdateSSHPubIfNeed(ctx *context.Context, source *oauth2.Source, gothUser *goth.User, user *user_model.User) error {
	if source.SSHPublicKeyClaimName == "" {
		return nil
	}
	sshKeys, err := oauth2SyncGetSSHKeys(source, gothUser)
	if err != nil {
		return err
	}
	if !asymkey_service.SynchronizePublicKeys(ctx, user, source.AuthSource, sshKeys, false) {
		return nil
	}
	return asymkey_service.RewriteAllPublicKeys(ctx)
}
