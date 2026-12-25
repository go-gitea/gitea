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

	// a version which was already announced, or an older one, is not announced again
	require.NoError(t, UpdateLastEmailedVersion(t.Context(), "1.26.1"))
	for _, remoteVersion := range []string{"1.26.1", "v1.26.1", "1.26.0", "1.26.1-rc1"} {
		require.NoError(t, UpdateRemoteVersion(t.Context(), remoteVersion))
		need, _, _ = GetNeedEmailNotification(t.Context())
		assert.False(t, need, "remote version %s", remoteVersion)
	}

	// the "v" prefix is dropped, and release candidates are announced
	for remoteVersion, expected := range map[string]string{"v1.27.0-rc1": "1.27.0-rc1", "1.27.0": "1.27.0"} {
		require.NoError(t, UpdateRemoteVersion(t.Context(), remoteVersion))
		need, _, newVersion = GetNeedEmailNotification(t.Context())
		assert.True(t, need, "remote version %s", remoteVersion)
		assert.Equal(t, expected, newVersion)
	}

	// the remote version ends up in emails, so only plain versions are accepted
	for _, remoteVersion := range []string{
		"9.0.0-urgent-fix.get-it-at.evil.example.com",
		"9.0.0+evil.example.com",
		"9.0.0-dev",
		"9.0",
		"9.0.0.1",
		"9.0.0-rc1234",
		"9.123456.0",
	} {
		require.NoError(t, UpdateRemoteVersion(t.Context(), remoteVersion))
		need, _, _ = GetNeedEmailNotification(t.Context())
		assert.False(t, need, "remote version %s", remoteVersion)
	}
}
