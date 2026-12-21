// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cron

import (
	"os"
	"regexp"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestExampleConfig keeps the [cron.*] sections of app.example.ini in sync with the tasks and defaults in the code
func TestExampleConfig(t *testing.T) {
	defer test.MockVariableValue(&setting.CfgProvider)()
	defer test.MockVariableValue(&setting.StartupProblems, nil)()
	defer test.MockVariableValue(&setting.Repository.DisableMigrations, false)()
	defer test.MockVariableValue(&setting.Mirror.Enabled, true)()
	defer test.MockVariableValue(&setting.Packages.Enabled, true)()
	defer test.MockVariableValue(&setting.Actions.Enabled, true)()
	defer test.MockVariableValue(&setting.LFS.StartServer, true)()
	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()
	defer test.MockVariableValue(&setting.Audit.RetentionDays, 30)()
	defer test.MockVariableValue(&setting.Service.ActiveCodeLives, 180)()
	defer unregisterTasks()

	load := func(content string) map[string]Config {
		var err error
		setting.CfgProvider, err = setting.NewConfigProviderFromData(content)
		require.NoError(t, err)
		unregisterTasks()
		registerTasks()
		configs := map[string]Config{}
		for _, task := range tasks {
			configs[task.Name] = task.config
		}
		return configs
	}

	content, err := os.ReadFile("../../custom/conf/app.example.ini")
	require.NoError(t, err)
	example := regexp.MustCompile(`(?m)^; ?(\[[\w.-]+\]|[A-Za-z][\w.-]* *=)`).ReplaceAllString(string(content), "$1")
	documented := load(example)
	assert.Empty(t, setting.StartupProblems)
	exampleCfg := setting.CfgProvider

	defaults := load("")
	for name, config := range defaults {
		_, err := exampleCfg.GetSection("cron." + name)
		assert.NoError(t, err)
		assert.Equal(t, config, documented[name], "app.example.ini has other values for [cron.%s] than the code", name)
	}
	for _, sec := range exampleCfg.Section("cron").ChildSections() {
		assert.Contains(t, defaults, sec.Name()[len("cron."):])
	}
}
