// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

// The key and signature come from https://github.com/go-gitea/gitea/issues/34569:
// the signature is made by GnuPG with the legacy RIPEMD160 digest algorithm, which is not supported.
const (
	ripemd160Ed25519PublicKey = `-----BEGIN PGP PUBLIC KEY BLOCK-----

mDMEZ9BP8xYJKwYBBAHaRw8BAQdAm8S9Moj1sWDZ3tPp+8kvEy5YjNHLKFtCCQbN
Z9iWbQC0HUNocmlzdG9waCBCYWR1cmEgPGJhZEBic2QuZGU+iJwEExYKAEQCGwMF
CQWjmoAFCwkIBwICIgIGFQoJCAsCBBYCAwECHgcCF4AWIQTNPOD4a/kq85eO00ff
5Bxlv0iEBwUCZ9BQKAIZAQAKCRDf5Bxlv0iEB8NpAQDP3W744EmgQoun5Dt6kiSX
DAe+OBjMrDUbcw5PFwNohwD+MtUGfROWu6TjixlRpkTkU7UnlN0MRrsdlvQMT4kY
0gu4OARn0E/zEgorBgEEAZdVAQUBAQdA8xCeotGJO4Mu96vD8xSW2H/diEp2i36M
lc5mvLn6eVsDAQgHiH4EGBYKACYWIQTNPOD4a/kq85eO00ff5Bxlv0iEBwUCZ9BP
8wIbDAUJBaOagAAKCRDf5Bxlv0iEB9dLAP4pEUyxwIrsEJpp5Qm8JaXwtBB7Gg4Y
JpXYqu2iNU0tRAD/e4oAv6TH0uZfywiUBOk9WhreGhDxy72dNkxe85IfWQk=
=w8Zv
-----END PGP PUBLIC KEY BLOCK-----`

	ripemd160Signature = `-----BEGIN PGP SIGNATURE-----

iHUEABYDAB0WIQTNPOD4a/kq85eO00ff5Bxlv0iEBwUCaDn0/AAKCRDf5Bxlv0iE
BxkHAQCTSja1L9iLLSHFxkd7EjB8somyI1/qhbdqyfiBdbqzWQEAi96+ucn91JL0
TmRiJFIF2dblOFF5pnZRqbGbnoA2Qwg=
=e2NI
-----END PGP SIGNATURE-----`
)

func TestGPGKeyUnsupportedSignature(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	session := loginUser(t, "user2")

	t.Run("API", func(t *testing.T) {
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteUser)
		req := NewRequestWithJSON(t, "POST", "/api/v1/user/gpg_keys", api.CreateGPGKeyOption{
			ArmoredKey: ripemd160Ed25519PublicKey,
			Signature:  ripemd160Signature,
		}).AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusUnprocessableEntity)
		apiErr := DecodeJSON(t, resp, &struct {
			Message string `json:"message"`
		}{})
		assert.Contains(t, apiErr.Message, "unsupported algorithm (hash function 3)")
		assert.Contains(t, apiErr.Message, "--digest-algo SHA256")
	})

	t.Run("Web", func(t *testing.T) {
		req := NewRequestWithValues(t, "POST", "/user/settings/keys", map[string]string{
			"title":     "none",
			"type":      "gpg",
			"content":   ripemd160Ed25519PublicKey,
			"signature": ripemd160Signature,
		})
		resp := session.MakeRequest(t, req, http.StatusOK)
		doc := NewHTMLParser(t, resp.Body)
		flash := doc.Find(".flash-error").Text()
		assert.Contains(t, flash, "unsupported algorithm (hash function 3)")
		assert.Contains(t, flash, "--digest-algo SHA256")
		// the suggested command to sign the token should use a supported digest algorithm
		assert.Contains(t, doc.Find("#add-gpg-key-panel pre.command-block").First().Text(), "--digest-algo SHA256 --detach-sig")
	})
}
