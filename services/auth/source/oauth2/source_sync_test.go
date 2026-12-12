// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package oauth2

import (
	"testing"
	"time"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/auth"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSource(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()

	source := &Source{
		Provider: "fake",
		ConfigBase: auth.ConfigBase{
			AuthSource: &auth.Source{
				ID:            12,
				Type:          auth.OAuth2,
				Name:          "fake",
				IsActive:      true,
				IsSyncEnabled: true,
			},
		},
	}

	user := &user_model.User{
		LoginName:   "external",
		LoginType:   auth.OAuth2,
		LoginSource: source.AuthSource.ID,
		Name:        "test",
		Email:       "external@example.com",
	}

	err := user_model.CreateUser(t.Context(), user, &user_model.Meta{}, &user_model.CreateUserOverwriteOptions{})
	assert.NoError(t, err)

	e := &user_model.ExternalLoginUser{
		ExternalID:    "external",
		UserID:        user.ID,
		LoginSourceID: user.LoginSource,
		RefreshToken:  "valid",
	}
	err = user_model.LinkExternalToUser(t.Context(), user, e)
	assert.NoError(t, err)

	provider, err := createProvider(source.AuthSource.Name, source)
	assert.NoError(t, err)

	t.Run("refresh", func(t *testing.T) {
		t.Run("valid", func(t *testing.T) {
			err := source.refresh(t.Context(), provider, e)
			assert.NoError(t, err)

			e, ok, err := user_model.GetExternalLogin(t.Context(), e.LoginSourceID, e.ExternalID)
			assert.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, "refresh", e.RefreshToken)
			assert.Equal(t, "token", e.AccessToken)

			u, err := user_model.GetUserByID(t.Context(), user.ID)
			assert.NoError(t, err)
			assert.True(t, u.IsActive)
		})

		t.Run("expired", func(t *testing.T) {
			for _, wantAccessToken := range []string{"", "token"} {
				e.AccessToken = "token"
				e.RefreshToken = "expired"
				e.ExpiresAt = time.Unix(1, 0)
				require.NoError(t, source.refresh(t.Context(), provider, e))

				stored, found, err := user_model.GetExternalLogin(t.Context(), e.LoginSourceID, e.ExternalID)
				require.NoError(t, err)
				require.True(t, found)
				assert.Empty(t, stored.RefreshToken)
				assert.Equal(t, wantAccessToken, stored.AccessToken)
				assert.Equal(t, wantAccessToken == "", stored.ExpiresAt.IsZero())
			}
			unittest.AssertCount(t, &audit_model.Event{Action: audit_model.UserActive, ScopeID: user.ID, ActorID: user_model.AuthSourceUserID}, 1)

			assert.False(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: user.ID}).IsActive)
		})
	})
}
