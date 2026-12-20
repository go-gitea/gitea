// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package install

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/contexttest"
	"gitea.dev/services/forms"

	"github.com/stretchr/testify/assert"
)

func TestRoutes(t *testing.T) {
	r := Routes()
	assert.NotNil(t, r)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	r.ServeHTTP(w, req)
	assert.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), `class="page-content install"`)

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/no-such", nil)
	r.ServeHTTP(w, req)
	assert.Equal(t, 404, w.Code)

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/assets/img/gitea.svg", nil)
	r.ServeHTTP(w, req)
	assert.Equal(t, 200, w.Code)
}

func TestMain(m *testing.M) {
	setting.SetupGiteaTestEnv()
	os.Exit(m.Run())
}

func TestFillInstallConfig(t *testing.T) {
	ctx, _ := contexttest.MockContext(t, "/")
	t.Run("WithEnv", func(t *testing.T) {
		f := &forms.InstallForm{AppName: "TestAppName"}
		cfg := fillInstallConfig(ctx, []string{
			"GITEA__OAUTH2__JWT_SECRET_URI=any",
			"GITEA____APP_NAME=EnvAppName",
		}, f)
		assert.Equal(t, "EnvAppName", cfg.Section("").Key("APP_NAME").String())
		assert.Empty(t, cfg.Section("oauth2").Key("JWT_SECRET").String())
		assert.Equal(t, "any", cfg.Section("oauth2").Key("JWT_SECRET_URI").String())
	})
	t.Run("NoEnv", func(t *testing.T) {
		f := &forms.InstallForm{AppName: "TestAppName"}
		cfg := fillInstallConfig(ctx, []string{}, f)
		assert.Equal(t, "TestAppName", cfg.Section("").Key("APP_NAME").String())
		assert.NotEmpty(t, cfg.Section("oauth2").Key("JWT_SECRET").String())
		assert.Empty(t, cfg.Section("oauth2").Key("JWT_SECRET_URI").String())
	})
	t.Run("CleanUp", func(t *testing.T) {
		tmpFile := t.TempDir() + "/test.ini"
		f := &forms.InstallForm{AppName: "foo\x00\r\nbar"}
		cfg := fillInstallConfig(ctx, []string{}, f)
		err := cfg.SaveTo(tmpFile)
		assert.NoError(t, err)
		ini, err := setting.NewConfigProviderFromFile(tmpFile)
		assert.NoError(t, err)
		assert.Equal(t, `foo   bar`, ini.Section("").Key("APP_NAME").String())
	})
}

func TestPostInstallTargetURL(t *testing.T) {
	defer test.MockVariableValue(&setting.AppURL, "http://gitea.example.com:8080/sub/")()
	defer test.MockVariableValue(&setting.AppSubURL, "/sub")()

	// listen port unchanged: stay on the current origin
	assert.Equal(t, "/sub/user/login", postInstallTargetURL(true, false))
	assert.Equal(t, "/sub/user/sign_up", postInstallTargetURL(false, false))

	// listen port changed: the install server's origin won't serve Gitea anymore, use ROOT_URL
	assert.Equal(t, "http://gitea.example.com:8080/sub/user/login", postInstallTargetURL(true, true))
	assert.Equal(t, "http://gitea.example.com:8080/sub/user/sign_up", postInstallTargetURL(false, true))
}
