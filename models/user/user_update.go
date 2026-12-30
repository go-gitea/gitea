// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"context"

	"gitea.dev/models/db"
	"gitea.dev/modules/util"
)

var ErrOrgArchived = util.ErrorWrapTranslatable(util.ErrorWrap(util.ErrPermissionDenied, "organization is archived"), "org.is_archived")

// IncrUserRepoNum checks the archived state in the update itself, so a concurrent archiving can't be missed
func IncrUserRepoNum(ctx context.Context, userID int64) error {
	updated, err := db.GetEngine(ctx).Incr("num_repos").Where("id = ? AND archived_unix = 0", userID).Update(new(User))
	if err == nil && updated == 0 {
		return ErrOrgArchived
	}
	return err
}
