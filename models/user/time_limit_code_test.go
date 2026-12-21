// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user // it's not user_test, because this file uses the private makeTimeLimitCodeHashData

import (
	"encoding/hex"
	"testing"
	"time"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/base"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserTimeLimitCodeLives(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	user := unittest.AssertExistsAndLoadBean(t, &User{ID: 2})
	defer test.MockVariableValue(&setting.Service.ActiveCodeLives)()
	defer test.MockVariableValue(&setting.Service.ResetPwdCodeLives)()

	assertLives := func(t *testing.T, purpose TimeLimitCodePurpose, lives int) {
		opts := &TimeLimitCodeOptions{Purpose: purpose}
		verifyAfter := func(minutes int) *User {
			createdAt := time.Now().Add(-time.Duration(minutes) * time.Minute)
			code := base.CreateTimeLimitCode(makeTimeLimitCodeHashData(opts, user), lives, createdAt, nil)
			return VerifyUserTimeLimitCode(t.Context(), opts, code+hex.EncodeToString([]byte(user.LowerName)))
		}
		assert.NotNil(t, verifyAfter(lives-5))
		assert.Nil(t, verifyAfter(lives+5))
	}

	testCases := []struct {
		name                    string
		activeLives, resetLives int
	}{
		{"Default", 180, 180},
		{"ActiveChanged", 100, 180},
		{"ResetChanged", 180, 100},
		{"BothChanged", 100, 50},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			setting.Service.ActiveCodeLives, setting.Service.ResetPwdCodeLives = tc.activeLives, tc.resetLives
			assertLives(t, TimeLimitCodeActivateAccount, tc.activeLives)
			assertLives(t, TimeLimitCodeResetPassword, tc.resetLives)
		})
	}
}
