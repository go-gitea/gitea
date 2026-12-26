// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/reqctx"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBasicEscapesUserNameInLog(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Service.EnableBasicAuth, true)()
	lc, cleanup := test.NewLogChecker(log.DEFAULT)
	defer cleanup()
	lc.StopMark(`[email: x@y\nforged line]`)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/user", nil)
	req.SetBasicAuth("x@y\nforged line", "password")
	_, err := (&Basic{}).Verify(req, nil, reqctx.ContextData{}, nil)
	require.ErrorAs(t, err, &user_model.ErrEmailAddressNotExist{})
	_, logged := lc.Check(time.Second)
	assert.True(t, logged)
}
