// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modules/consts"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateDumpFile(t *testing.T) {
	name := filepath.Join(t.TempDir(), "dump.zip")
	f, err := createDumpFile(name)
	require.NoError(t, err)
	defer f.Close()

	if !consts.IsWindows {
		fi, err := f.Stat()
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	}

	_, err = createDumpFile(name)
	assert.ErrorIs(t, err, os.ErrExist)
}
