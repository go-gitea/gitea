// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package ssh

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modules/consts"
	"gitea.dev/modules/generate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"
)

func TestGenKeyPair(t *testing.T) {
	testCases := []struct {
		keyType      generate.SSHKeyType
		expectedType any
	}{
		{
			keyType:      generate.SSHKeyRSA,
			expectedType: &rsa.PrivateKey{},
		},
		{
			keyType:      generate.SSHKeyED25519,
			expectedType: &ed25519.PrivateKey{},
		},
		{
			keyType:      generate.SSHKeyECDSA,
			expectedType: &ecdsa.PrivateKey{},
		},
		{
			keyType:      generate.SSHKeyMLDSA44Ed25519,
			expectedType: &gossh.CompositePrivateKey{},
		},
	}
	tmpDir := t.TempDir()
	for _, tc := range testCases {
		name := "gitea." + string(tc.keyType)
		fn := filepath.Join(tmpDir, name)
		t.Run("Generate "+name, func(t *testing.T) {
			require.NoError(t, GenKeyPair(fn, tc.keyType, 0))

			bytes, err := os.ReadFile(fn)
			require.NoError(t, err)

			privateKey, err := gossh.ParseRawPrivateKey(bytes)
			require.NoError(t, err)
			assert.IsType(t, tc.expectedType, privateKey)

			// the built-in server loads host keys with ParsePrivateKey
			signer, err := gossh.ParsePrivateKey(bytes)
			require.NoError(t, err)
			pubBytes, err := os.ReadFile(fn + ".pub")
			require.NoError(t, err)
			assert.Equal(t, string(gossh.MarshalAuthorizedKey(signer.PublicKey())), string(pubBytes))
		})
	}
	t.Run("Generate unknown key type", func(t *testing.T) {
		err := GenKeyPair(t.TempDir()+"gitea.badkey", "badkey", 0)
		require.Error(t, err)
	})
}

func TestInitKeys(t *testing.T) {
	tempDir := filepath.Join(t.TempDir(), "ssh")

	keyTypes := []string{"rsa", "ecdsa", "ed25519", "mldsa44-ed25519"}
	for _, keyType := range keyTypes {
		privKeyPath := filepath.Join(tempDir, "gitea."+keyType)
		pubKeyPath := filepath.Join(tempDir, "gitea."+keyType+".pub")
		assert.NoFileExists(t, privKeyPath)
		assert.NoFileExists(t, pubKeyPath)
	}

	// Test basic creation
	keyFiles, err := InitDefaultHostKeys(tempDir)
	require.NoError(t, err)
	assert.Len(t, keyFiles, len(keyTypes))
	if !consts.IsWindows {
		info, err := os.Stat(tempDir)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	}

	// Record file contents so regeneration can be detected
	content := map[string][]byte{}
	for _, keyType := range keyTypes {
		privKeyPath := filepath.Join(tempDir, "gitea."+keyType)
		pubKeyPath := filepath.Join(tempDir, "gitea."+keyType+".pub")
		data, err := os.ReadFile(privKeyPath)
		require.NoError(t, err)
		content[privKeyPath] = data

		data, err = os.ReadFile(pubKeyPath)
		require.NoError(t, err)
		content[pubKeyPath] = data
	}

	// Test recreation on missing private key and noop for missing pub key
	require.NoError(t, os.Remove(filepath.Join(tempDir, "gitea.ecdsa.pub")))
	require.NoError(t, os.Remove(filepath.Join(tempDir, "gitea.ed25519")))

	keyFiles, err = InitDefaultHostKeys(tempDir)
	require.NoError(t, err)
	assert.Len(t, keyFiles, len(keyTypes))

	for _, keyType := range keyTypes {
		privKeyPath := filepath.Join(tempDir, "gitea."+keyType)
		pubKeyPath := filepath.Join(tempDir, "gitea."+keyType+".pub")

		dataPriv, err := os.ReadFile(privKeyPath)
		require.NoError(t, err)

		switch keyType {
		case "rsa", "mldsa44-ed25519":
			// No modification to existing keys
			dataPub, err := os.ReadFile(pubKeyPath)
			require.NoError(t, err)
			assert.Equal(t, content[privKeyPath], dataPriv)
			assert.Equal(t, content[pubKeyPath], dataPub)
		case "ecdsa":
			// ECDSA public key should be missing, private unchanged
			assert.Equal(t, content[privKeyPath], dataPriv)
			assert.NoFileExists(t, pubKeyPath)
		case "ed25519":
			// ed25519 private key was removed, so both keys regenerated
			dataPub, err := os.ReadFile(pubKeyPath)
			require.NoError(t, err)
			assert.NotEqual(t, content[privKeyPath], dataPriv)
			assert.NotEqual(t, content[pubKeyPath], dataPub)
		}
	}
}

func TestInitHostKeyFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ssh")
	keyPath := func(name string) string { return filepath.Join(dir, name) }
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, GenKeyPair(keyPath("gitea.rsa"), generate.SSHKeyRSA, 0))
	rsaKey, err := os.ReadFile(keyPath("gitea.rsa"))
	require.NoError(t, err)

	// an upgraded instance gets missing gitea.{KeyType} keys, other missing keys are skipped
	keyFiles, err := initHostKeyFiles([]string{keyPath("gitea.rsa"), keyPath("gitea.mldsa44-ed25519"), keyPath("gogs.rsa"), keyPath("gitea.unknown")})
	require.NoError(t, err)
	assert.Equal(t, []string{keyPath("gitea.rsa"), keyPath("gitea.mldsa44-ed25519")}, keyFiles)
	data, err := os.ReadFile(keyPath("gitea.rsa"))
	require.NoError(t, err)
	assert.Equal(t, rsaKey, data)
	assert.FileExists(t, keyPath("gitea.mldsa44-ed25519.pub"))
	assert.NoFileExists(t, keyPath("gogs.rsa"))

	// a key created meanwhile by another instance sharing the directory is kept
	require.NoError(t, initHostKey(keyPath("gitea.rsa"), generate.SSHKeyRSA))
	data, err = os.ReadFile(keyPath("gitea.rsa"))
	require.NoError(t, err)
	assert.Equal(t, rsaKey, data)

	// without any usable configured key, all default keys are generated next to the first one
	otherDir := filepath.Join(t.TempDir(), "ssh")
	keyFiles, err = initHostKeyFiles([]string{filepath.Join(otherDir, "custom.key")})
	require.NoError(t, err)
	assert.Len(t, keyFiles, len(defaultHostKeyTypes))
}
