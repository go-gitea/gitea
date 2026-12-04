// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"
	"fmt"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/setting"
)

func WidenLegacyColumnsOnMSSQL(_ context.Context, x base.EngineMigration) error {
	if !setting.Database.Type.IsMSSQL() {
		return nil
	}
	var themeType string // the default constraint on theme forbids changing its base type
	if _, err := x.SQL("SELECT TYPE_NAME(system_type_id) FROM sys.columns WHERE object_id = OBJECT_ID('[user]') AND name = 'theme'").Get(&themeType); err != nil {
		return fmt.Errorf("WidenLegacyColumnsOnMSSQL: %w", err)
	}
	for _, alteration := range []string{
		"external_login_user ALTER COLUMN access_token NVARCHAR(MAX) NULL",
		"external_login_user ALTER COLUMN access_token_secret NVARCHAR(MAX) NULL",
		"external_login_user ALTER COLUMN refresh_token NVARCHAR(MAX) NULL",
		"repository ALTER COLUMN description NVARCHAR(MAX) NULL",
		"repository ALTER COLUMN website NVARCHAR(2048) NULL",
		"repository ALTER COLUMN original_url NVARCHAR(2048) NULL",
		"[user] ALTER COLUMN theme " + themeType + "(255) NOT NULL",
	} {
		if _, err := x.Exec("ALTER TABLE " + alteration); err != nil {
			return fmt.Errorf("WidenLegacyColumnsOnMSSQL: %s: %w", alteration, err)
		}
	}
	return nil
}
