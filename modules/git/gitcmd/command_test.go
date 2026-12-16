// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package gitcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/tempdir"
	"gitea.dev/modules/testlogger"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testMain(m *testing.M) int {
	// FIXME: GIT-PACKAGE-DEPENDENCY: the dependency is not right.
	// "setting.Git.HomePath" is initialized in "git" package but really used in "gitcmd" package
	gitHomePath, cleanup, err := tempdir.OsTempDir("gitea-test").MkdirTempRandom("git-home")
	if err != nil {
		return testlogger.MainErrorf("failed to create temp dir: %v", err)
	}
	defer cleanup()

	setting.Git.HomePath = gitHomePath
	return m.Run()
}

func TestMain(m *testing.M) {
	os.Exit(testMain(m))
}

func TestRunWithContextStd(t *testing.T) {
	{
		cmd := NewCommand("--version")
		stdout, stderr, err := cmd.RunStdString(t.Context())
		assert.NoError(t, err)
		assert.Empty(t, stderr)
		assert.Contains(t, stdout, "git version")
	}

	{
		cmd := NewCommand("ls-tree", "no-such")
		stdout, stderr, err := cmd.RunStdString(t.Context())
		if assert.Error(t, err) {
			assert.Equal(t, stderr, err.Stderr())
			stderrLower := strings.ToLower(stderr) // see: IsStdErrorNotValidObjectName
			assert.Equal(t, "fatal: not a valid object name no-such\n", stderrLower)
			// FIXME: GIT-CMD-STDERR: it is a bad design, the stderr should not be put in the error message
			errLower := strings.ToLower(err.Error())
			assert.Equal(t, "exit status 128 - fatal: not a valid object name no-such", errLower)
			assert.Empty(t, stdout)
		}
	}

	{
		cmd := NewCommand("ls-tree", "no-such")
		stdout, stderr, err := cmd.RunStdBytes(t.Context())
		if assert.Error(t, err) {
			assert.Equal(t, string(stderr), err.Stderr())
			stderrLower := strings.ToLower(err.Stderr()) // see: IsStdErrorNotValidObjectName
			assert.Equal(t, "fatal: not a valid object name no-such\n", stderrLower)
			// FIXME: GIT-CMD-STDERR: it is a bad design, the stderr should not be put in the error message
			errLower := strings.ToLower(err.Error())
			assert.Equal(t, "exit status 128 - fatal: not a valid object name no-such", errLower)
			assert.Empty(t, stdout)
		}
	}

	{
		cmd := NewCommand()
		cmd.AddDynamicArguments("-test")
		assert.ErrorIs(t, cmd.Run(t.Context()), ErrBrokenCommand)
		assert.Empty(t, cmd.args)

		cmd = NewCommand()
		cmd.AddDynamicArguments("--test")
		assert.ErrorIs(t, cmd.Run(t.Context()), ErrBrokenCommand)
		assert.Empty(t, cmd.args)

		cmd = NewCommand()
		cmd.AddOptionGrepExpr("-x")
		assert.ErrorIs(t, cmd.Run(t.Context()), ErrBrokenCommand)
		assert.Empty(t, cmd.args)

		cmd = NewCommand("any")
		cmd.AddOptionGrepExpr("-x")
		assert.ErrorIs(t, cmd.Run(t.Context()), ErrBrokenCommand)
		assert.Equal(t, []string{"any"}, cmd.args)

		cmd = NewCommand("grep")
		cmd.AddOptionGrepExpr("-x")
		assert.NoError(t, cmd.RunWithStderr(t.Context()))
		assert.Equal(t, []string{"grep", "-e", "-x"}, cmd.args)
	}

	{
		subCmd := "version"
		cmd := NewCommand().AddDynamicArguments(subCmd) // for test purpose only, the sub-command should never be dynamic for production
		stdout, stderr, err := cmd.RunStdString(t.Context())
		assert.NoError(t, err)
		assert.Empty(t, stderr)
		assert.Contains(t, stdout, "git version")
	}
}

func TestGitArgument(t *testing.T) {
	assert.True(t, isValidArgumentOption("-x"))
	assert.True(t, isValidArgumentOption("--xx"))
	assert.False(t, isValidArgumentOption(""))
	assert.False(t, isValidArgumentOption("x"))

	assert.True(t, isSafeArgumentValue(""))
	assert.True(t, isSafeArgumentValue("x"))
	assert.False(t, isSafeArgumentValue("-x"))
}

func TestCommandString(t *testing.T) {
	cmd := NewCommand("a", "-m msg", "it's a test", `say "hello"`)
	assert.Equal(t, cmd.prog+` a "-m msg" "it's a test" "say \"hello\""`, cmd.LogString())

	cmd = NewCommand("url: https://a:b@c/", "/root/dir-a/dir-b")
	assert.Equal(t, cmd.prog+` "url: https://(masked)@c/" .../dir-a/dir-b`, cmd.LogString())

	cmd = NewCommand("url: a:b@c/", "/root/dir-a/dir-b")
	assert.Equal(t, cmd.prog+` "url: (masked)@c/" .../dir-a/dir-b`, cmd.LogString())
}

func TestRunStdError(t *testing.T) {
	e := &runStdError{stderr: "some error"}
	var err RunStdError = e

	var asErr RunStdError
	require.ErrorAs(t, err, &asErr)
	require.Equal(t, "some error", asErr.Stderr())

	require.ErrorAs(t, fmt.Errorf("wrapped %w", err), &asErr)
}

func TestRunWithContextTimeout(t *testing.T) {
	t.Run("NoTimeout", func(t *testing.T) {
		// 'git --version' does not block so it must be finished before the timeout triggered.
		err := NewCommand("--version").Run(t.Context())
		require.NoError(t, err)
	})
	t.Run("WithTimeout", func(t *testing.T) {
		cmd := NewCommand("hash-object", "--stdin")
		_, _, pipeClose := cmd.MakeStdinStdoutPipe()
		defer pipeClose()
		err := cmd.WithTimeout(1 * time.Millisecond).Run(t.Context())
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestRunWithScannerSplitError(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(filePath, nil, 0o644))
	cmd := NewCommand("hash-object", "--stdin-paths").WithTimeout(10 * time.Second)
	stdin, stdinClose := cmd.MakeStdinPipe()
	defer stdinClose()
	_, err := stdin.Write([]byte(filePath + "\n"))
	require.NoError(t, err)

	errSplit := errors.New("split error")
	// git keeps waiting for more paths, so a failed scanner has to stop it instead of waiting for it to exit
	err = RunWithScannerSplit(t.Context(), cmd, func([]byte, bool) (int, []byte, error) { return 0, nil, errSplit }, nil)
	require.ErrorIs(t, err, errSplit)
	require.NotErrorIs(t, err, context.DeadlineExceeded)
}
