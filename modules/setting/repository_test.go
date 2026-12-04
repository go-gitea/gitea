// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadRepositoryCreationLimits(t *testing.T) {
	defer test.MockVariableValue(&Repository.MaxCreationLimit)()
	defer test.MockVariableValue(&Repository.UserMaxCreationLimit)()
	defer test.MockVariableValue(&Repository.OrgMaxCreationLimit)()

	t.Run("ShortcutPropagatesToBoth", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData(`
[repository]
MAX_CREATION_LIMIT = 5
`)
		assert.NoError(t, err)
		loadRepositoryFrom(cfg)
		assert.Equal(t, 5, Repository.MaxCreationLimit)
		assert.Equal(t, 5, Repository.UserMaxCreationLimit)
		assert.Equal(t, 5, Repository.OrgMaxCreationLimit)
	})

	t.Run("PerTypeKeysOverrideShortcut", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData(`
[repository]
MAX_CREATION_LIMIT = 5
USER_MAX_CREATION_LIMIT = 0
ORG_MAX_CREATION_LIMIT = -1
`)
		assert.NoError(t, err)
		loadRepositoryFrom(cfg)
		assert.Equal(t, 0, Repository.UserMaxCreationLimit)
		assert.Equal(t, -1, Repository.OrgMaxCreationLimit)
	})

	t.Run("PartialOverrideOtherInheritsShortcut", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData(`
[repository]
MAX_CREATION_LIMIT = 7
ORG_MAX_CREATION_LIMIT = -1
`)
		assert.NoError(t, err)
		loadRepositoryFrom(cfg)
		assert.Equal(t, 7, Repository.UserMaxCreationLimit)
		assert.Equal(t, -1, Repository.OrgMaxCreationLimit)
	})

	t.Run("NoKeyDefaultsToNoLimit", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData(`
[repository]
`)
		assert.NoError(t, err)
		loadRepositoryFrom(cfg)
		assert.Equal(t, -1, Repository.MaxCreationLimit)
		assert.Equal(t, -1, Repository.UserMaxCreationLimit)
		assert.Equal(t, -1, Repository.OrgMaxCreationLimit)
	})
}

func TestLoadTrustedX509CAPool(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ca.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644))
	defer test.MockVariableValue(&CustomPath, dir)()

	t.Run("Empty", func(t *testing.T) {
		defer test.MockVariableValue(&Repository.Signing)()
		loadTrustedX509CAPool()
		assert.Nil(t, Repository.Signing.TrustedX509CAPool)
	})

	t.Run("AbsolutePath", func(t *testing.T) {
		defer test.MockVariableValue(&Repository.Signing)()
		Repository.Signing.TrustedX509CA = filepath.Join(dir, "ca.pem")
		loadTrustedX509CAPool()
		require.NotNil(t, Repository.Signing.TrustedX509CAPool)
		_, err := cert.Verify(x509.VerifyOptions{Roots: Repository.Signing.TrustedX509CAPool})
		assert.NoError(t, err)
	})

	t.Run("RelativePathFromConfig", func(t *testing.T) {
		defer test.MockVariableValue(&Repository.Signing)()
		cfg, err := NewConfigProviderFromData(`
[repository.signing]
TRUSTED_X509_CA = ca.pem
`)
		require.NoError(t, err)
		loadRepositoryFrom(cfg)
		loadTrustedX509CAPool()
		require.NotNil(t, Repository.Signing.TrustedX509CAPool)
		_, err = cert.Verify(x509.VerifyOptions{Roots: Repository.Signing.TrustedX509CAPool})
		assert.NoError(t, err)
	})
}
