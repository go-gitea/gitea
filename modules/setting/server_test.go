// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadAcmeEABFrom(t *testing.T) {
	t.Cleanup(test.MockVariableValue(&AcmeEABKID, ""))
	t.Cleanup(test.MockVariableValue(&AcmeEABHMAC, ""))

	hmacFile := filepath.Join(t.TempDir(), "hmac")
	require.NoError(t, os.WriteFile(hmacFile, []byte("aG1hYy1rZXk=\n"), 0o600))

	cases := []struct {
		name, ini, kid, hmac, err string
	}{
		{name: "unset"},
		{name: "valid", ini: "ACME_EAB_KID = kid\nACME_EAB_HMAC = aG1hYy1rZXk", kid: "kid", hmac: "aG1hYy1rZXk"},
		{name: "padding stripped", ini: "ACME_EAB_KID = kid\nACME_EAB_HMAC = aG1hYy1rZXk=", kid: "kid", hmac: "aG1hYy1rZXk"},
		{name: "from file", ini: "ACME_EAB_KID = kid\nACME_EAB_HMAC_URI = file:" + hmacFile, kid: "kid", hmac: "aG1hYy1rZXk"},
		{name: "kid only", ini: "ACME_EAB_KID = kid", err: "must be set together"},
		{name: "hmac only", ini: "ACME_EAB_HMAC = aG1hYy1rZXk", err: "must be set together"},
		{name: "non-ascii kid", ini: "ACME_EAB_KID = kïd\nACME_EAB_HMAC = aG1hYy1rZXk", err: "ASCII"},
		{name: "not base64url", ini: "ACME_EAB_KID = kid\nACME_EAB_HMAC = a+b/", err: "base64url"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := NewConfigProviderFromData("[server]\n" + c.ini)
			require.NoError(t, err)
			err = loadAcmeEABFrom(cfg.Section("server"))
			if c.err != "" {
				require.ErrorContains(t, err, c.err)
				assert.NotContains(t, err.Error(), "a+b/", "the key must not be echoed")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.kid, AcmeEABKID)
			assert.Equal(t, c.hmac, AcmeEABHMAC)
		})
	}
}
