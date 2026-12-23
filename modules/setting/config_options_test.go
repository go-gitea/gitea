// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestExampleConfig keeps app.example.ini in sync with the options and defaults in the code
func TestExampleConfig(t *testing.T) {
	defer test.MockVariableValue(&CfgProvider)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	defer test.MockVariableValue(&AppWorkPath, t.TempDir())()
	defer test.MockVariableValue(&StaticRootPath, "")()

	content, err := os.ReadFile("../../custom/conf/app.example.ini")
	require.NoError(t, err)
	example := test.UncommentExampleConfig(content)
	example = regexp.MustCompile(`(?m)^\w+_URI *= *file:.*$`).ReplaceAllString(example, "") // the files don't exist

	load := func(content string) *iniConfigProvider {
		CfgProvider, err = NewConfigProviderFromData(content)
		require.NoError(t, err)
		require.NoError(t, loadCommonSettingsFrom(CfgProvider))
		validateLogSettings(CfgProvider)
		loadSettings()
		p, ok := CfgProvider.(*iniConfigProvider)
		require.True(t, ok)
		return p
	}
	documented := load(example)
	for _, problem := range StartupProblems {
		assert.Contains(t, problem.Message, "but it only takes effect until the option is saved in admin panel", "every option in app.example.ini must be known and valid")
	}

	normalize := func(val string) string {
		if d, err := time.ParseDuration(val); err == nil {
			return d.String()
		}
		return strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(filepath.ToSlash(val), filepath.ToSlash(AppWorkPath)+"/"), ", ", ","))
	}
	undocumented := regexp.MustCompile(`^\[(storage|attachment|lfs|avatar|repo-avatar|packages|actions\.artifacts|log\.console|queue\.task)\b` + // all of them have the same options
		`|^\[picture\]\.(REPOSITORY_)?AVATAR_STORAGE_TYPE$`) // replaced by other options
	otherDefault := map[string]string{
		"[database].CONN_MAX_LIFETIME": "3s", // only for MySQL
		"[log].MODE":                   "console/file/conn/...",
	}
	for k, v := range load("").options.Range {
		name, _ := k.(optionName)
		defaultVal, hasDefault := v.(string)
		if !hasDefault || undocumented.MatchString(name.String()) {
			continue
		}
		sec := documented.ini.Section(name[0])
		if !assert.True(t, sec != nil && sec.Key(name[1]) != nil, "%s is missing in app.example.ini", name) {
			continue
		}
		// an option without default value may have an example value, an empty value has an explanation of the default value
		val := sec.Key(name[1]).String()
		if val == "" || defaultVal == "" || val == otherDefault[name.String()] {
			continue
		}
		assert.Equal(t, normalize(defaultVal), normalize(val), "default value of %s in app.example.ini", name)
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
