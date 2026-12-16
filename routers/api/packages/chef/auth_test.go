// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package chef

import (
	"crypto/rand"
	"crypto/rsa"
	"math/big"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func signOldBlock(t *testing.T, priv *rsa.PrivateKey, block []byte) []byte {
	t.Helper()
	m := new(big.Int).SetBytes(block)
	require.Negative(t, m.Cmp(priv.N))
	return new(big.Int).Exp(m, priv.D, priv.N).FillBytes(make([]byte, priv.Size()))
}

func TestVerifyDataOld(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	data := []byte("Method:GET\nHashed Path:aGFzaA==\nX-Ops-Content-Hash:\nX-Ops-Timestamp:\nX-Ops-UserId:user")

	t.Run("Valid", func(t *testing.T) {
		k := priv.Size()
		block := make([]byte, k)
		block[1] = 0x01
		for i := 2; i < k-len(data)-1; i++ {
			block[i] = 0xFF
		}
		copy(block[k-len(data):], data)
		assert.NoError(t, verifyDataOld(signOldBlock(t, priv, block), data, &priv.PublicKey))
	})

	t.Run("UnpaddedBlock", func(t *testing.T) {
		// the signed block carries the expected data but no PKCS#1 v1.5 type 1 padding
		block := append([]byte{0x01, 0x02, 0xFF, 0x00}, data...)
		assert.Error(t, verifyDataOld(signOldBlock(t, priv, block), data, &priv.PublicKey))
	})
}

func TestGetAuthorizationData(t *testing.T) {
	req := &http.Request{Header: http.Header{}}
	req.Header.Set("X-Ops-Authorization-0", "Zm9v")
	_, err := getAuthorizationData(req)
	assert.Error(t, err)
}
