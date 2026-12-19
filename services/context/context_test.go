// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package context

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gitea.dev/modules/json"
	"gitea.dev/modules/reqctx"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServerErrorFetchActionRespondsJSON(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "/", nil)
	req.Header.Add("X-Gitea-Fetch-Action", "1")
	resp := httptest.NewRecorder()
	ctx := NewWebContext(NewBaseContextForTest(t, resp, req), nil, nil)
	ctx.ServerErrorAuto(errors.New("boom"))
	assert.Equal(t, http.StatusInternalServerError, resp.Code)
	assert.Contains(t, resp.Header().Get("Content-Type"), "application/json")
	assert.JSONEq(t, `{"errorMessage":"internal server error, error: boom","renderFormat":"text"}`, resp.Body.String())
}

func TestRedirectToCurrentSite(t *testing.T) {
	defer test.MockVariableValue(&setting.AppURL, "http://localhost:3000/sub/")()
	defer test.MockVariableValue(&setting.AppSubURL, "/sub")()
	cases := []struct {
		location string
		want     string
	}{
		{"/", "/sub/"},
		{"http://localhost:3000/sub?k=v", "http://localhost:3000/sub?k=v"},
		{"http://other", "/sub/"},
	}
	for _, c := range cases {
		t.Run(c.location, func(t *testing.T) {
			req := &http.Request{URL: &url.URL{Path: "/"}}
			resp := httptest.NewRecorder()
			base := NewBaseContextForTest(t, resp, req)
			ctx := NewWebContext(base, nil, nil)
			ctx.RedirectToCurrentSite(c.location)
			redirect := test.RedirectURL(resp)
			assert.Equal(t, c.want, redirect)
		})
	}
}

func TestAppFullLink(t *testing.T) {
	defer test.MockVariableValue(&setting.AppURL, "https://gitea.example.com/sub/")()
	defer test.MockVariableValue(&setting.AppSubURL, "/sub")()
	defer test.MockVariableValue(&setting.PublicURLDetection, setting.PublicURLNever)()

	req := httptest.NewRequest(http.MethodGet, "https://gitea.example.com/sub/", nil)
	tmplCtx := NewTemplateContext(reqctx.NewRequestContextForTest(t), req)

	assert.Equal(t, "https://gitea.example.com/sub", string(tmplCtx.AppFullLink()))
	assert.Equal(t, "https://gitea.example.com/sub/user/repo", string(tmplCtx.AppFullLink("user/repo")))
	assert.Equal(t, "https://gitea.example.com/sub/user/repo", string(tmplCtx.AppFullLink("/user/repo")))
}

func TestSiteManifestURL(t *testing.T) {
	tmplCtx := NewTemplateContext(reqctx.NewRequestContextForTest(t), nil)
	encoded, ok := strings.CutPrefix(string(tmplCtx.SiteManifestURL()), "data:application/manifest+json;base64,")
	require.True(t, ok)
	manifestJSON, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)

	var manifest struct {
		Display string `json:"display"`
	}
	require.NoError(t, json.Unmarshal(manifestJSON, &manifest))
	assert.Equal(t, "standalone", manifest.Display)
}

func TestHeadMetaContentSecurityPolicy(t *testing.T) {
	tmplCtx := NewTemplateContext(reqctx.NewRequestContextForTest(t), nil)
	nonce := tmplCtx.CspScriptNonce()
	assert.Equal(t, `<meta http-equiv="Content-Security-Policy" content="default-src * data: blob:;script-src * 'nonce-`+nonce+`';style-src * 'unsafe-inline';">`, string(tmplCtx.HeadMetaContentSecurityPolicy()))
	assert.False(t, strings.ContainsAny(WebContentSecurityPolicy(nonce), `"<>&`))
	defer test.MockVariableValue(&setting.Security.ContentSecurityPolicyGeneral, "unset")()
	assert.Empty(t, tmplCtx.HeadMetaContentSecurityPolicy())
}
