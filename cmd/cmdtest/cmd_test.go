// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

// Tests here reload the config system multiple times with uncontrollable details.
// So they must be in a separate package, to avoid affecting other tests

package cmdtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.dev/cmd"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/urfave/cli/v3"
)

func TestMain(m *testing.M) {
	setting.SetupGiteaTestEnv()
	os.Exit(m.Run())
}

func makePathOutput(workPath, customPath, customConf string) string {
	return fmt.Sprintf("WorkPath=%s\nCustomPath=%s\nCustomConf=%s", workPath, customPath, customConf)
}

func newTestApp(testCmd cli.Command) *cli.Command {
	app := cmd.NewMainApp(cmd.AppVersion{})
	testCmd.Name = util.IfZero(testCmd.Name, "test-cmd")
	cmd.PrepareSubcommandWithGlobalFlags(&testCmd)
	app.Commands = append(app.Commands, &testCmd)
	app.DefaultCommand = testCmd.Name
	return app
}

type runResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

func runTestApp(app *cli.Command, args ...string) (runResult, error) {
	outBuf := new(strings.Builder)
	errBuf := new(strings.Builder)
	app.Writer = outBuf
	app.ErrWriter = errBuf
	exitCode := -1
	defer test.MockVariableValue(&cli.ErrWriter, app.ErrWriter)()
	defer test.MockVariableValue(&cli.OsExiter, func(code int) {
		if exitCode == -1 {
			exitCode = code // save the exit code once and then reset the writer (to simulate the exit)
			app.Writer, app.ErrWriter, cli.ErrWriter = io.Discard, io.Discard, io.Discard
		}
	})()
	err := cmd.RunMainApp(app, args...)
	return runResult{outBuf.String(), errBuf.String(), exitCode}, err
}

func TestCliCmd(t *testing.T) {
	workPath := t.TempDir()
	workEnv := map[string]string{"GITEA_WORK_DIR": workPath}
	otherWorkPath := filepath.Join(workPath, "other")
	config := filepath.Join(workPath, "app.ini")
	defaultWorkPath := filepath.Join(workPath, "mocked-work-path")
	defer setting.MockBuiltinPaths(defaultWorkPath, "", "")()

	expectedPaths := func(workPath, config string) string {
		customPath := filepath.Join(workPath, "custom")
		return makePathOutput(workPath, customPath, util.IfZero(config, filepath.Join(customPath, "conf/app.ini")))
	}

	cli.CommandHelpTemplate = "(command help template)"
	cli.RootCommandHelpTemplate = "(app help template)"
	cli.SubcommandHelpTemplate = "(subcommand help template)"

	cases := []struct {
		env  map[string]string
		cmds [][]string
		exp  string
	}{
		// help commands
		{
			cmds: [][]string{{"./gitea", "-h"}, {"./gitea", "help"}},
			exp:  "DEFAULT CONFIGURATION:",
		},
		{
			cmds: [][]string{
				{"./gitea", "-c", config, "-h"},
				{"./gitea", "-c", config, "help"},
				{"./gitea", "help", "-c", config},
				{"./gitea", "-c", config, "test-cmd", "-h"},
				{"./gitea", "test-cmd", "-c", config, "-h"},
				{"./gitea", "test-cmd", "-h", "-c", config},
				{"./gitea", "-c", config, "test-cmd", "help"},
				{"./gitea", "test-cmd", "-c", config, "help"},
				{"./gitea", "test-cmd", "help", "-c", config},
			},
			exp: "ConfigFile: " + config,
		},

		// parse paths
		{
			cmds: [][]string{{"./gitea", "test-cmd"}},
			exp:  expectedPaths(defaultWorkPath, ""),
		},
		{
			cmds: [][]string{{"./gitea", "-c", config, "test-cmd"}, {"./gitea", "test-cmd", "-c", config}},
			exp:  expectedPaths(defaultWorkPath, config),
		},
		{
			env:  workEnv,
			cmds: [][]string{{"./gitea", "test-cmd"}},
			exp:  expectedPaths(workPath, ""),
		},
		{
			env:  workEnv,
			cmds: [][]string{{"./gitea", "test-cmd", "--work-path", otherWorkPath}},
			exp:  expectedPaths(otherWorkPath, ""),
		},
		{
			env:  workEnv,
			cmds: [][]string{{"./gitea", "test-cmd", "--config", config}},
			exp:  expectedPaths(workPath, config),
		},
	}

	for _, c := range cases {
		for _, args := range c.cmds {
			command := strings.ReplaceAll(strings.Join(args, " "), workPath, "work")
			t.Run(command, func(t *testing.T) {
				app := newTestApp(cli.Command{
					Action: func(ctx context.Context, cmd *cli.Command) error {
						_, _ = fmt.Fprint(cmd.Root().Writer, makePathOutput(setting.AppWorkPath, setting.CustomPath, setting.CustomConf))
						return nil
					},
				})
				for k, v := range c.env {
					t.Setenv(k, v)
				}
				r, err := runTestApp(app, args...)
				assert.NoError(t, err, command)
				assert.NotEmpty(t, c.exp, command)
				if !assert.Contains(t, r.Stdout, c.exp, command) {
					t.Log("Full output:\n" + r.Stdout)
					t.Log("Expected:\n" + c.exp)
				}
			})
		}
	}
}

