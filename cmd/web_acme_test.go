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
	"github.com/mholt/acmez/v3/acme"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type noopDNS01Solver struct{}

func (noopDNS01Solver) Present(_ctx context.Context, _challenge acme.Challenge) error { return nil }

func (noopDNS01Solver) CleanUp(_ctx context.Context, _challenge acme.Challenge) error { return nil }

func TestACMEIssuer(t *testing.T) {
	const keyID, macKey = "kid-1", "zWNDZM6eQGHWpSRTPal5eIUYFTu7EajVIoguysqZ9wG44nMEtx3MUAsUDkMTQ12W"
	t.Cleanup(test.MockVariableValue(&certmagic.DefaultACME))
	t.Cleanup(test.MockVariableValue(&certmagic.Default))
	t.Cleanup(test.MockVariableValue(&setting.AcmeURL, ""))
	t.Cleanup(test.MockVariableValue(&setting.AcmeCARoot, ""))
	t.Cleanup(test.MockVariableValue(&setting.AcmeEABKID, ""))
	t.Cleanup(test.MockVariableValue(&setting.AcmeEABHMAC, ""))
	t.Cleanup(test.MockVariableValue(&setting.AcmeLiveDirectory, t.TempDir()))

	_, issuer := newACMEConfig(false, false, 0, 0)
	assert.Equal(t, certmagic.LetsEncryptProductionCA, issuer.CA)
	assert.Equal(t, certmagic.LetsEncryptStagingCA, issuer.TestCA)
	assert.Nil(t, issuer.ExternalAccount)

	setting.AcmeURL = certmagic.LetsEncryptProductionCA
	_, issuer = newACMEConfig(false, false, 0, 0)
	assert.Equal(t, certmagic.LetsEncryptStagingCA, issuer.TestCA)

	t.Setenv("PEBBLE_VA_ALWAYS_VALID", "1")
	t.Setenv("PEBBLE_VA_NOSLEEP", "1")
	t.Setenv("PEBBLE_WFE_NONCEREJECT", "0")
	logger := stdlog.New(io.Discard, "", 0)
	store := db.NewMemoryStore()
	require.NoError(t, store.AddExternalAccountKeyByID(keyID, macKey))
	pebbleCA := ca.New(logger, store, "", "ecdsa", 0, 1, map[string]ca.Profile{"default": {}})
	pebbleVA := va.New(logger, 0, 0, false, "", store)
	pebbleWFE := wfe.New(logger, store, pebbleVA, pebbleCA, nil, false, true, 0, 0)
	server := httptest.NewTLSServer(pebbleWFE.Handler())
	t.Cleanup(server.Close)
	setting.AcmeURL = server.URL + wfe.DirectoryPath
	setting.AcmeCARoot = filepath.Join(setting.AcmeLiveDirectory, "ca.pem")
	require.NoError(t, os.WriteFile(setting.AcmeCARoot, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600))

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{"gitea.example.com"}}, key)
	require.NoError(t, err)
	csr, err := x509.ParseCertificateRequest(csrDER)
	require.NoError(t, err)

	setting.AcmeEABKID, setting.AcmeEABHMAC = keyID, "b10lLJs8l1GPIzsLP0s6pMt8O0XVGnfTaCeROxQM0BIt2XrJMDHJZBM5NuQmQJQH"
	_, issuer = newACMEConfig(false, false, 0, 0)
	assert.Empty(t, issuer.TestCA)
	_, err = issuer.Issue(t.Context(), csr)
	assert.ErrorContains(t, err, "external account binding JWS verification error")

	setting.AcmeEABHMAC = macKey
	_, issuer = newACMEConfig(false, false, 0, 0)
	issuer.DNS01Solver = noopDNS01Solver{}
	_, err = issuer.Issue(t.Context(), csr)
	assert.NoError(t, err)
}
