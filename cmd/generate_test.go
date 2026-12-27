// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateKeyPairOutput(t *testing.T) {
	file := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(file, []byte("old"), 0o600))

	var stdout, stderr strings.Builder
	app := newGenerateCommand()
	app.Reader, app.Writer, app.ErrWriter = strings.NewReader("n\n"), &stdout, &stderr
	require.NoError(t, app.Run(t.Context(), []string{"generate", "ssh", "key", "--type", "ed25519", "--file", file}))

	assert.Empty(t, stdout.String(), "stdout is only for results")
	assert.Equal(t, "Generating public/private ed25519 key pair.\n"+file+" already exists.\nOverwrite (y/n)? Aborting\n", stderr.String())
	content, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "old", string(content))
}
