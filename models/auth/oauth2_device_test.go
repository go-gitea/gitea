// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth_test

import (
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuiltinOAuth2ApplicationsArePublic(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	assert.NoError(t, auth_model.Init(t.Context()))

	for clientID := range auth_model.BuiltinApplications() {
		app, err := auth_model.GetOAuth2ApplicationByClientID(t.Context(), clientID)
		assert.NoError(t, err)
		if assert.NotNil(t, app) {
			assert.False(t, app.ConfidentialClient)
		}
	}
}

func TestBuiltinOAuth2ApplicationsDeviceFlowFollowsCode(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	assert.NoError(t, auth_model.Init(t.Context()))

	// an upgraded instance already has the apps registered, Init must still bring the switch in line
	_, err := db.GetEngine(t.Context()).Where("1=1").Cols("enable_device_flow").Update(&auth_model.OAuth2Application{EnableDeviceFlow: false})
	require.NoError(t, err)
	require.NoError(t, auth_model.Init(t.Context()))

	for clientID, builtin := range auth_model.BuiltinApplications() {
		app, err := auth_model.GetOAuth2ApplicationByClientID(t.Context(), clientID)
		require.NoError(t, err)
		assert.Equal(t, builtin.EnableDeviceFlow, app.EnableDeviceFlow, builtin.ConfigName)
	}
	gitCredentialOAuth, err := auth_model.GetOAuth2ApplicationByClientID(t.Context(), "a4792ccc-144e-407e-86c9-5e7d8d9c3269")
	require.NoError(t, err)
	assert.True(t, gitCredentialOAuth.EnableDeviceFlow)
}

func TestOAuth2ApplicationDeviceFlowNeedsPublicClient(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	app, err := auth_model.CreateOAuth2Application(t.Context(), auth_model.CreateOAuth2ApplicationOptions{
		Name: "confidential", UserID: 1, ConfidentialClient: true, EnableDeviceFlow: true,
	})
	require.NoError(t, err)
	assert.False(t, app.EnableDeviceFlow)

	app, err = auth_model.UpdateOAuth2Application(t.Context(), auth_model.UpdateOAuth2ApplicationOptions{
		ID: app.ID, Name: "public", UserID: 1, EnableDeviceFlow: true,
	})
	require.NoError(t, err)
	assert.True(t, app.EnableDeviceFlow)
	unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{ID: app.ID, EnableDeviceFlow: true})
}

func TestCreateOAuth2DeviceAuthorizationUserCodeIsHumanFriendly(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	app := unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{ID: 1})
	deviceAuthorization, _, err := auth_model.CreateOAuth2DeviceAuthorization(t.Context(), app, "", "192.0.2.1")
	assert.NoError(t, err)
	if assert.NotNil(t, deviceAuthorization) {
		assert.Len(t, deviceAuthorization.UserCode, 8)
		assert.Len(t, deviceAuthorization.FormattedUserCode(), 9)
		assert.NotContains(t, deviceAuthorization.UserCode, "I")
		assert.NotContains(t, deviceAuthorization.UserCode, "L")
		assert.NotContains(t, deviceAuthorization.UserCode, "O")
		for _, ch := range deviceAuthorization.UserCode {
			assert.True(t, strings.ContainsRune("ABCDEFGHJKMNPQRSTUVWXYZ23456789", ch))
		}
	}
}

func TestCreateOAuth2DeviceAuthorizationCapsPendingPerRequester(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&auth_model.OAuth2DeviceAuthorizationMaxPendingPerRequester, 2)()

	app := unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{ID: 1})
	for range 2 {
		_, _, err := auth_model.CreateOAuth2DeviceAuthorization(t.Context(), app, "", "192.0.2.1")
		require.NoError(t, err)
	}

	_, _, err := auth_model.CreateOAuth2DeviceAuthorization(t.Context(), app, "", "192.0.2.1")
	assert.ErrorIs(t, err, auth_model.ErrOAuth2DeviceAuthorizationLimitReached)

	// a flooding caller must not lock the client's other users out
	_, _, err = auth_model.CreateOAuth2DeviceAuthorization(t.Context(), app, "", "192.0.2.2")
	assert.NoError(t, err)
}

