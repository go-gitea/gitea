// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/timeutil"

	"xorm.io/xorm"
)

func AddExpiresUnixToAccessTokenAndDeployKey(_ context.Context, x base.EngineMigration) error {
	type AccessToken struct {
		ExpiresUnix timeutil.TimeStamp `xorm:"NOT NULL DEFAULT 0"`
	}
	type DeployKey struct {
		ExpiresUnix timeutil.TimeStamp `xorm:"NOT NULL DEFAULT 0"`
	}

	_, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreDropIndices: true,
		IgnoreConstrains:  true,
	}, new(AccessToken), new(DeployKey))
	return err
}
