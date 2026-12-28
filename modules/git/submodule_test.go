// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetTemplateSubmoduleCommits(t *testing.T) {
	testRepoPath := mockRepository("repo4_submodules")
	submodules, err := GetTemplateSubmoduleCommits(t.Context(), testRepoPath)
	require.NoError(t, err)

	assert.Len(t, submodules, 2)

	assert.Equal(t, "<°)))><", submodules[0].Filename)
	assert.Equal(t, "d2932de67963f23d43e1c7ecf20173e92ee6c43c", submodules[0].Object.String())

	assert.Equal(t, "libtest", submodules[1].Filename)
	assert.Equal(t, "1234567890123456789012345678901234567890", submodules[1].Object.String())

	defer test.MockVariableValue(&templateMaxFiles, 1)()
	_, err = GetTemplateSubmoduleCommits(t.Context(), testRepoPath)
	assert.Equal(t, ErrTemplateTooLarge, err)
	assert.ErrorIs(t, err, util.ErrUnprocessableContent)
}

func TestAddTemplateSubmoduleIndexes(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	var err error
	_, _, err = gitcmd.NewCommand("init").WithDir(tmpDir).RunStdString(ctx)
	require.NoError(t, err)
	_ = os.Mkdir(filepath.Join(tmpDir, "new-dir"), 0o755)
	_ = os.MkdirAll(filepath.Join(tmpDir, "sub/ä b"), 0o755)
	objects := []IndexObjectInfo{
		{Mode: EntryModeCommit.String(), Filename: "new-dir", Object: MustIDFromString("1234567890123456789012345678901234567890")},
		{Mode: EntryModeCommit.String(), Filename: "sub/ä b", Object: MustIDFromString("d2932de67963f23d43e1c7ecf20173e92ee6c43c")},
	}
	err = AddObjectsToIndex(ctx, mockRepository(filepath.Join(tmpDir, ".git")), objects...)
	require.NoError(t, err)
	_, _, err = gitcmd.NewCommand("add", "--all").WithDir(tmpDir).RunStdString(ctx)
	require.NoError(t, err)
	_, _, err = gitcmd.NewCommand("-c", "user.name=a", "-c", "user.email=b", "commit", "-m=test").WithDir(tmpDir).RunStdString(ctx)
	require.NoError(t, err)
	submodules, err := GetTemplateSubmoduleCommits(t.Context(), mockRepository(filepath.Join(tmpDir, ".git")))
	require.NoError(t, err)
	assert.Equal(t, objects, submodules)
}
