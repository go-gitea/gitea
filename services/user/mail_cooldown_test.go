// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
)

func TestAcquireVerificationMailConcurrent(t *testing.T) {
	u := &user_model.User{ID: 2}
	cleanup := func() {
		ResetVerificationMailCooldown(u)
		cache.Remove(verificationMailCountKey(u))
	}
	cleanup()
	defer cleanup()

	var acquiredCount atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			result, err := AcquireVerificationMail(t.Context(), u)
			assert.NoError(t, err)
			if result == VerificationMailAllowed {
				acquiredCount.Add(1)
			}
		})
	}
	wg.Wait()
	assert.EqualValues(t, 1, acquiredCount.Load())
	assert.True(t, IsVerificationMailCooldownActive(u))
}

func TestVerificationMailDailyLimit(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	defer timeutil.MockSet(now)()

	u := &user_model.User{ID: 4}
	cleanup := func() {
		ResetVerificationMailCooldown(u)
		cache.Remove(passwordResetMailCooldownKey(u))
		cache.Remove(verificationMailCountKey(u)) // the key depends on the mocked day
	}
	defer cleanup()
	acquire := func(expected VerificationMailResult) {
		t.Helper()
		result, err := AcquireVerificationMail(t.Context(), u)
		assert.NoError(t, err)
		assert.Equal(t, expected, result)
	}

	acquire(VerificationMailAllowed)
	assert.NoError(t, ReleaseVerificationMail(t.Context(), u)) // unsent mails don't count
	for range verificationMailDailyLimit {
		acquire(VerificationMailAllowed)
		ResetVerificationMailCooldown(u) // verifying an address ends the cooldown, but must not restore the daily limit
	}
	acquire(VerificationMailDailyLimitReached)

	acquired, err := AcquirePasswordResetMail(t.Context(), u)
	assert.NoError(t, err)
	assert.True(t, acquired, "password resets must stay possible")
	cleanup()

	timeutil.MockSet(now.Add(24 * time.Hour))
	acquire(VerificationMailAllowed)
}

func TestPasswordResetMailCooldownIsSeparate(t *testing.T) {
	u := &user_model.User{ID: 5}
	cleanup := func() {
		ResetVerificationMailCooldown(u)
		cache.Remove(passwordResetMailCooldownKey(u))
		cache.Remove(verificationMailCountKey(u))
	}
	cleanup()
	defer cleanup()

	acquired, err := AcquirePasswordResetMail(t.Context(), u)
	assert.NoError(t, err)
	assert.True(t, acquired)
	acquired, err = AcquirePasswordResetMail(t.Context(), u)
	assert.NoError(t, err)
	assert.False(t, acquired)

	assert.False(t, IsVerificationMailCooldownActive(u))
	result, err := AcquireVerificationMail(t.Context(), u)
	assert.NoError(t, err)
	assert.Equal(t, VerificationMailAllowed, result)
}
