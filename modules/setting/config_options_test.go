// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"path/filepath"
	"testing"

	"gitea.dev/custom/conf"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestExampleConfig checks that all options in app.example.ini exist and have a valid value
func TestExampleConfig(t *testing.T) {
	defer test.MockVariableValue(&CfgProvider)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	defer test.MockVariableValue(&AppWorkPath, t.TempDir())()
	defer test.MockVariableValue(&StaticRootPath, "")()

	var err error
	CfgProvider, err = NewConfigProviderFromData(exampleOptionPattern.ReplaceAllString(conf.ExampleINI, "$1"))
	require.NoError(t, err)
	require.NoError(t, loadCommonSettingsFrom(CfgProvider))
	validateLogSettings(CfgProvider)
	loadSettings()
	for _, problem := range StartupProblems {
		assert.Contains(t, problem.Message, "Deprecation: ")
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

func TestExampleAnnotations(t *testing.T) {
	defer test.MockVariableValue(&StartupProblems, nil)()
	defer test.MockVariableValue(&AppDataPath, "/data")()

	cfg, err := NewConfigProviderFromData(`
[cache]
ADAPTER = other
[proxy]
PROXY_URL = http://user:password@[
[queue]
DATADIR = my-queues
[camo]
ALLWAYS = true
`)
	require.NoError(t, err)
	applyDeprecatedKeys(cfg)
	loadProxyFrom(cfg)
	cache := struct{ Adapter string }{"memory"}
	mustMapSetting(cfg, "cache", &cache)

	assert.Equal(t, "memory", cache.Adapter)
	assert.Empty(t, Proxy.ProxyURL)
	assert.Equal(t, filepath.ToSlash(filepath.Join("/data", "my-queues")), GetQueueSettings(cfg, "test").Datadir)
	assert.True(t, cfg.Section("camo").Key("ALWAYS").MustBool())
	assert.Equal(t, []string{
		"Deprecation: config option `[camo].ALLWAYS` present, please use `[camo].ALWAYS` instead",
		"Invalid config option `[proxy].PROXY_URL`: \"(hidden)\" is not a valid URL, using \"\" instead",
		"Invalid config option `[cache].ADAPTER`: \"other\" is not one of [\"memory\" \"redis\" \"memcache\" \"twoqueue\"], using \"memory\" instead",
	}, startupProblemMessages())

	for content, expected := range map[string]string{
		";;@enumm: a\n;A =":      "line 1: invalid annotation @enumm: \"a\"",
		";;@validation: b\n;A =": "line 1: unknown validation rule \"b\"",
		";;@enum: a\n\n;A =":     "line 2: the annotation above has no option",
		";[a]\n;A =\n;[a]\n;A =": "line 4: [a].A is listed twice",
	} {
		_, err := parseExampleConfig(content)
		assert.EqualError(t, err, expected)
	}
}
