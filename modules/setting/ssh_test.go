// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetSSHRootPath(t *testing.T) {
	loadSection := func(t *testing.T, iniStr string) ConfigSection {
		cfg, err := NewConfigProviderFromData(iniStr)
		require.NoError(t, err)
		return cfg.Section("server")
	}
	unsetHome := func(t *testing.T) {
		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "")
		t.Setenv("HOMEDRIVE", "")
		t.Setenv("HOMEPATH", "")
	}

	t.Run("ConfiguredWithoutHome", func(t *testing.T) {
		unsetHome(t)
		p, err := getSSHRootPath(loadSection(t, "[server]\nSSH_ROOT_PATH = /data/ssh"))
		require.NoError(t, err)
		assert.Equal(t, "/data/ssh", p)
	})

	t.Run("DefaultWithoutHome", func(t *testing.T) {
		unsetHome(t)
		_, err := getSSHRootPath(loadSection(t, "[server]\n"))
		assert.ErrorContains(t, err, "SSH_ROOT_PATH")
	})

	t.Run("DefaultWithHome", func(t *testing.T) {
		unsetHome(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		p, err := getSSHRootPath(loadSection(t, "[server]\n"))
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(filepath.ToSlash(home), ".ssh"), p)
	})
}
