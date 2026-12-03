// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type oauth2ApplicationBefore376 struct {
	ID       int64  `xorm:"pk autoincr"`
	UID      int64  `xorm:"INDEX"`
	ClientID string `xorm:"unique"`
}

func (*oauth2ApplicationBefore376) TableName() string { return "oauth2_application" }

type oauth2GrantBefore376 struct {
	ID            int64 `xorm:"pk autoincr"`
	UserID        int64 `xorm:"INDEX unique(user_application)"`
	ApplicationID int64 `xorm:"INDEX unique(user_application)"`
	Counter       int64 `xorm:"NOT NULL DEFAULT 1"`
	Scope         string
}

func (*oauth2GrantBefore376) TableName() string { return "oauth2_grant" }

func TestAddOAuth2DeviceFlowSupport(t *testing.T) {
	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(oauth2ApplicationBefore376), new(oauth2GrantBefore376))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert(&oauth2ApplicationBefore376{UID: 1, ClientID: "client"}, &oauth2GrantBefore376{UserID: 1, ApplicationID: 1, Scope: "openid"})
	require.NoError(t, err)

	require.NoError(t, AddOAuth2DeviceFlowSupport(t.Context(), x))

	// the application keeps its own constraints and gets the switch, off by default
	app := new(oauth2DeviceFlowApplication)
	has, err := x.ID(1).Get(app)
	require.NoError(t, err)
	require.True(t, has)
	assert.False(t, app.EnableDeviceFlow)
	_, err = x.Insert(&oauth2ApplicationBefore376{UID: 2, ClientID: "client"})
	require.Error(t, err, "client_id must stay unique")

	// the existing grant is the browser grant, and devices of the same user and app get their own
	grant := new(oauth2DeviceFlowGrant)
	has, err = x.ID(1).Get(grant)
	require.NoError(t, err)
	require.True(t, has)
	assert.Zero(t, grant.DeviceAuthorizationID)
	_, err = x.Insert(&oauth2DeviceFlowGrant{UserID: 1, ApplicationID: 1, DeviceAuthorizationID: 7})
	require.NoError(t, err)
	_, err = x.Insert(&oauth2DeviceFlowGrant{UserID: 1, ApplicationID: 1})
	require.Error(t, err, "a user still has one browser grant per application")

	_, err = x.Insert(&oauth2DeviceFlowAuthorization{ApplicationID: 1, DeviceCodeHash: "h", UserCode: "ABCDEFGH", Status: "pending"})
	require.NoError(t, err)
}
