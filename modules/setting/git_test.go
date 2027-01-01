// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"strconv"
	"testing"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

func TestGitConfig(t *testing.T) {
	defer test.MockVariableValue(&Git)()
	defer test.MockVariableValue(&GitConfig)()
	defer test.MockVariableValue(&StartupProblems, nil)()

	cfg, err := NewConfigProviderFromData(`
[git]
GC_ARGS = --aggressive --auto
DISABLE_CORE_PROTECT_NTFS = true
[git.config]
a.b = 1
`)
	assert.NoError(t, err)
	loadGitFrom(cfg)
	assert.Equal(t, []string{"--aggressive"}, Git.GCArgs)
	assert.Len(t, StartupProblems, 1)
	assert.True(t, Git.DisableCoreProtectNTFS)
	assert.Equal(t, "1", GitConfig.Options["a.b"])
	assert.Equal(t, "histogram", GitConfig.Options["diff.algorithm"])
	assert.Equal(t, "false", GitConfig.Options["maintenance.auto"])
	assert.Equal(t, "50m", GitConfig.GetOption("core.bigFileThreshold"))
	assert.Equal(t, "100m", GitConfig.GetOption("pack.windowMemory"))
	packThreads, err := strconv.Atoi(GitConfig.GetOption("pack.threads"))
	assert.NoError(t, err)
	assert.Positive(t, packThreads) // 0 would make git use all CPUs

	cfg, err = NewConfigProviderFromData(`
[git.config]
diff.algorithm = other
pack.windowMemory = 1g
`)
	assert.NoError(t, err)
	loadGitFrom(cfg)
	assert.Equal(t, "other", GitConfig.Options["diff.algorithm"])
	assert.Equal(t, "1g", GitConfig.GetOption("pack.windowMemory"))
}

func TestGitReflog(t *testing.T) {
	defer test.MockVariableValue(&Git)()
	defer test.MockVariableValue(&GitConfig)()

	// default reflog config without legacy options
	cfg, err := NewConfigProviderFromData(``)
	assert.NoError(t, err)
	loadGitFrom(cfg)

	assert.Equal(t, "true", GitConfig.GetOption("core.logAllRefUpdates"))
	assert.Empty(t, GitConfig.GetOption("gc.reflogExpire"))

	// custom reflog config by legacy options
	cfg, err = NewConfigProviderFromData(`
[git.reflog]
ENABLED = false
EXPIRATION = 123
`)
	assert.NoError(t, err)
	applyDeprecatedKeys(cfg)
	loadGitFrom(cfg)

	assert.Equal(t, "false", GitConfig.GetOption("core.logAllRefUpdates"))
	assert.Equal(t, "123.days", GitConfig.GetOption("gc.reflogExpire"))
}
