// Copyright 2016 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth_test

import (
	"testing"
	"time"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/base"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
)

func TestAccessTokenLifecycle(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	t.Run("GetAccessTokenBySHA", func(t *testing.T) {
		const legacyToken = "d2c6c1ba3890b309189a8e618c72a162e4efbf36"
		token, err := auth_model.GetAccessTokenBySHA(t.Context(), legacyToken)
		assert.NoError(t, err)
		assert.Equal(t, int64(1), token.UID)
		assert.Equal(t, "Token A", token.Name)
		assert.Equal(t, "e4efbf36", token.TokenLastEight)
		upgraded := unittest.AssertExistsAndLoadBean(t, &auth_model.AccessToken{ID: 1})
		assert.Equal(t, base.EncodeSha256(legacyToken), upgraded.TokenHash)
		assert.Empty(t, upgraded.TokenSalt)

		_, err = auth_model.GetAccessTokenBySHA(t.Context(), "notahash")
		assert.Error(t, err)
		assert.ErrorIs(t, err, util.ErrNotExist)

		_, err = auth_model.GetAccessTokenBySHA(t.Context(), "")
		assert.Error(t, err)
		assert.ErrorIs(t, err, util.ErrNotExist)
	})

	t.Run("ListAccessTokens", func(t *testing.T) {
		tokens, err := db.Find[auth_model.AccessToken](t.Context(), auth_model.ListAccessTokensOptions{UserID: 1})
		assert.NoError(t, err)
		if assert.Len(t, tokens, 2) {
			assert.Equal(t, int64(1), tokens[0].UID)
			assert.Equal(t, int64(1), tokens[1].UID)
			assert.Contains(t, []string{tokens[0].Name, tokens[1].Name}, "Token A")
			assert.Contains(t, []string{tokens[0].Name, tokens[1].Name}, "Token B")
		}

		tokens, err = db.Find[auth_model.AccessToken](t.Context(), auth_model.ListAccessTokensOptions{UserID: 2})
		assert.NoError(t, err)
		if assert.Len(t, tokens, 1) {
			assert.Equal(t, int64(2), tokens[0].UID)
			assert.Equal(t, "Token A", tokens[0].Name)
		}

		tokens, err = db.Find[auth_model.AccessToken](t.Context(), auth_model.ListAccessTokensOptions{UserID: 100})
		assert.NoError(t, err)
		assert.Empty(t, tokens)
	})

	t.Run("NewAccessToken", func(t *testing.T) {
		token := &auth_model.AccessToken{
			UID:  3,
			Name: "Token C",
		}
		assert.NoError(t, auth_model.NewAccessToken(t.Context(), token))
		unittest.AssertExistsAndLoadBean(t, token)

		invalidToken := &auth_model.AccessToken{
			ID:   token.ID, // duplicate
			UID:  2,
			Name: "Token F",
		}
		assert.Error(t, auth_model.NewAccessToken(t.Context(), invalidToken))
	})

	t.Run("AccessTokenByNameExists", func(t *testing.T) {
		name := "Token Gitea"

		token := &auth_model.AccessToken{
			UID:  3,
			Name: name,
		}

		// Check to make sure it doesn't exists already
		exist, err := auth_model.AccessTokenByNameExists(t.Context(), token)
		assert.NoError(t, err)
		assert.False(t, exist)

		// Save it to the database
		assert.NoError(t, auth_model.NewAccessToken(t.Context(), token))
		unittest.AssertExistsAndLoadBean(t, token)

		// This token must be found by name in the DB now
		exist, err = auth_model.AccessTokenByNameExists(t.Context(), token)
		assert.NoError(t, err)
		assert.True(t, exist)

		user4Token := &auth_model.AccessToken{
			UID:  4,
			Name: name,
		}

		// Name matches but different user ID, this shouldn't exists in the
		// database
		exist, err = auth_model.AccessTokenByNameExists(t.Context(), user4Token)
		assert.NoError(t, err)
		assert.False(t, exist)
	})

	t.Run("RegenerateAccessToken", func(t *testing.T) {
		const oldToken = "d2c6c1ba3890b309189a8e618c72a162e4efbf36"

		before, err := auth_model.GetAccessTokenBySHA(t.Context(), oldToken)
		assert.NoError(t, err)
		assert.Equal(t, "Token A", before.Name)

		regenerated, err := auth_model.RegenerateAccessToken(t.Context(), before.ID, before.UID, 0)
		assert.NoError(t, err)
		assert.Equal(t, before.ID, regenerated.ID)
		assert.Equal(t, before.Name, regenerated.Name)
		assert.Equal(t, before.Scope, regenerated.Scope)
		assert.NotEqual(t, before.TokenHash, regenerated.TokenHash)
		assert.NotEmpty(t, regenerated.Token)

		_, err = auth_model.GetAccessTokenBySHA(t.Context(), oldToken)
		assert.Error(t, err)
		assert.ErrorIs(t, err, util.ErrNotExist)

		// the new token value must authenticate
		found, err := auth_model.GetAccessTokenBySHA(t.Context(), regenerated.Token)
		assert.NoError(t, err)
		assert.Equal(t, before.ID, found.ID)
		assert.Equal(t, before.UpdatedUnix, found.UpdatedUnix)

		// wrong owner
		_, err = auth_model.RegenerateAccessToken(t.Context(), before.ID, before.UID+1, 0)
		assert.Error(t, err)
		assert.ErrorIs(t, err, util.ErrNotExist)

		// nonexistent token
		_, err = auth_model.RegenerateAccessToken(t.Context(), 100, 100, 0)
		assert.Error(t, err)
		assert.ErrorIs(t, err, util.ErrNotExist)
	})

	t.Run("DeleteAccessTokenByID", func(t *testing.T) {
		token, err := auth_model.GetAccessTokenBySHA(t.Context(), "4c6f36e6cf498e2a448662f915d932c09c5a146c")
		assert.NoError(t, err)
		assert.Equal(t, int64(1), token.UID)

		assert.NoError(t, auth_model.DeleteAccessTokenByID(t.Context(), token.ID, 1))
		unittest.AssertNotExistsBean(t, token)

		err = auth_model.DeleteAccessTokenByID(t.Context(), 100, 100)
		assert.Error(t, err)
		assert.ErrorIs(t, err, util.ErrNotExist)
	})
}

