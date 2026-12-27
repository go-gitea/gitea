// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/doctor"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

func TestDoctorRun(t *testing.T) {
	doctor.Register(&doctor.Check{
		Title: "Test Check",
		Name:  "test-check",
		Run:   func(ctx context.Context, logger log.Logger, autofix bool) error { return nil },

		SkipDatabaseInitialization: true,
	})
	app := &cli.Command{
		Commands: []*cli.Command{newDoctorCheckCommand()},
	}
	err := app.Run(t.Context(), []string{"./gitea", "check", "--run", "test-check"})
	assert.NoError(t, err)
	err = app.Run(t.Context(), []string{"./gitea", "check", "--run", "no-such"})
	assert.ErrorContains(t, err, `unknown checks: "no-such"`)
	err = app.Run(t.Context(), []string{"./gitea", "check", "--run", "test-check,no-such"})
	assert.ErrorContains(t, err, `unknown checks: "no-such"`)
}

func TestDoctorLogFile(t *testing.T) {
	defer test.MockVariableValue(&doctor.Checks, []*doctor.Check{{
		Name: "test-log",
		Run: func(context.Context, log.Logger, bool) error {
			log.Debug("details")
			log.Warn("problem")
			return nil
		},
		SkipDatabaseInitialization: true,
	}})()
	defer test.MockVariableValue(&setting.InstallLock, false)()
	for _, tc := range []struct {
		flag             string
		details, problem bool
	}{
		{"", true, true},
		{"--verbose", true, true},
		{"--quiet", false, true},
		{"--log-level=error", false, false},
	} {
		logFile := filepath.Join(t.TempDir(), "doctor.log")
		app := NewMainApp(AppVersion{})
		app.Commands = []*cli.Command{newDoctorCheckCommand()}
		args := []string{"./gitea", "check", "--run", "test-log", "--log-file", logFile}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		require.NoError(t, app.Run(t.Context(), args))
		log.SetupStderrLogger(log.DEFAULT, "console-stderr", log.INFO) // it closes the log file
		content, err := os.ReadFile(logFile)
		require.NoError(t, err)
		assert.Equal(t, tc.details, strings.Contains(string(content), "details"), "flag: %s", tc.flag)
		assert.Equal(t, tc.problem, strings.Contains(string(content), "problem"), "flag: %s", tc.flag)
	}
}