func TestOAuth2DeviceAuthorizationStateTransitions(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	app := unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{ID: 1})

	t.Run("DeniedAuthorizationCannotBeApproved", func(t *testing.T) {
		deviceAuthorization, _, err := auth_model.CreateOAuth2DeviceAuthorization(t.Context(), app, "", "192.0.2.1")
		assert.NoError(t, err)
		if !assert.NotNil(t, deviceAuthorization) {
			return
		}

		ok, err := deviceAuthorization.MarkDenied(t.Context(), 1)
		assert.NoError(t, err)
		assert.True(t, ok)
		ok, err = deviceAuthorization.MarkApproved(t.Context(), 1)
		assert.NoError(t, err)
		assert.False(t, ok)

		reloaded, err := auth_model.GetOAuth2DeviceAuthorizationByID(t.Context(), deviceAuthorization.ID)
		assert.NoError(t, err)
		if assert.NotNil(t, reloaded) {
			assert.Equal(t, auth_model.OAuth2DeviceAuthorizationDenied, reloaded.Status)
		}
	})

	t.Run("ConsumedAuthorizationCannotBeConsumedTwice", func(t *testing.T) {
		deviceAuthorization, _, err := auth_model.CreateOAuth2DeviceAuthorization(t.Context(), app, "", "192.0.2.1")
		assert.NoError(t, err)
		if !assert.NotNil(t, deviceAuthorization) {
			return
		}

		ok, err := deviceAuthorization.MarkApproved(t.Context(), 1)
		assert.NoError(t, err)
		assert.True(t, ok)
		grant, err := deviceAuthorization.Consume(t.Context())
		assert.NoError(t, err)
		assert.NotNil(t, grant)
		grant, err = deviceAuthorization.Consume(t.Context())
		assert.NoError(t, err)
		assert.Nil(t, grant)

		reloaded, err := auth_model.GetOAuth2DeviceAuthorizationByID(t.Context(), deviceAuthorization.ID)
		assert.NoError(t, err)
		if assert.NotNil(t, reloaded) {
			assert.Equal(t, auth_model.OAuth2DeviceAuthorizationConsumed, reloaded.Status)
		}
	})

	t.Run("EachDeviceGetsItsOwnGrant", func(t *testing.T) {
		consume := func(scope string) (*auth_model.OAuth2DeviceAuthorization, *auth_model.OAuth2Grant) {
			deviceAuthorization, _, err := auth_model.CreateOAuth2DeviceAuthorization(t.Context(), app, scope, "192.0.2.9")
			require.NoError(t, err)
			ok, err := deviceAuthorization.MarkApproved(t.Context(), 1)
			require.NoError(t, err)
			require.True(t, ok)
			grant, err := deviceAuthorization.Consume(t.Context())
			require.NoError(t, err)
			require.NotNil(t, grant)
			return deviceAuthorization, grant
		}
		first, firstGrant := consume("openid")
		_, secondGrant := consume("read:repository")

		// user 1 already has a browser grant for app 1 in the fixtures, and it stays as it is
		browserGrant, err := app.GetGrantByUserID(t.Context(), 1)
		require.NoError(t, err)
		assert.Equal(t, int64(1), browserGrant.ID)
		assert.Equal(t, "openid profile", browserGrant.Scope)
		assert.NotEqual(t, firstGrant.ID, secondGrant.ID)
		assert.Equal(t, first.ID, firstGrant.DeviceAuthorizationID)
		assert.Equal(t, "read:repository", secondGrant.Scope)

		grants, err := auth_model.GetOAuth2GrantsByUserID(t.Context(), 1)
		require.NoError(t, err)
		var listed *auth_model.OAuth2Grant
		for _, grant := range grants {
			if grant.ID == firstGrant.ID {
				listed = grant
			}
		}
		require.NotNil(t, listed)
		require.NotNil(t, listed.DeviceAuthorization)
		assert.Equal(t, "192.0.2.9", listed.DeviceAuthorization.RequesterIP)

		// revoking one device leaves the browser grant and the other device alone
		require.NoError(t, auth_model.RevokeOAuth2Grant(t.Context(), firstGrant.ID, 1))
		unittest.AssertNotExistsBean(t, &auth_model.OAuth2Grant{ID: firstGrant.ID})
		unittest.AssertNotExistsBean(t, &auth_model.OAuth2DeviceAuthorization{ID: first.ID})
		unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Grant{ID: secondGrant.ID})
		unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Grant{ID: 1})
	})
}

func TestDeleteExpiredOAuth2DeviceAuthorizations(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	app := unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{ID: 2})

	create := func() *auth_model.OAuth2DeviceAuthorization {
		deviceAuthorization, _, err := auth_model.CreateOAuth2DeviceAuthorization(t.Context(), app, "", "192.0.2.1")
		require.NoError(t, err)
		return deviceAuthorization
	}
	expire := func(d *auth_model.OAuth2DeviceAuthorization) {
		d.ExpiresAtUnix = timeutil.TimeStampNow() - 1
		_, err := db.GetEngine(t.Context()).ID(d.ID).Cols("expires_at_unix").Update(d)
		require.NoError(t, err)
	}

	live := create()
	expiredPending := create()
	expire(expiredPending)
	expiredDenied := create()
	_, err := expiredDenied.MarkDenied(t.Context(), 2)
	require.NoError(t, err)
	expire(expiredDenied)

	consumedWithGrant := create()
	_, err = consumedWithGrant.MarkApproved(t.Context(), 2)
	require.NoError(t, err)
	_, err = consumedWithGrant.Consume(t.Context())
	require.NoError(t, err)
	expire(consumedWithGrant)

	consumedOrphan := create()
	_, err = consumedOrphan.MarkApproved(t.Context(), 2)
	require.NoError(t, err)
	orphanGrant, err := consumedOrphan.Consume(t.Context())
	require.NoError(t, err)
	_, err = db.GetEngine(t.Context()).ID(orphanGrant.ID).Delete(new(auth_model.OAuth2Grant))
	require.NoError(t, err)

	deleted, err := auth_model.DeleteExpiredOAuth2DeviceAuthorizations(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 3, deleted)

	unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2DeviceAuthorization{ID: live.ID})
	unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2DeviceAuthorization{ID: consumedWithGrant.ID})
	unittest.AssertNotExistsBean(t, &auth_model.OAuth2DeviceAuthorization{ID: expiredPending.ID})
	unittest.AssertNotExistsBean(t, &auth_model.OAuth2DeviceAuthorization{ID: expiredDenied.ID})
	unittest.AssertNotExistsBean(t, &auth_model.OAuth2DeviceAuthorization{ID: consumedOrphan.ID})
}
