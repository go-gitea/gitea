// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"os"
	"strings"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/require"
)

func TestConfigEdit(t *testing.T) {
	tmpDir := t.TempDir()
	configOld := tmpDir + "/app-old.ini"
	configTemplate := tmpDir + "/app-template.ini"
	_ = os.WriteFile(configOld, []byte(`
[sec]
k1=v1
k2=v2
`), os.ModePerm)

	_ = os.WriteFile(configTemplate, []byte(`
[sec]
k1=in-template

[sec2]
k3=v3
`), os.ModePerm)

	t.Setenv("GITEA__EnV__KeY", "val")

	t.Run("OutputToNewWithEnv", func(t *testing.T) {
		configNew := tmpDir + "/app-new.ini"
		err := NewMainApp(AppVersion{}).Run(t.Context(), []string{
			"./gitea", "--config", configOld,
			"config", "edit-ini",
			"--apply-env",
			"--config-keep-keys", configTemplate,
			"--out", configNew,
		})
		require.NoError(t, err)

		// "k1" old value is kept because its key is in the template
		// "k2" is removed because it isn't in the template
		// "k3" isn't in new config because it isn't in the old config
		// [env] is applied from environment variable
		data, _ := os.ReadFile(configNew)
		require.Equal(t, `
[sec]
k1=v1

[env]
KeY = val
`, string(data))
	})

	t.Run("OutputToExisting(environment-to-ini)", func(t *testing.T) {
		// the legacy "environment-to-ini" (now a wrapper script) behavior:
		// if no "--out", then "--in-place" must be used to overwrite the existing "--config" file
		err := NewMainApp(AppVersion{}).Run(t.Context(), []string{
			"./gitea", "config", "edit-ini",
			"--apply-env",
			"--config", configOld,
		})
		require.ErrorContains(t, err, "either --in-place or --out must be specified")

		// simulate the "environment-to-ini" behavior with "--in-place"
		err = NewMainApp(AppVersion{}).Run(t.Context(), []string{
			"./gitea", "config", "edit-ini",
			"--in-place",
			"--apply-env",
			"--config", configOld,
		})
		require.NoError(t, err)

		data, _ := os.ReadFile(configOld)
		require.Equal(t, `
[sec]
k1=v1
k2=v2

[env]
KeY = val
`, string(data))
	})
}

func TestConfigValidate(t *testing.T) {
	validate := func(content string, args ...string) (string, error) {
		conf := t.TempDir() + "/app.ini"
		require.NoError(t, os.WriteFile(conf, []byte(content), 0o600))
		defer test.MockVariableValue(&setting.StartupProblems, nil)()
		defer test.MockVariableValue(&setting.InstallLock, false)()
		var out strings.Builder
		app := NewMainApp(AppVersion{})
		app.Writer = &out
		err := app.Run(t.Context(), append([]string{"./gitea", "--config", conf, "config", "validate"}, args...))
		saved, _ := os.ReadFile(conf)
		require.Equal(t, content, string(saved))
		return out.String(), err
	}

	out, err := validate("[service]\nDISABLE_REGISTRATION = ture\n")
	require.ErrorContains(t, err, "has 1 errors and 0 warnings")
	require.Contains(t, out, "error: Invalid config option `[service].DISABLE_REGISTRATION`: \"ture\"")

	out, err = validate("[audit]\nRECORD_OUTPUT = databse\n")
	require.ErrorContains(t, err, "has 1 errors and 0 warnings")
	require.Contains(t, out, "error: Invalid [audit].RECORD_OUTPUT")

	out, err = validate("[database]\nDB_TYPE = foo\n[log]\nMODE = console, fiel\n[oauth2]\nJWT_SECRET = short\n[queue.mail]\nTYPE = nope\n[queue.mirror]\nTYPE = persistable-channel\n")
	require.ErrorContains(t, err, "has 4 errors and 0 warnings")
	require.Contains(t, out, "[database].DB_TYPE")
	require.Contains(t, out, "[log.fiel]")
	require.Contains(t, out, "[oauth2].JWT_SECRET")
	require.Contains(t, out, "[queue.mail].TYPE")

	deprecated := "[server]\nLFS_CONTENT_PATH = x\n"
	out, err = validate(deprecated)
	require.NoError(t, err)
	require.Contains(t, out, "warn: Deprecation: config option `[server].LFS_CONTENT_PATH`")
	_, err = validate(deprecated, "--strict")
	require.ErrorContains(t, err, "has 0 errors and 1 warnings")

	out, err = validate("[service]\nDISABLE_REGISTRATOIN = true\nHTTP_PORT = 1\n[cron.update_mirrors]\nSCHEDUEL = @daily\n")
	require.NoError(t, err)
	require.Contains(t, out, "warn: Unknown config option `[service].DISABLE_REGISTRATOIN` in line 2")
	require.Contains(t, out, "did you mean `[server].HTTP_PORT`?")
	require.Contains(t, out, "warn: Unknown config option `[cron.update_mirrors].SCHEDUEL`")

	_, err = validate("RUN_USER = other-user\n[security]\nINSTALL_LOCK = true\n")
	require.NoError(t, err)

	_, err = validate("[server]\nLFS_START_SERVER = true\n[security]\nINSTALL_LOCK = true\n")
	require.NoError(t, err)
}
