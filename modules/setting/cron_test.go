// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"testing"
	"time"

	"gitea.dev/modules/log"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckCronSections(t *testing.T) {
	defer test.MockVariableValue(&StartupProblems, nil)()
	cfg, err := NewConfigProviderFromData("[cron]\n[cron.repo_maintenance]\n[cron.git_gc_repos]")
	require.NoError(t, err)
	checkCronSections(cfg, func(name string) bool { return name == "repo_maintenance" })
	assert.Equal(t, []StartupProblem{{log.WARN, "Config section [cron.git_gc_repos] doesn't match any available cron task and is ignored"}}, StartupProblems)
}

func TestGetCronSettings(t *testing.T) {
	type Base struct {
		Enabled  bool
		Schedule string
	}
	type OlderThan struct {
		Base
		OlderThan time.Duration
	}
	type Config struct {
		OlderThan
		NumberToKeep int
	}

	cfg, err := NewConfigProviderFromData("[cron.test]\nENABLED = true\nOLDER_THAN = 365\n")
	assert.NoError(t, err)
	config := &Config{OlderThan: OlderThan{Base{Schedule: "@midnight"}, time.Hour}, NumberToKeep: 10}
	getCronSettings(cfg, "test", config)
	assert.Equal(t, &Config{OlderThan: OlderThan{Base{true, "@midnight"}, 365 * time.Second}, NumberToKeep: 10}, config)
}
