// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadSSHRootPath(t *testing.T) {
	oldSSH := SSH
	t.Cleanup(func() { SSH = oldSSH })

	loadSSH := func(t *testing.T, iniStr string) {
		cfg, err := NewConfigProviderFromData(iniStr)
		require.NoError(t, err)
		loadSSHFrom(cfg)
	}
	unsetHome := func(t *testing.T) {
		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "")
		t.Setenv("HOMEDRIVE", "")
		t.Setenv("HOMEPATH", "")
	}

	t.Run("ConfiguredWithoutHome", func(t *testing.T) {
		unsetHome(t)
		loadSSH(t, "[server]\nSSH_ROOT_PATH = /data/ssh")
		assert.Equal(t, "/data/ssh", SSH.RootPath)
	})

	t.Run("DefaultWithHome", func(t *testing.T) {
		unsetHome(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		loadSSH(t, "[server]\n")
		assert.Equal(t, filepath.Join(filepath.ToSlash(home), ".ssh"), SSH.RootPath)
	})
}
