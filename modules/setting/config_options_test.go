// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"os"
	"regexp"
	"testing"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestExampleConfig checks the example values and the sections which are not generated
func TestExampleConfig(t *testing.T) {
	defer test.MockVariableValue(&CfgProvider)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	defer test.MockVariableValue(&AppWorkPath, t.TempDir())()
	defer test.MockVariableValue(&StaticRootPath, "")()

	content, err := os.ReadFile("../../custom/conf/app.example.ini")
	require.NoError(t, err)
	example := regexp.MustCompile(`(?m)^; ?(\[[\w.-]+\]|[A-Za-z][\w.-]* *=)`).ReplaceAllString(string(content), "$1")
	example = regexp.MustCompile(`(?m)^\w+_URI *= *file:.*$`).ReplaceAllString(example, "") // the files don't exist

	CfgProvider, err = NewConfigProviderFromData(example)
	require.NoError(t, err)
	require.NoError(t, loadCommonSettingsFrom(CfgProvider))
	validateLogSettings(CfgProvider)
	loadSettings()
	for _, problem := range StartupProblems {
		assert.Contains(t, problem.Message, "but it only takes effect until the option is saved in admin panel")
	}
}

func startupProblemMessages() (messages []string) {
	for _, problem := range StartupProblems {
		messages = append(messages, problem.Message)
	}
	return messages
}

func TestReportUnknownOptions(t *testing.T) {
	defer test.MockVariableValue(&StartupProblems, nil)()
	cfg, err := NewConfigProviderFromData(`
[server]
HTTPPORT = 1%(MY_PORT)s
MY_PORT = 1
DISABLE_REGISTRATION = true
[service.sub]
ENABLED = true
[sever]
HTTP_PORT = 1
[storage.my]
S3_BUCKET = x
[cron.task]
SCHEDULE = %(MY_SCHEDULE)s
MY_SCHEDULE = x
sche_dule = x
[cron.removed]
`)
	require.NoError(t, err)
	mustMapSetting(cfg, "server", &struct {
		HTTPPort int `ini:"HTTP_PORT"`
	}{})
	mustMapSetting(cfg, "service", &struct{ DisableRegistration bool }{})
	mustMapSetting(cfg, "service.sub.subsub", &struct{ Enabled bool }{}) // it inherits the option
	p, ok := cfg.(*iniConfigProvider)
	require.True(t, ok)
	p.reportUnknownOptions()
	getCronSettings(cfg, "task", &struct{ Schedule string }{})
	p.checkCronSections(func(name string) bool { return name == "task" })

	assert.Equal(t, []string{
		"Unknown config option `[server].HTTPPORT` in line 3, it has no effect, did you mean `[server].HTTP_PORT`?",
		"Unknown config option `[server].DISABLE_REGISTRATION` in line 5, it has no effect, did you mean `[service].DISABLE_REGISTRATION`?",
		"Unknown config section `[sever]`, it has no effect",
		"Unknown config option `[cron.task].sche_dule` in line 15, it has no effect, did you mean `[cron.task].SCHEDULE`?",
		"Config section [cron.removed] doesn't match any available cron task and is ignored",
	}, startupProblemMessages())
}
