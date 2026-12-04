// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"
	"fmt"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/setting"
)

func WidenExternalLoginUserTokens(_ context.Context, x base.EngineMigration) error {
	if !setting.Database.Type.IsMSSQL() { // startup sync widens VARCHAR to TEXT on MySQL and PostgreSQL
		return nil
	}
	for _, column := range []string{"access_token", "access_token_secret", "refresh_token"} {
		if _, err := x.Exec("ALTER TABLE external_login_user ALTER COLUMN " + column + " NVARCHAR(MAX) NULL"); err != nil {
			return fmt.Errorf("WidenExternalLoginUserTokens: %s: %w", column, err)
		}
	}
	return nil
}
