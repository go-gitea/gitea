// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package updatechecker

import (
	"testing"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/system"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m, &unittest.TestOptions{FixtureFiles: []string{ /* load nothing */ }})
}

func TestGetNeedEmailNotification(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.AppVer, "1.25.0")()
	defer test.MockVariableValue(&system.AppState, system.StateStore(&system.DBStore{}))()

	// no remote version is known yet
	need, _, _ := GetNeedEmailNotification(t.Context())
	assert.False(t, need)

	// the remote version is not newer
	require.NoError(t, UpdateRemoteVersion(t.Context(), "1.25.0"))
	need, _, _ = GetNeedEmailNotification(t.Context())
	assert.False(t, need)

	// a newer version is announced once
	require.NoError(t, UpdateRemoteVersion(t.Context(), "1.26.0"))
	need, currentVersion, newVersion := GetNeedEmailNotification(t.Context())
	assert.True(t, need)
	assert.Equal(t, "1.25.0", currentVersion)
	assert.Equal(t, "1.26.0", newVersion)

	require.NoError(t, UpdateLastEmailedVersion(t.Context(), "1.26.0"))
	need, _, _ = GetNeedEmailNotification(t.Context())
	assert.False(t, need)

	// and the next one is announced again
	require.NoError(t, UpdateRemoteVersion(t.Context(), "1.26.1"))
	need, _, newVersion = GetNeedEmailNotification(t.Context())
	assert.True(t, need)
	assert.Equal(t, "1.26.1", newVersion)
}
