// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package packages

import (
	"net/http"
	"net/http/httptest"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	packages_service "gitea.dev/services/packages"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthVerifyActionsTaskToken(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	verify := func(t *testing.T, taskID int64) *user_model.User {
		t.Helper()
		token, err := packages_service.CreateAuthorizationToken(user_model.NewActionsUserWithTaskID(taskID), auth_model.AccessTokenScopeAll)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodGet, "/api/packages/user2/generic/test/1.0/test.txt", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		doer, err := (&Auth{}).Verify(req, nil, nil, nil)
		require.NoError(t, err)
		return doer
	}

	t.Run("RunningTask", func(t *testing.T) {
		doer := verify(t, 47)
		require.NotNil(t, doer)
		taskID, ok := user_model.GetActionsUserTaskID(doer)
		assert.True(t, ok)
		assert.EqualValues(t, 47, taskID)
	})

	t.Run("FinishedTask", func(t *testing.T) {
		assert.Nil(t, verify(t, 49))
	})
}
