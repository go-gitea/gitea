// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGlobalCommitSignSettings(t *testing.T) {
	defer test.MockVariableValue(&setting.Git.HomePath)()
	defer GlobalCommitSignSettings.Reset()

	signWithGitConfig := func(gitConfig string) bool {
		setting.Git.HomePath = t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(setting.Git.HomePath, ".gitconfig"), []byte(gitConfig), 0o600))
		GlobalCommitSignSettings.Reset()
		return GlobalCommitSignSettings.Value().Sign
	}

	assert.False(t, signWithGitConfig("[user]\n\tsigningkey = KEY\n"), "must not sign when commit.gpgsign is unset")
	assert.True(t, signWithGitConfig("[user]\n\tsigningkey = KEY\n[commit]\n\tgpgsign = true\n"))
	assert.True(t, signWithGitConfig("[user]\n\tsigningkey = KEY\n[commit]\n\tgpgsign\n"), "git reads a valueless commit.gpgsign as true")
	assert.False(t, signWithGitConfig("[user]\n\tsigningkey = KEY\n[commit]\n\tgpgsign = nonsense\n"), "must not sign when git cannot parse commit.gpgsign")
}

func TestGPGHome(t *testing.T) {
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg is not installed")
	}
	defer test.MockVariableValue(&setting.Git.HomePath, t.TempDir())()
	require.NoError(t, os.Mkdir(filepath.Join(setting.Git.HomePath, "gnupg"), 0o700))
	t.Setenv("GNUPGHOME", "~/gnupg")
	defer func() {
		_, stderr, err := NewGPGCommand(t.Context(), "gpgconf", "--kill", "all").OutputString()
		assert.NoError(t, err, stderr)
	}()

	_, stderr, err := NewGPGCommand(t.Context(), "gpg", "--batch", "--passphrase", "", "--quick-gen-key", "gitea <gitea@example.com>", "ed25519", "sign", "never").OutputString()
	require.NoError(t, err, stderr)
	assert.DirExists(t, filepath.Join(setting.Git.HomePath, "gnupg", "openpgp-revocs.d"))
}
