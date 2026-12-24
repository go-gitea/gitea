// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"testing"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadMigrationsFrom(t *testing.T) {
	defer test.MockVariableValue(&Migrations)()
	// the egress keys are no longer loaded here, loadEgressFrom maps them into [egress]
	cfg, err := NewConfigProviderFromData(`[migrations]
ALLOWED_HOST_LIST = 10.0.0.0/8
BLOCKED_HOST_LIST = evil.com
EGRESS_MODE = strict
`)
	require.NoError(t, err)
	loadMigrationsFrom(cfg)
	assert.Equal(t, 3, Migrations.MaxAttempts)
}
