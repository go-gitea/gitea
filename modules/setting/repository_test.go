// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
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

func TestLoadTrustedX509(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	_, err = ParseX509Trust(append(caPEM, "-----BEGIN X509 CRL-----\n!\n-----END X509 CRL-----\n"...))
	require.ErrorContains(t, err, "malformed PEM block")
	defer test.MockVariableValue(&CustomPath, t.TempDir())()
	test.NewFileHelper(CustomPath).WriteFile(t, "ca.pem", string(caPEM))
	defer test.MockVariableValue(&Repository.Signing.TrustedX509)()

	cfg, err := NewConfigProviderFromData("[repository.signing]\nTRUSTED_X509_CA = ca.pem\n")
	require.NoError(t, err)
	loadTrustedX509From(cfg)
	require.NotNil(t, Repository.Signing.TrustedX509)
	_, err = cert.Verify(x509.VerifyOptions{Roots: Repository.Signing.TrustedX509.Roots})
	assert.NoError(t, err)

	cfg.Section("repository.signing").DeleteKey("TRUSTED_X509_CA")
	loadTrustedX509From(cfg)
	assert.Nil(t, Repository.Signing.TrustedX509)
}
