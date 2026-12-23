// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"testing"

	asymkey_model "gitea.dev/models/asymkey"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/test"
	"gitea.dev/services/auth/source/ldap"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockBotSource struct {
	auth_model.ConfigBase
}

func (s *mockBotSource) FromDB(bs []byte) error { return nil }
func (s *mockBotSource) ToDB() ([]byte, error)  { return []byte("{}"), nil }

func (s *mockBotSource) Authenticate(ctx context.Context, _ *user_model.User, login, _ string) (*user_model.User, error) {
	return user_model.GetUserByName(ctx, login)
}

const mockBotSourceType auth_model.Type = 100

func TestUserSignIn_BotCannotSignIn(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	auth_model.RegisterTypeConfig(mockBotSourceType, &mockBotSource{})

	bot := &user_model.User{Name: "test-bot", Email: "test-bot@example.com", Type: user_model.UserTypeBot, IsActive: true}
	require.NoError(t, user_model.AdminCreateUser(t.Context(), bot, &user_model.Meta{}))
	require.NoError(t, db.Insert(t.Context(), &auth_model.Source{
		Type:     mockBotSourceType,
		Name:     "mock-bot-source",
		IsActive: true,
		Cfg:      &mockBotSource{},
	}))

	_, _, err := UserSignIn(t.Context(), "test-bot", "")
	assert.ErrorAs(t, err, &user_model.ErrUserNotExist{})
}

func TestUserSignIn_LDAPNameConflict(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	source := &auth_model.Source{Type: auth_model.LDAP, Name: "ldap", IsActive: true, Cfg: &ldap.Source{AttributeSSHPublicKey: "sshPublicKey"}}
	require.NoError(t, db.Insert(t.Context(), source))
	defer test.MockVariableValue(&ldap.MockedSearchEntry, func(*ldap.Source, string, string, bool) *ldap.SearchResult {
		return &ldap.SearchResult{Username: "user1", SSHPublicKey: []string{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEYv1rUQ6Sx6XQNM5o8URz8xvuXaV9bGXfj+OMkh8T0X"}}
	})()

	_, _, err := UserSignIn(t.Context(), "unknown@example.com", "")
	assert.ErrorAs(t, err, &user_model.ErrEmailAddressNotExist{})
	unittest.AssertNotExistsBean(t, &asymkey_model.PublicKey{LoginSourceID: source.ID})

	require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 1, LoginSource: source.ID}, "login_source"))
	_, _, err = UserSignIn(t.Context(), "unknown@example.com", "")
	require.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t, &asymkey_model.PublicKey{OwnerID: 1, LoginSourceID: source.ID})
}

func TestSkipTwoFactorForPasswordSignIn(t *testing.T) {
	assert.True(t, SkipTwoFactorForPasswordSignIn(&auth_model.Source{Type: auth_model.LDAP, TwoFactorPolicy: "skip"}))
	assert.False(t, SkipTwoFactorForPasswordSignIn(&auth_model.Source{Type: auth_model.LDAP}))
	assert.False(t, SkipTwoFactorForPasswordSignIn(&auth_model.Source{Type: auth_model.OAuth2, TwoFactorPolicy: "skip"}))
}
