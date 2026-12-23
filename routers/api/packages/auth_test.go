// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package packages

import (
	"net/http"
	"net/http/httptest"
	"testing"

	actions_model "gitea.dev/models/actions"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"
	packages_service "gitea.dev/services/packages"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthVerifyActionsTaskToken(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	verify := func(t *testing.T, taskID int64) (*user_model.User, error) {
		t.Helper()
		token, err := packages_service.CreateAuthorizationToken(user_model.NewActionsUserWithTaskID(taskID), auth_model.AccessTokenScopeAll)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodGet, "/api/packages/user2/generic/test/1.0/test.txt", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		return (&Auth{}).Verify(req, nil, nil, nil)
	}

	cancelling := &actions_model.ActionTask{Status: actions_model.StatusCancelling, TokenHash: "cancelling"}
	require.NoError(t, db.Insert(t.Context(), cancelling))

	for name, id := range map[string]int64{"RunningTask": 47, "CancellingTask": cancelling.ID} {
		t.Run(name, func(t *testing.T) {
			doer, err := verify(t, id)
			require.NoError(t, err)
			taskID, ok := user_model.GetActionsUserTaskID(doer)
			assert.True(t, ok)
			assert.Equal(t, id, taskID)
		})
	}

	for name, id := range map[string]int64{"FinishedTask": 49, "MissingTask": 1} {
		t.Run(name, func(t *testing.T) {
			doer, err := verify(t, id)
			assert.ErrorIs(t, err, util.ErrPermissionDenied)
			assert.Nil(t, doer)
		})
	}
}
