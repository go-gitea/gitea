// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	"gitea.dev/models/system"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/setting/config"
	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminConfig(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	session := loginUser(t, "user1")

	t.Run("ConfigPage", func(t *testing.T) {
		req := NewRequest(t, "GET", "/-/admin/config")
		resp := session.MakeRequest(t, req, http.StatusOK)
		assert.True(t, test.IsNormalPageCompleted(resp.Body.String()))
	})

	t.Run("StartupProblemsAlert", func(t *testing.T) {
		problems := []string{"startup-problem-1", "startup-problem-2", "startup-problem-3"}
		defer test.MockVariableValue(&setting.StartupProblems, problems)()

		// the result of "send test mail" must still be visible when there are startup problems
		req := NewRequestWithValues(t, "POST", "/-/admin/config/test_mail", map[string]string{
			"email": "test-startup-problems@example.com",
		})
		session.MakeRequest(t, req, http.StatusSeeOther)

		req = NewRequest(t, "GET", "/-/admin/config")
		resp := session.MakeRequest(t, req, http.StatusOK)
		htmlDoc := NewHTMLParser(t, resp.Body)
		assert.Contains(t, htmlDoc.doc.Find(".flash-message").Text(), "test-startup-problems@example.com")

		// all startup problems are shown, with a link to the self-check page
		alert := htmlDoc.doc.Find(".admin-startup-problems")
		assert.Equal(t, 1, alert.Length())
		assert.GreaterOrEqual(t, alert.Find("li").Length(), len(problems))
		for _, problem := range problems {
			assert.Contains(t, alert.Text(), problem)
		}
		assert.Equal(t, 1, alert.Find(`a[href$="/-/admin/self_check"]`).Length())

		// the dashboard shows the problems too, the self-check page lists them in its own way
		req = NewRequest(t, "GET", "/-/admin")
		resp = session.MakeRequest(t, req, http.StatusOK)
		assert.GreaterOrEqual(t, NewHTMLParser(t, resp.Body).doc.Find(".admin-startup-problems li").Length(), len(problems))

		req = NewRequest(t, "GET", "/-/admin/self_check")
		resp = session.MakeRequest(t, req, http.StatusOK)
		assert.Equal(t, 0, NewHTMLParser(t, resp.Body).doc.Find(".admin-startup-problems").Length())
	})

	t.Run("OpenEditorWithApps", func(t *testing.T) {
		cfg := setting.Config().Repository.OpenWithEditorApps

		t.Run("Default", func(t *testing.T) {
			editorApps := cfg.Value(t.Context())
			assert.Len(t, editorApps, 3)
			assert.False(t, cfg.HasValue(t.Context()))
		})

		t.Run("EmptyAsDefault", func(t *testing.T) {
			require.NoError(t, system.SetSettings(t.Context(), map[string]string{cfg.DynKey(): "[]"}))
			config.GetDynGetter().InvalidateCache()

			editorApps := cfg.Value(t.Context())
			assert.Len(t, editorApps, 3)
			assert.False(t, cfg.HasValue(t.Context()))
		})

		t.Run("SingleItem", func(t *testing.T) {
			require.NoError(t, system.SetSettings(t.Context(), map[string]string{cfg.DynKey(): "[{}]"}))
			config.GetDynGetter().InvalidateCache()

			editorApps := cfg.Value(t.Context())
			assert.Len(t, editorApps, 1)
			assert.True(t, cfg.HasValue(t.Context()))
		})

		t.Run("ManualSet", func(t *testing.T) {
			req := NewRequestWithValues(t, "POST", "/-/admin/config", map[string]string{
				"key":   "repository.open-with.editor-apps",
				"value": `[{"DisplayName":"app-name","OpenURL":"my-app:?u={url}"}]`,
			})
			session.MakeRequest(t, req, http.StatusOK)
			editorApps := cfg.Value(t.Context())
			assert.Len(t, editorApps, 1)
			assert.Equal(t, "app-name", editorApps[0].DisplayName)
			assert.Equal(t, "my-app:?u={url}", editorApps[0].OpenURL)
			assert.True(t, cfg.HasValue(t.Context()))
		})
	})

	t.Run("InstanceWebBanner", func(t *testing.T) {
		banner, rev1, has := setting.Config().Instance.WebBanner.ValueRevision(t.Context())
		assert.False(t, has)
		assert.Equal(t, setting.WebBannerType{}, banner)

		req := NewRequestWithValues(t, "POST", "/-/admin/config", map[string]string{
			"key":   "instance.web_banner",
			"value": `{"DisplayEnabled":true,"ContentMessage":"test-msg","StartTimeUnix":123,"EndTimeUnix":456}`,
		})
		session.MakeRequest(t, req, http.StatusOK)
		banner, rev2, has := setting.Config().Instance.WebBanner.ValueRevision(t.Context())
		assert.NotEqual(t, rev1, rev2)
		assert.True(t, has)
		assert.Equal(t, setting.WebBannerType{
			DisplayEnabled: true,
			ContentMessage: "test-msg",
			StartTimeUnix:  123,
			EndTimeUnix:    456,
		}, banner)
	})
}
