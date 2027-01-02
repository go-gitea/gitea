// Copyright 2027 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"net/http"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

func TestSetGitHTTPWWWAuthenticate(t *testing.T) {
	t.Run("OAuth2Enabled", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2.Enabled, true)()
		header := http.Header{}
		setGitHTTPWWWAuthenticate(header)
		assert.Equal(t, []string{
			`Basic realm="Gitea"`,
			`Bearer realm="Gitea"`,
		}, header.Values("WWW-Authenticate"))
	})

	t.Run("OAuth2Disabled", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2.Enabled, false)()
		header := http.Header{}
		setGitHTTPWWWAuthenticate(header)
		assert.Equal(t, []string{
			`Basic realm="Gitea (Basic Auth)"`,
			`Bearer realm="Gitea"`,
		}, header.Values("WWW-Authenticate"))
	})
}
