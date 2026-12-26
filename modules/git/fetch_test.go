// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFetchRemoteCommitUpdateRefSyncsRepository(t *testing.T) {
	argsLogPath := filepath.Join(t.TempDir(), "git-args.log")
	wrapperPath := filepath.Join(t.TempDir(), "git-wrapper")
	wrapper := []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$GIT_ARGS_LOG\"\nexec \"$GIT_WRAPPER_REAL\" \"$@\"\n")
	require.NoError(t, os.WriteFile(wrapperPath, wrapper, 0o755))
	t.Setenv("GIT_ARGS_LOG", argsLogPath)
	t.Setenv("GIT_WRAPPER_REAL", gitcmd.GitExecutable)
	defer test.MockVariableValue(&gitcmd.GitExecutable, wrapperPath)()

	targetPath := t.TempDir()
	require.NoError(t, InitRepositoryLocal(t.Context(), targetPath, true, Sha1ObjectFormat.Name(), "main"))
	target, err := OpenRepositoryLocal(t.Context(), targetPath)
	require.NoError(t, err)
	defer target.Close()

	sourcePath, err := filepath.Abs(filepath.Join(testReposDir, "repo1_bare"))
	require.NoError(t, err)
	require.NoError(t, FetchRemoteCommitUpdateRef(t.Context(), target, gitrepo.RepositoryUnmanaged(sourcePath), "HEAD", BranchPrefix+"main"))

	argsLog, err := os.ReadFile(argsLogPath)
	require.NoError(t, err)
	assert.Contains(t, string(argsLog), "-c core.fsync=committed,reference fetch")
}
