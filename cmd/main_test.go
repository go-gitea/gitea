// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"io"
	"strings"
	"testing"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/urfave/cli/v3"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func TestDefaultCommand(t *testing.T) {
	test := func(t *testing.T, args []string, expectedRetName string, expectedRetValid bool) {
		called := false
		cmd := &cli.Command{
			DefaultCommand: "test",
			Commands: []*cli.Command{
				{
					Name: "test",
					Action: func(ctx context.Context, command *cli.Command) error {
						retName, retValid := isValidDefaultSubCommand(command)
						assert.Equal(t, expectedRetName, retName)
						assert.Equal(t, expectedRetValid, retValid)
						called = true
						return nil
					},
				},
			},
		}
		assert.NoError(t, cmd.Run(t.Context(), args))
		assert.True(t, called)
	}
	test(t, []string{"./gitea"}, "", true)
	test(t, []string{"./gitea", "test"}, "", true)
	test(t, []string{"./gitea", "other"}, "other", false)
	test(t, []string{"./gitea", "test", "extra"}, "extra", false)
}

func TestConsoleLogLevel(t *testing.T) {
	defer test.MockVariableValue(&setting.InstallLock, false)()
	run := func(args ...string) (level log.Level, stderr string, err error) {
		var errBuf strings.Builder
		app := NewMainApp(AppVersion{})
		app.Writer, app.ErrWriter = io.Discard, &errBuf
		app.Reader = strings.NewReader("y\n")
		action := func(_ context.Context, c *cli.Command) error {
			level = log.GetLevel()
			printMessage(c, "message")
			assert.True(t, confirm(c, "Continue? "))
			return nil
		}
		app.Commands = append(app.Commands,
			&cli.Command{Name: "test", Action: action},
			&cli.Command{Name: "test-progress", Before: PrepareConsoleLoggerLevel(log.INFO), Action: action},
			&cli.Command{Name: "test-git", Before: PrepareConsoleLoggerLevel(log.FATAL), Action: action},
		)
		err = app.Run(t.Context(), append([]string{"./gitea"}, args...))
		return level, errBuf.String(), err
	}
	const promptOnly, withMessage = "Continue? ", "message\nContinue? "
	for _, tc := range []struct {
		args   string
		level  log.Level
		stderr string
	}{
		{"test", log.WARN, withMessage},
		{"test --quiet", log.WARN, promptOnly},
		{"-q test", log.WARN, promptOnly},
		{"test --verbose", log.INFO, withMessage},
		{"-V test", log.INFO, withMessage},
		{"test --debug", log.DEBUG, withMessage},
		{"test --debug --verbose", log.TRACE, withMessage},
		{"--debug test --verbose", log.TRACE, withMessage},
		{"test --log-level info", log.INFO, withMessage},
		{"test --log-level warn", log.WARN, promptOnly},
		{"test --log-level fatal", log.FATAL, promptOnly},

		{"test-progress", log.INFO, withMessage},
		{"test-progress --quiet", log.WARN, promptOnly},
		{"test-progress --verbose", log.INFO, withMessage},
		{"test-progress --debug", log.DEBUG, withMessage},

		{"test-git", log.FATAL, withMessage},
		{"test-git --quiet", log.FATAL, promptOnly},
		{"test-git --verbose", log.INFO, withMessage},
		{"test-git --log-level trace", log.TRACE, withMessage},
	} {
		level, stderr, err := run(strings.Fields(tc.args)...)
		assert.NoError(t, err, "args: %s", tc.args)
		assert.Equal(t, tc.level, level, "args: %s", tc.args)
		assert.Equal(t, tc.stderr, stderr, "args: %s", tc.args)
	}
	for _, args := range []string{"--quiet --verbose", "--quiet --debug", "--quiet --log-level info", "--debug --log-level info"} {
		_, _, err := run(append([]string{"test"}, strings.Fields(args)...)...)
		assert.ErrorContains(t, err, "cannot be set along with", "args: %s", args)
	}
	_, _, err := run("test", "--log-level", "invalid")
	assert.ErrorContains(t, err, "unknown log level")
}
