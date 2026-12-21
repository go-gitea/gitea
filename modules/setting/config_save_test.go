// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnsureSecrets(t *testing.T) {
	defer test.MockVariableValue(&InstallLock, true)()
	defer test.MockVariableValue(&InternalToken)()
	defer test.MockVariableValue(&LFS)()
	defer test.MockVariableValue(&CfgProvider)()
	defer test.MockVariableValue(&CustomConf, filepath.Join(t.TempDir(), "app.ini"))()
	LFS.StartServer = true

	load := func() {
		cfg, err := NewConfigProviderFromFile(CustomConf)
		require.NoError(t, err)
		CfgProvider = cfg
		loadSecretsFrom(cfg)
	}
	readFile := func() string {
		content, err := os.ReadFile(CustomConf)
		require.NoError(t, err)
		return string(content)
	}

	const content = "; comment\n[server]\nDOMAIN = a ; b\n"
	require.NoError(t, os.WriteFile(CustomConf, []byte(content), 0o600))
	load()
	assert.Equal(t, content, readFile(), "only EnsureSecrets writes the file")
	assert.Empty(t, InternalToken)
	assert.Empty(t, LFS.JWTSecretBytes)

	CfgProvider.Section("server").Key("DOMAIN").SetValue("changed while loading")
	require.NoError(t, EnsureSecrets())
	saved := readFile()
	assert.True(t, strings.HasPrefix(saved, content), saved)
	for _, key := range []string{"INTERNAL_TOKEN", "JWT_SECRET", "LFS_JWT_SECRET"} {
		assert.Contains(t, saved, "\n"+key+" = ")
	}
	token, signing, lfs := InternalToken, GetGeneralTokenSigningSecret(), LFS.JWTSecretBytes
	assert.NotEmpty(t, token)
	assert.Len(t, signing, 32)
	assert.Len(t, lfs, 32)

	// existing secrets are kept
	generalSigningSecret.Store(nil)
	load()
	require.NoError(t, EnsureSecrets())
	assert.Equal(t, saved, readFile())
	assert.Equal(t, token, InternalToken)
	assert.Equal(t, signing, GetGeneralTokenSigningSecret())
	assert.Equal(t, lfs, LFS.JWTSecretBytes)

	// an invalid secret file can't be replaced
	secretFile := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(secretFile, []byte("invalid"), 0o600))
	invalid := "[oauth2]\nJWT_SECRET_URI = file:" + secretFile + "\n"
	require.NoError(t, os.WriteFile(CustomConf, []byte(invalid), 0o600))
	load()
	require.ErrorContains(t, EnsureSecrets(), "[oauth2].JWT_SECRET_URI")
	assert.Equal(t, invalid, readFile())
}
