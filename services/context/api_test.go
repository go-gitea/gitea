// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package context

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"gitea.dev/modules/setting"

	"github.com/stretchr/testify/assert"
)

func TestAPIErrorUnauthorizedSetsWWWAuthenticate(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs", nil)
	resp := httptest.NewRecorder()
	ctx := &APIContext{Base: NewBaseContextForTest(t, resp, req)}

	ctx.APIError(http.StatusUnauthorized, "token is required")
	assert.Equal(t, http.StatusUnauthorized, resp.Code)
	assert.Equal(t, `Basic realm="Gitea API"`, resp.Header().Get("WWW-Authenticate"))

	resp.Header().Set("WWW-Authenticate", `Bearer realm="Gitea OAuth2"`)
	ctx.APIError(http.StatusUnauthorized, "token is required")
	assert.Equal(t, `Bearer realm="Gitea OAuth2"`, resp.Header().Get("WWW-Authenticate"))

	resp2 := httptest.NewRecorder()
	ctx2 := &APIContext{Base: NewBaseContextForTest(t, resp2, req)}
	ctx2.APIError(http.StatusForbidden, "forbidden")
	assert.Empty(t, resp2.Header().Get("WWW-Authenticate"))
}

func TestGenAPILinks(t *testing.T) {
	setting.AppURL = "http://localhost:3000/"
	kases := map[string][]string{
		"api/v1/repos/jerrykan/example-repo/issues?state=all": {
			`<http://localhost:3000/api/v1/repos/jerrykan/example-repo/issues?page=2&state=all>; rel="next"`,
			`<http://localhost:3000/api/v1/repos/jerrykan/example-repo/issues?page=5&state=all>; rel="last"`,
		},
		"api/v1/repos/jerrykan/example-repo/issues?state=all&page=1": {
			`<http://localhost:3000/api/v1/repos/jerrykan/example-repo/issues?page=2&state=all>; rel="next"`,
			`<http://localhost:3000/api/v1/repos/jerrykan/example-repo/issues?page=5&state=all>; rel="last"`,
		},
		"api/v1/repos/jerrykan/example-repo/issues?state=all&page=2": {
			`<http://localhost:3000/api/v1/repos/jerrykan/example-repo/issues?page=3&state=all>; rel="next"`,
			`<http://localhost:3000/api/v1/repos/jerrykan/example-repo/issues?page=5&state=all>; rel="last"`,
			`<http://localhost:3000/api/v1/repos/jerrykan/example-repo/issues?page=1&state=all>; rel="first"`,
			`<http://localhost:3000/api/v1/repos/jerrykan/example-repo/issues?page=1&state=all>; rel="prev"`,
		},
		"api/v1/repos/jerrykan/example-repo/issues?state=all&page=5": {
			`<http://localhost:3000/api/v1/repos/jerrykan/example-repo/issues?page=1&state=all>; rel="first"`,
			`<http://localhost:3000/api/v1/repos/jerrykan/example-repo/issues?page=4&state=all>; rel="prev"`,
		},
	}

	for req, response := range kases {
		u, err := url.Parse(setting.AppURL + req)
		assert.NoError(t, err)

		p := u.Query().Get("page")
		curPage, _ := strconv.Atoi(p)

		links := genAPILinks(u, 100, 20, curPage)

		assert.Equal(t, links, response)
	}
}
