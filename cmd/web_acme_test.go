// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"io"
	stdlog "log"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/caddyserver/certmagic"
	"github.com/letsencrypt/pebble/v2/ca"
	"github.com/letsencrypt/pebble/v2/db"
	"github.com/letsencrypt/pebble/v2/va"
	"github.com/letsencrypt/pebble/v2/wfe"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	pebbleEABKeyID  = "kid-1"
	pebbleEABMACKey = "zWNDZM6eQGHWpSRTPal5eIUYFTu7EajVIoguysqZ9wG44nMEtx3MUAsUDkMTQ12W"
	wrongEABMACKey  = "b10lLJs8l1GPIzsLP0s6pMt8O0XVGnfTaCeROxQM0BIt2XrJMDHJZBM5NuQmQJQH"
)

func startPebble(t *testing.T) string {
	t.Setenv("PEBBLE_VA_ALWAYS_VALID", "1")
	t.Setenv("PEBBLE_VA_NOSLEEP", "1")
	logger := stdlog.New(io.Discard, "", 0)
	store := db.NewMemoryStore()
	require.NoError(t, store.AddExternalAccountKeyByID(pebbleEABKeyID, pebbleEABMACKey))
	pebbleCA := ca.New(logger, store, "", "ecdsa", 0, 1, map[string]ca.Profile{"default": {}})
	pebbleVA := va.New(logger, 0, 0, false, "", store)
	pebbleWFE := wfe.New(logger, store, pebbleVA, pebbleCA, []string{"pebble.letsencrypt.org"}, false, true, 0, 0)

	srv := httptest.NewTLSServer(pebbleWFE.Handler())
	t.Cleanup(srv.Close)

	caRoot := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caRoot, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600))
	setting.AcmeCARoot = caRoot
	return srv.URL + wfe.DirectoryPath
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	addr, ok := l.Addr().(*net.TCPAddr)
	require.True(t, ok)
	return addr.Port
}

func mockACMESettings(t *testing.T) {
	t.Cleanup(test.MockVariableValue(&certmagic.DefaultACME))
	t.Cleanup(test.MockVariableValue(&certmagic.Default))
	t.Cleanup(test.MockVariableValue(&setting.AcmeURL, ""))
	t.Cleanup(test.MockVariableValue(&setting.AcmeCARoot, ""))
	t.Cleanup(test.MockVariableValue(&setting.AcmeEmail, "admin@example.com"))
	t.Cleanup(test.MockVariableValue(&setting.AcmeTOS, true))
	t.Cleanup(test.MockVariableValue(&setting.AcmeProfile, ""))
	t.Cleanup(test.MockVariableValue(&setting.AcmeEABKID, ""))
	t.Cleanup(test.MockVariableValue(&setting.AcmeEABHMAC, ""))
	t.Cleanup(test.MockVariableValue(&setting.AcmeLiveDirectory, ""))
	t.Cleanup(test.MockVariableValue(&setting.HTTPAddr, "127.0.0.1"))
}

func issue(t *testing.T, issuer *certmagic.ACMEIssuer, domain string, attempts int) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{domain}}, key)
	require.NoError(t, err)
	csr, err := x509.ParseCertificateRequest(csrDER)
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), certmagic.AttemptsCtxKey, &attempts)
	_, err = issuer.Issue(ctx, csr)
	return err
}

func newTestACMEIssuer(t *testing.T) *certmagic.ACMEIssuer {
	_, issuer := newACMEConfig(true, false, freePort(t), 0)
	return issuer
}

func TestACMEIssuerTestCA(t *testing.T) {
	mockACMESettings(t)

	issuer := newTestACMEIssuer(t)
	assert.Equal(t, certmagic.LetsEncryptProductionCA, issuer.CA)
	assert.Equal(t, certmagic.LetsEncryptStagingCA, issuer.TestCA)
	assert.Nil(t, issuer.ExternalAccount)

	setting.AcmeURL = "https://acme.example.com/directory"
	setting.AcmeEABKID, setting.AcmeEABHMAC = pebbleEABKeyID, pebbleEABMACKey
	issuer = newTestACMEIssuer(t)
	assert.Equal(t, "https://acme.example.com/directory", issuer.CA)
	assert.Empty(t, issuer.TestCA)
	require.NotNil(t, issuer.ExternalAccount)
	assert.Equal(t, pebbleEABKeyID, issuer.ExternalAccount.KeyID)
	assert.Equal(t, pebbleEABMACKey, issuer.ExternalAccount.MACKey)
}

func TestACMEExternalAccountBinding(t *testing.T) {
	mockACMESettings(t)
	setting.AcmeURL = startPebble(t)

	t.Run("NoEAB", func(t *testing.T) {
		setting.AcmeLiveDirectory = t.TempDir()
		err := issue(t, newTestACMEIssuer(t), "gitea.example.com", 0)
		assert.ErrorContains(t, err, "externalAccountRequired")
	})

	t.Run("WrongCredentials", func(t *testing.T) {
		setting.AcmeLiveDirectory = t.TempDir()
		setting.AcmeEABKID, setting.AcmeEABHMAC = pebbleEABKeyID, wrongEABMACKey
		assert.ErrorContains(t, issue(t, newTestACMEIssuer(t), "gitea.example.com", 0), "external account binding JWS verification error")
	})

	t.Run("ValidAndReused", func(t *testing.T) {
		setting.AcmeLiveDirectory = t.TempDir()
		setting.AcmeEABKID, setting.AcmeEABHMAC = pebbleEABKeyID, pebbleEABMACKey
		require.NoError(t, issue(t, newTestACMEIssuer(t), "gitea.example.com", 0))

		require.NoError(t, issue(t, newTestACMEIssuer(t), "retry.example.com", 1))

		setting.AcmeEABHMAC = wrongEABMACKey
		require.NoError(t, issue(t, newTestACMEIssuer(t), "restart.example.com", 0))
	})
}
