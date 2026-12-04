// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"strings"
	"testing"

	"gitea.dev/modelmigration/migrationtest"
	"gitea.dev/modules/setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWidenLegacyColumnsOnMSSQL(t *testing.T) {
	if !setting.Database.Type.IsMSSQL() {
		t.Skip("Only MSSQL needs a migration to widen its legacy columns")
	}

	type ExternalLoginUser struct {
		AccessToken, AccessTokenSecret, RefreshToken string
	}
	type Repository struct {
		Description, Website, OriginalURL string
	}
	type User struct {
		Theme string `xorm:"VARCHAR(30) NOT NULL DEFAULT ''"`
	}

	x, deferrable := migrationtest.PrepareTestEnv(t, 0)
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	for _, legacyVarchar := range []string{"varchar", "nvarchar"} {
		t.Run(legacyVarchar, func(t *testing.T) {
			x.Dialect().SetParams(map[string]string{"DEFAULT_VARCHAR": legacyVarchar})
			got := []any{new(ExternalLoginUser), new(Repository), new(User)}
			require.NoError(t, x.DropTables(got...))
			require.NoError(t, x.Sync(got...))

			for range 2 {
				require.NoError(t, WidenLegacyColumnsOnMSSQL(t.Context(), x))
			}

			text, url := strings.Repeat("界", 4001), strings.Repeat("界", 2048)
			want := []any{
				&ExternalLoginUser{AccessToken: text, AccessTokenSecret: text, RefreshToken: text},
				&Repository{Description: text, Website: url, OriginalURL: url},
				&User{Theme: strings.Repeat("a", 255)},
			}
			_, err := x.Insert(want...)
			require.NoError(t, err)
			for _, bean := range got {
				_, err = x.Get(bean)
				require.NoError(t, err)
			}
			assert.Equal(t, want, got)
		})
	}
}
