// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package ldap

import (
	"context"
	"fmt"
	"strings"

	audit_model "gitea.dev/models/audit"
	user_model "gitea.dev/models/user"
	auth_module "gitea.dev/modules/auth"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	asymkey_service "gitea.dev/services/asymkey"
	"gitea.dev/services/audit"
	source_service "gitea.dev/services/auth/source"
	user_service "gitea.dev/services/user"
)

// Authenticate queries if login/password is valid against the LDAP directory pool,
// and create a local user if success when enabled.
func (source *Source) Authenticate(ctx context.Context, user *user_model.User, userName, password string) (*user_model.User, error) {
	ctx = audit.WithDoer(ctx, user_model.NewAuthSourceUser())

	loginName := userName
	if user != nil {
		loginName = user.LoginName
	}
	sr := source.SearchEntry(loginName, password, source.AuthSource.IsDLDAP())
	if sr == nil {
		// User is not in LDAP database, or password is invalid (direct bind)
		return nil, user_model.ErrUserNotExist{Name: loginName, ExtraMsg: "not in LDAP database or invalid password"}
	}
	// Fallback.
	// FIXME: this fallback would cause problems when the "Username" attribute is not set and a user inputs their email.
	// In this case, the email would be used as the username, and will cause the "CreateUser" failure for the first login.
	if sr.Username == "" {
		if strings.Contains(userName, "@") {
			log.Error("No username in search result (Username Attribute is not set properly?), using email as username might cause problems")
		}
		sr.Username = userName
	}
	username := normalizeUsername(sr.Username)
	if sr.Mail == "" {
		sr.Mail = username + "@localhost.local"
	}
	isAttributeSSHPublicKeySet := strings.TrimSpace(source.AttributeSSHPublicKey) != ""

	if user == nil {
		candidate, err := user_model.GetIndividualUserByName(ctx, username)
		if err != nil && !user_model.IsErrUserNotExist(err) {
			return nil, err
		}
		// names can collide after normalization, and another source can have the same LDAP username for someone else
		if candidate != nil && directoryUsername(candidate) == strings.ToLower(sr.Username) &&
			(username == sr.Username || candidate.LoginSource == source.AuthSource.ID) {
			user = candidate
		}
	}

	// Update User admin flag if exist
	if user != nil && !user.ProhibitLogin {
		opts := &user_service.UpdateOptions{}
		if source.AdminFilter != "" && user.IsAdmin != sr.IsAdmin {
			// Change existing admin flag only if AdminFilter option is set
			opts.IsAdmin = user_service.UpdateOptionFieldFromSync(sr.IsAdmin)
		}
		if !sr.IsAdmin && source.RestrictedFilter != "" && user.IsRestricted != sr.IsRestricted {
			// Change existing restricted flag only if RestrictedFilter option is set
			opts.IsRestricted = optional.Some(sr.IsRestricted)
		}
		if opts.IsAdmin.Has() || opts.IsRestricted.Has() {
			if err := user_service.UpdateUser(ctx, user, opts); err != nil {
				return nil, err
			}
		}
	}

	if user != nil {
		if isAttributeSSHPublicKeySet && asymkey_service.SynchronizePublicKeys(ctx, user, source.AuthSource, sr.SSHPublicKey, source.SSHKeysAreVerified) {
			if err := asymkey_service.RewriteAllPublicKeys(ctx); err != nil {
				return user, err
			}
		}
	} else {
		if username != sr.Username && !strings.EqualFold(userName, sr.Username) {
			// the entered name is an alias like the email, but directoryUsername needs the LDAP username as LoginName
			if source.SearchEntry(sr.Username, password, source.AuthSource.IsDLDAP()) == nil {
				return nil, fmt.Errorf("LDAP username %q is not a valid Gitea username and can't be used to sign in to this source", sr.Username)
			}
			userName = sr.Username
		}
		user = &user_model.User{
			Name:        username,
			FullName:    composeFullName(sr.Name, sr.Surname, sr.Username),
			Email:       sr.Mail,
			LoginType:   source.AuthSource.Type,
			LoginSource: source.AuthSource.ID,
			LoginName:   userName,
			IsAdmin:     sr.IsAdmin,
		}
		overwriteDefault := &user_model.CreateUserOverwriteOptions{
			IsRestricted: optional.Some(sr.IsRestricted),
			IsActive:     optional.Some(true),
		}

		err := user_model.CreateUser(ctx, user, &user_model.Meta{}, overwriteDefault)
		if err != nil {
			return user, err
		}

		audit.Record(ctx, audit_model.UserCreate, user)

		if isAttributeSSHPublicKeySet && asymkey_service.AddPublicKeysBySource(ctx, user, source.AuthSource, sr.SSHPublicKey, source.SSHKeysAreVerified) {
			if err := asymkey_service.RewriteAllPublicKeys(ctx); err != nil {
				return user, err
			}
		}
		if source.AttributeAvatar != "" {
			_ = user_service.UploadAvatar(ctx, user, sr.Avatar)
		}
	}

	source.syncGPGKeys(ctx, user, sr.GPGPublicKey)

	if source.GroupsEnabled && (source.GroupTeamMap != "" || source.GroupTeamMapRemoval) {
		groupTeamMapping, err := auth_module.UnmarshalGroupTeamMapping(source.GroupTeamMap)
		if err != nil {
			return user, err
		}
		if err := source_service.SyncGroupsToTeams(ctx, user, sr.Groups, groupTeamMapping, source.GroupTeamMapRemoval); err != nil {
			return user, err
		}
	}

	return user, nil
}
