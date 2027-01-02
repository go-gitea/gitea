// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package externalaccount

import (
	"context"
	"strconv"
	"strings"

	audit_model "gitea.dev/models/audit"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/structs"
	"gitea.dev/services/audit"

	"github.com/markbates/goth"
)

func toExternalLoginUser(authSourceID int64, user *user_model.User, gothUser goth.User) *user_model.ExternalLoginUser {
	return &user_model.ExternalLoginUser{
		ExternalID:        gothUser.UserID,
		UserID:            user.ID,
		LoginSourceID:     authSourceID,
		RawData:           gothUser.RawData,
		Provider:          gothUser.Provider,
		Email:             gothUser.Email,
		Name:              gothUser.Name,
		FirstName:         gothUser.FirstName,
		LastName:          gothUser.LastName,
		NickName:          gothUser.NickName,
		Description:       gothUser.Description,
		AvatarURL:         gothUser.AvatarURL,
		Location:          gothUser.Location,
		AccessToken:       gothUser.AccessToken,
		AccessTokenSecret: gothUser.AccessTokenSecret,
		RefreshToken:      gothUser.RefreshToken,
		ExpiresAt:         gothUser.ExpiresAt,
	}
}

// LinkAccountToUser link the gothUser to the user
func LinkAccountToUser(ctx context.Context, authSourceID int64, user *user_model.User, gothUser goth.User) error {
	externalLoginUser := toExternalLoginUser(authSourceID, user, gothUser)

	if err := user_model.LinkExternalToUser(ctx, user, externalLoginUser); err != nil {
		return err
	}

	audit.RecordAs(ctx, user, audit_model.UserExternalLoginAdd, user,
		"external_id", externalLoginUser.ExternalID, "provider", externalLoginUser.Provider)

	return updateMigrationsForGothUser(ctx, gothUser, user.ID)
}

// updateMigrationsForGothUser hands content migrated from the gothUser's git service over to the user
func updateMigrationsForGothUser(ctx context.Context, gothUser goth.User, userID int64) error {
	for _, tp := range structs.SupportedFullGitService {
		if strings.EqualFold(tp.Name(), gothUser.Provider) {
			return UpdateMigrationsByType(ctx, tp, gothUser.UserID, userID)
		}
	}
	return nil
}

// EnsureLinkExternalToUser link the gothUser to the user
func EnsureLinkExternalToUser(ctx context.Context, authSourceID int64, user *user_model.User, gothUser goth.User) error {
	externalLoginUser := toExternalLoginUser(authSourceID, user, gothUser)
	inserted, err := user_model.EnsureLinkExternalToUser(ctx, externalLoginUser)
	if err != nil || !inserted {
		return err
	}
	audit.RecordAs(ctx, user, audit_model.UserExternalLoginAdd, user,
		"external_id", externalLoginUser.ExternalID, "provider", externalLoginUser.Provider)
	return updateMigrationsForGothUser(ctx, gothUser, user.ID)
}

// UpdateMigrationsByType updates all migrated repositories' posterid from gitServiceType to replace originalAuthorID to posterID
func UpdateMigrationsByType(ctx context.Context, tp structs.GitServiceType, externalUserID string, userID int64) error {
	// Skip update if externalUserID is not a valid numeric ID or exceeds int64
	if _, err := strconv.ParseInt(externalUserID, 10, 64); err != nil {
		return nil
	}

	if err := issues_model.UpdateIssuesMigrationsByType(ctx, tp, externalUserID, userID); err != nil {
		return err
	}

	if err := issues_model.UpdateCommentsMigrationsByType(ctx, tp, externalUserID, userID); err != nil {
		return err
	}

	if err := repo_model.UpdateReleasesMigrationsByType(ctx, tp, externalUserID, userID); err != nil {
		return err
	}

	if err := issues_model.UpdateReactionsMigrationsByType(ctx, tp, externalUserID, userID); err != nil {
		return err
	}
	return issues_model.UpdateReviewsMigrationsByType(ctx, tp, externalUserID, userID)
}
