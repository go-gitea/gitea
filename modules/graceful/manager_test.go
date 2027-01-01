// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package graceful

import (
	"context"
	"testing"
	"testing/synctest"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

func TestShutdownWaitsForRunWithHammerContext(t *testing.T) {
	defer test.MockVariableValue(&setting.GracefulHammerTime, -1)()
	synctest.Test(t, func(t *testing.T) {
		manager := &Manager{}
		manager.prepare(t.Context())
		manager.RunWithHammerContext(func(ctx context.Context) {
			manager.doShutdown()
			synctest.Wait()
			assert.Error(t, manager.ShutdownContext().Err())
			assert.NoError(t, ctx.Err())
		})
		<-manager.Done()
	})
}
