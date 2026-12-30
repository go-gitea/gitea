// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modules/consts"

	"github.com/stretchr/testify/require"
)

func TestCreateDelegateHooksPermissions(t *testing.T) {
	hookDir := t.TempDir()
	existingHookDir := filepath.Join(hookDir, "post-receive.d")
	require.NoError(t, os.MkdirAll(existingHookDir, 0o777))
	require.NoError(t, os.Chmod(existingHookDir, 0o777))

	require.NoError(t, createDelegateHooks(hookDir))

	fileMode, dirMode := os.FileMode(0o755), os.FileMode(0o755)
	if consts.IsWindows {
		fileMode, dirMode = 0o666, 0o777
	}
	hookNames, _, _ := getHookTemplates()
	for _, hookName := range hookNames {
		for path, mode := range map[string]os.FileMode{
			filepath.Join(hookDir, hookName):               fileMode,
			filepath.Join(hookDir, hookName+".d"):          dirMode,
			filepath.Join(hookDir, hookName+".d", "gitea"): fileMode,
		} {
			info, err := os.Stat(path)
			require.NoError(t, err)
			require.Equal(t, mode, info.Mode().Perm(), path)
		}
	}
}
