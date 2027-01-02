// Copyright 2027 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"path/filepath"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetPort(t *testing.T) {
	defer test.MockVariableValue(&setting.CfgProvider)()
	defer test.MockVariableValue(&setting.AppURL)()
	defer test.MockVariableValue(&setting.Protocol, setting.HTTP)()
	defer test.MockVariableValue(&setting.HTTPAddr)()
	defer test.MockVariableValue(&setting.HTTPPort, "3000")()

	for addr, localURL := range map[string]string{
		"0.0.0.0":   "http://localhost:3001/",
		"127.0.0.1": "http://127.0.0.1:3001/",
		"::":        "http://[::]:3001/",
	} {
		configFile := filepath.Join(t.TempDir(), "app.ini")
		var err error
		setting.CfgProvider, err = setting.NewConfigProviderFromFile(configFile)
		require.NoError(t, err)
		setting.HTTPAddr = addr
		require.NoError(t, setPort("3001"))

		saved, err := setting.NewConfigProviderFromFile(configFile)
		require.NoError(t, err)
		assert.Equal(t, localURL, saved.Section("server").Key("LOCAL_ROOT_URL").String())
	}
}