func TestCliCmdError(t *testing.T) {
	app := newTestApp(cli.Command{Action: func(ctx context.Context, cmd *cli.Command) error { return errors.New("normal error") }})
	r, err := runTestApp(app, "./gitea", "test-cmd")
	assert.Error(t, err)
	assert.Equal(t, 1, r.ExitCode)
	assert.Empty(t, r.Stdout)
	assert.Equal(t, "Command error: normal error\n", r.Stderr)

	app = newTestApp(cli.Command{Action: func(ctx context.Context, cmd *cli.Command) error { return cli.Exit("exit error", 2) }})
	r, err = runTestApp(app, "./gitea", "test-cmd")
	assert.Error(t, err)
	assert.Equal(t, 2, r.ExitCode)
	assert.Empty(t, r.Stdout)
	assert.Equal(t, "exit error\n", r.Stderr)

	app = newTestApp(cli.Command{Action: func(ctx context.Context, cmd *cli.Command) error { return nil }})
	r, err = runTestApp(app, "./gitea", "test-cmd", "--no-such")
	assert.Error(t, err)
	assert.Equal(t, 1, r.ExitCode)
	assert.Empty(t, r.Stdout)
	assert.Equal(t, "Incorrect Usage: flag provided but not defined: -no-such\n", r.Stderr)

	app = newTestApp(cli.Command{Action: func(ctx context.Context, cmd *cli.Command) error { return nil }})
	r, err = runTestApp(app, "./gitea", "test-cmd")
	assert.NoError(t, err)
	assert.Equal(t, -1, r.ExitCode) // the cli.OsExiter is not called
	assert.Empty(t, r.Stdout)
	assert.Empty(t, r.Stderr)
}

func TestCliCmdBefore(t *testing.T) {
	ctxNew := context.WithValue(context.Background(), any("key"), "value")
	configValues := map[string]string{}
	configDir := t.TempDir()
	previousConfig := filepath.Join(configDir, "before.ini")
	defer test.MockVariableValue(&setting.CustomConf, previousConfig)()
	config := filepath.Join(configDir, "app.ini")
	var actionCtx context.Context
	app := newTestApp(cli.Command{
		Before: func(context.Context, *cli.Command) (context.Context, error) {
			configValues["before"] = setting.CustomConf
			return ctxNew, nil
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			configValues["action"] = setting.CustomConf
			actionCtx = ctx
			return nil
		},
	})
	_, err := runTestApp(app, "./gitea", "--config", config, "test-cmd")
	assert.NoError(t, err)
	assert.Equal(t, ctxNew, actionCtx)
	assert.Equal(t, previousConfig, configValues["before"], "BeforeFunc must be called before preparing config")
	assert.Equal(t, config, configValues["action"])
}

func TestCliCmdCompletion(t *testing.T) {
	app := newTestApp(cli.Command{
		Action: func(ctx context.Context, cmd *cli.Command) error { return nil },
	})
	res, err := runTestApp(app, "./gitea", "completion", "bash", "--nonexist")
	assert.Error(t, err)
	assert.Equal(t, 1, res.ExitCode)
	assert.Equal(t, "", res.Stdout)
	assert.Equal(t, "Incorrect Usage: flag provided but not defined: -nonexist\n", res.Stderr)
}
