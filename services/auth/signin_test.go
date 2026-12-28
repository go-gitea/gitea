// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"strings"
	"testing"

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

func TestUserSignIn_LDAPNormalizedUsername(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	for _, name := range []string{"ldap1", "ldap2"} {
		require.NoError(t, auth_model.CreateSource(t.Context(), &auth_model.Source{Type: auth_model.LDAP, Name: name, IsActive: true, Cfg: &ldap.Source{}}))
	}
	defer test.MockVariableValue(&ldap.MockedSearchEntry, func(source *ldap.Source, name, passwd string, _ bool) *ldap.SearchResult {
		if passwd != source.AuthSource.Name { // the same username is a different person in each source
			return nil
		}
		switch strings.ToLower(name) {
		case "foo..baz", "foo..baz@example.com":
			return &ldap.SearchResult{Username: "Foo..Baz"}
		case "foo-baz@example.com":
			return &ldap.SearchResult{Username: "foo-baz"}
		case "_alias_@example.com": // found by email only
			return &ldap.SearchResult{Username: "_alias_"}
		}
		return nil
	})()

	created, _, err := UserSignIn(t.Context(), "foo..baz@example.com", "ldap1")
	require.NoError(t, err)
	assert.Equal(t, "Foo-Baz", created.Name)

	found, _, err := UserSignIn(t.Context(), "foo..baz", "ldap1")
	require.NoError(t, err)
	assert.Equal(t, created.ID, found.ID)

	_, _, err = UserSignIn(t.Context(), "foo-baz@example.com", "ldap1")
	assert.ErrorAs(t, err, &user_model.ErrEmailAddressNotExist{})

	_, _, err = UserSignIn(t.Context(), "foo..baz", "ldap2")
	assert.ErrorAs(t, err, &user_model.ErrUserNotExist{})

	_, _, err = UserSignIn(t.Context(), "_alias_@example.com", "ldap1")
	assert.ErrorAs(t, err, &user_model.ErrEmailAddressNotExist{})
	unittest.AssertNotExistsBean(t, &user_model.User{LowerName: "alias"})
}

func TestSkipTwoFactorForPasswordSignIn(t *testing.T) {
	assert.True(t, SkipTwoFactorForPasswordSignIn(&auth_model.Source{Type: auth_model.LDAP, TwoFactorPolicy: "skip"}))
	assert.False(t, SkipTwoFactorForPasswordSignIn(&auth_model.Source{Type: auth_model.LDAP}))
	assert.False(t, SkipTwoFactorForPasswordSignIn(&auth_model.Source{Type: auth_model.OAuth2, TwoFactorPolicy: "skip"}))
}
