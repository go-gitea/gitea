// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package admin

import (
	"net/http"
	"testing"

	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailsFilters(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	for _, tc := range []struct {
		name  string
		query string
		total int64
	}{
		{"active", "is_activated=true", 1},
		{"inactive", "is_activated=false", 0},
		{"primary", "is_primary=true", 1},
		{"secondary", "is_primary=false", 0},
		{"combined", "is_activated=true&is_primary=true", 1},
		{"unfiltered", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, resp := contexttest.MockContext(t, "GET /-/admin/emails?q=user2%40example.com&"+tc.query)
			ctx.Doer = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
			Emails(ctx)
			assert.Equal(t, http.StatusOK, resp.Code)
			assert.Equal(t, tc.total, ctx.Data["Total"])
		})
	}
}
