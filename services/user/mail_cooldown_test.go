// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
)

func TestAcquireVerificationMail(t *testing.T) {
	now := time.Now()
	defer timeutil.MockSet(now)()
	u := &user_model.User{ID: now.UnixNano()}

	var acquiredCount atomic.Int32
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if AcquireVerificationMail(t.Context(), u) == nil {
				acquiredCount.Add(1)
			}
		})
	}
	wg.Wait()
	assert.EqualValues(t, 1, acquiredCount.Load())

	for range verificationMailDailyLimit - 1 {
		ResetVerificationMailCooldown(u)
		assert.NoError(t, AcquireVerificationMail(t.Context(), u))
	}
	ResetVerificationMailCooldown(u)
	assert.ErrorIs(t, AcquireVerificationMail(t.Context(), u), util.ErrUnprocessableContent)

	timeutil.MockSet(now.AddDate(0, 0, 1))
	assert.NoError(t, AcquireVerificationMail(t.Context(), u))
}