func TestAccessTokenExpiry(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	defer timeutil.MockSet(time.Unix(1000000, 0))()
	now := timeutil.TimeStampNow()

	token := &auth_model.AccessToken{UID: 2, Name: "expiring", ExpiresUnix: now + 1}
	assert.NoError(t, auth_model.NewAccessToken(t.Context(), token))
	_, err := auth_model.GetAccessTokenBySHA(t.Context(), token.Token)
	assert.NoError(t, err)

	timeutil.MockSet(time.Unix(1000001, 0))
	_, err = auth_model.GetAccessTokenBySHA(t.Context(), token.Token)
	assert.ErrorIs(t, err, util.ErrNotExist)

	for _, expiresUnix := range []timeutil.TimeStamp{now + 100, 0} {
		regenerated, err := auth_model.RegenerateAccessToken(t.Context(), token.ID, token.UID, expiresUnix)
		assert.NoError(t, err)
		found, err := auth_model.GetAccessTokenBySHA(t.Context(), regenerated.Token)
		assert.NoError(t, err)
		assert.Equal(t, expiresUnix, found.ExpiresUnix)
	}
}

func TestTouchAccessToken(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	defer timeutil.MockSet(time.Unix(1000000, 0))()
	now := timeutil.TimeStampNow()
	touch := func(created, updated, loadedUpdated timeutil.TimeStamp) timeutil.TimeStamp {
		_, err := db.Exec(t.Context(), "UPDATE access_token SET created_unix = ?, updated_unix = ? WHERE id = 1", created, updated)
		assert.NoError(t, err)
		token := &auth_model.AccessToken{ID: 1, Name: "Token Z", CreatedUnix: created, UpdatedUnix: loadedUpdated}
		assert.NoError(t, auth_model.TouchAccessToken(t.Context(), token))
		return unittest.AssertExistsAndLoadBean(t, &auth_model.AccessToken{ID: 1, Name: "Token A"}).UpdatedUnix
	}
	assert.Equal(t, now, touch(now-7200, now-3600, now-3600))
	assert.Equal(t, now-1, touch(now-7200, now-1, now-1))
	assert.Equal(t, now+1, touch(now, now, now))
	assert.Equal(t, now+5, touch(now-7200, now+5, now-3600))
}
