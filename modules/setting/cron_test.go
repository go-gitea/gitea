// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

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
	_, err = getCronSettings(cfg, "test", config)
	assert.NoError(t, err)
	assert.Equal(t, &Config{OlderThan: OlderThan{Base{true, "@midnight"}, 365 * time.Second}, NumberToKeep: 10}, config)
}
