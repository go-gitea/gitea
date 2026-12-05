// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth_test

import (
	"slices"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOAuth2DeviceApplications(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	require.NoError(t, db.Insert(ctx, &auth_model.OAuth2Application{ClientID: "a4792ccc-144e-407e-86c9-5e7d8d9c3269"}))
	require.NoError(t, auth_model.Init(ctx))
	enabled := map[string]bool{"git-credential-oauth": true, "git-credential-manager": true, "gitea-cli": true}
	for clientID, builtin := range auth_model.BuiltinApplications() {
		app, err := auth_model.GetOAuth2ApplicationByClientID(ctx, clientID)
		require.NoError(t, err)
		assert.False(t, app.ConfidentialClient, builtin.ConfigName)
		assert.Equal(t, enabled[builtin.ConfigName], app.EnableDeviceFlow, builtin.ConfigName)
	}

	app, err := auth_model.CreateOAuth2Application(ctx, auth_model.CreateOAuth2ApplicationOptions{ConfidentialClient: true, EnableDeviceFlow: true})
	require.NoError(t, err)
	assert.False(t, app.EnableDeviceFlow)
	_, err = auth_model.UpdateOAuth2Application(ctx, auth_model.UpdateOAuth2ApplicationOptions{ID: app.ID, EnableDeviceFlow: true})
	require.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{ID: app.ID, EnableDeviceFlow: true})
}

func TestOAuth2DeviceAuthorization(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	app := &auth_model.OAuth2Application{ID: 1}
	create := func(t *testing.T, scope, requesterIP string) (*auth_model.OAuth2DeviceAuthorization, string) {
		t.Helper()
		device, code, err := auth_model.CreateOAuth2DeviceAuthorization(ctx, app, scope, requesterIP)
		require.NoError(t, err)
		return device, code
	}

	t.Run("UserCode", func(t *testing.T) {
		device, _ := create(t, "", "")
		require.Regexp(t, "^[ABCDEFGHJKMNPQRSTUVWXYZ23456789]{8}$", device.UserCode)
		assert.Equal(t, device.UserCode[:4]+"-"+device.UserCode[4:], device.FormattedUserCode())
	})

	t.Run("PendingLimit", func(t *testing.T) {
		for range 100 {
			create(t, "", "192.0.2.1")
		}
		_, _, err := auth_model.CreateOAuth2DeviceAuthorization(ctx, app, "", "192.0.2.1")
		assert.ErrorIs(t, err, auth_model.ErrOAuth2DeviceAuthorizationLimitReached)
		create(t, "", "192.0.2.2")
	})

	t.Run("Denied", func(t *testing.T) {
		device, _ := create(t, "", "")
		ok, err := device.MarkDenied(ctx, 1)
		require.NoError(t, err)
		require.True(t, ok)
		ok, err = device.MarkApproved(ctx, 1)
		require.NoError(t, err)
		assert.False(t, ok)
		unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2DeviceAuthorization{ID: device.ID, Status: auth_model.OAuth2DeviceAuthorizationDenied})
	})

	t.Run("DeviceGrants", func(t *testing.T) {
		consume := func(scope string) (*auth_model.OAuth2DeviceAuthorization, *auth_model.OAuth2Grant) {
			t.Helper()
			device, _ := create(t, scope, "")
			ok, err := device.MarkApproved(ctx, 1)
			require.NoError(t, err)
			require.True(t, ok)
			grant, err := device.Consume(ctx)
			require.NoError(t, err)
			require.NotNil(t, grant)
			return device, grant
		}
		first, firstGrant := consume("openid")
		_, secondGrant := consume("read:repository")
		assert.Equal(t, first.DeviceCodeHash, firstGrant.DeviceCodeHash)
		assert.Equal(t, "read:repository", secondGrant.Scope)
		unittest.AssertNotExistsBean(t, &auth_model.OAuth2DeviceAuthorization{ID: first.ID})
		retry, err := first.Consume(ctx)
		require.NoError(t, err)
		assert.Nil(t, retry)

		grants, err := auth_model.GetOAuth2GrantsByUserID(ctx, 1)
		require.NoError(t, err)
		assert.True(t, slices.ContainsFunc(grants, func(grant *auth_model.OAuth2Grant) bool {
			return grant.ID == firstGrant.ID && grant.DeviceCodeHash == first.DeviceCodeHash
		}))

		require.NoError(t, auth_model.RevokeOAuth2Grant(ctx, firstGrant.ID, 1))
		unittest.AssertNotExistsBean(t, &auth_model.OAuth2Grant{ID: firstGrant.ID})
		unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Grant{ID: secondGrant.ID})
		browserGrant, err := app.GetGrantByUserID(ctx, 1)
		require.NoError(t, err)
		require.NotNil(t, browserGrant)
		assert.EqualValues(t, 1, browserGrant.ID)
		assert.Equal(t, "openid profile", browserGrant.Scope)
	})

	t.Run("Cleanup", func(t *testing.T) {
		expire := func(secondsAgo int64) *auth_model.OAuth2DeviceAuthorization {
			t.Helper()
			defer test.MockVariableValue(&setting.OAuth2.DeviceFlowExpirationTime, -secondsAgo)()
			device, _ := create(t, "", "")
			return device
		}
		justExpired := expire(1)
		longExpired := expire(301)
		live, code := create(t, "", "")

		unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2DeviceAuthorization{ID: justExpired.ID})
		unittest.AssertNotExistsBean(t, &auth_model.OAuth2DeviceAuthorization{ID: longExpired.ID})
		found, err := auth_model.GetOAuth2DeviceAuthorizationByDeviceCode(ctx, " "+code+"\n")
		require.NoError(t, err)
		assert.Equal(t, live.ID, found.ID)
	})
}
