// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"testing"

	"gitea.dev/routers/common"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
)

func TestVerifyAuthWithOptionsWebCrossOriginProtection(t *testing.T) {
	for _, opts := range []*common.VerifyOptions{{}, {SignOutRequired: true}} {
		ctx, resp := contexttest.MockContext(t, "POST /user/login")
		ctx.Req.Header.Set("Sec-Fetch-Site", "cross-site")
		verifyAuthWithOptionsWeb(opts)(ctx)
		assert.Equal(t, http.StatusForbidden, resp.Code)

		ctx, resp = contexttest.MockContext(t, "POST /user/login")
		ctx.Req.Header.Set("Sec-Fetch-Site", "same-origin")
		verifyAuthWithOptionsWeb(opts)(ctx)
		assert.Equal(t, http.StatusOK, resp.Code)
	}
}
