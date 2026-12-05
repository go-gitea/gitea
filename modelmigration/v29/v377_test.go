// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"
	"gitea.dev/modelmigration/v1_14"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddOAuth2DeviceFlowSupport(t *testing.T) {
	type oauth2Application struct {
		ID       int64  `xorm:"pk autoincr"`
		UID      int64  `xorm:"INDEX"`
		ClientID string `xorm:"unique"`
	}

	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(oauth2Application), new(v1_14.OAuth2Grant))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert(&oauth2Application{UID: 1, ClientID: "client"}, &v1_14.OAuth2Grant{UserID: 1, ApplicationID: 1, Scope: "openid"})
	require.NoError(t, err)

	require.NoError(t, AddOAuth2DeviceFlowSupport(t.Context(), x))

	var enabled []bool
	require.NoError(t, x.Table("oauth2_application").Where("id = ?", 1).Cols("enable_device_flow").Find(&enabled))
	assert.Equal(t, []bool{false}, enabled)
	_, err = x.Insert(&oauth2Application{UID: 2, ClientID: "client"})
	require.Error(t, err, "client_id must stay unique")

	var hashes []string
	require.NoError(t, x.Table("oauth2_grant").Where("id = ?", 1).Cols("device_code_hash").Find(&hashes))
	assert.Equal(t, []string{""}, hashes)
	_, err = x.Insert(&oauth2Grant{UserID: 1, ApplicationID: 1, DeviceCodeHash: "h"})
	require.NoError(t, err)
	_, err = x.Insert(&oauth2Grant{UserID: 1, ApplicationID: 1})
	require.Error(t, err, "a user still has one browser grant per application")

	_, err = x.Insert(&oauth2DeviceAuthorization{ApplicationID: 1, DeviceCodeHash: "h", UserCode: "ABCDEFGH", Status: "pending"})
	require.NoError(t, err)
}
