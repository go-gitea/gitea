// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package conda

import (
	"compress/bzip2"
	"net/http"
	"net/http/httptest"
	"testing"

	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/json"
	"gitea.dev/services/context"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func TestEnumeratePackagesEmpty(t *testing.T) {
	unittest.PrepareTestEnv(t)

	type repoData struct {
		Info struct {
			Subdir string `json:"subdir"`
		} `json:"info"`
		Packages      map[string]any `json:"packages"`
		PackagesConda map[string]any `json:"packages.conda"`
		Removed       map[string]any `json:"removed"`
	}

	newCtx := func(t *testing.T, arch, filename string) (*context.Context, *httptest.ResponseRecorder) {
		t.Helper()
		ctx, resp := contexttest.MockContext(t, "/api/packages/user2/conda/"+arch+"/"+filename)
		ctx.Package = &context.Package{
			Owner: &user_model.User{ID: 2, Name: "user2"},
		}
		ctx.SetPathParam("architecture", arch)
		ctx.SetPathParam("filename", filename)
		return ctx, resp
	}

	t.Run("noarch json", func(t *testing.T) {
		ctx, resp := newCtx(t, "noarch", "repodata.json")
		EnumeratePackages(ctx)

		require.Equal(t, http.StatusOK, resp.Code)
		assert.Equal(t, "application/json", resp.Header().Get("Content-Type"))

		var rd repoData
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &rd))
		assert.Equal(t, "noarch", rd.Info.Subdir)
		assert.NotNil(t, rd.Packages)
		assert.Empty(t, rd.Packages)
		assert.NotNil(t, rd.PackagesConda)
		assert.Empty(t, rd.PackagesConda)
		assert.NotNil(t, rd.Removed)
		assert.Empty(t, rd.Removed)
	})

	t.Run("noarch bz2", func(t *testing.T) {
		ctx, resp := newCtx(t, "noarch", "repodata.json.bz2")
		EnumeratePackages(ctx)

		require.Equal(t, http.StatusOK, resp.Code)
		assert.Equal(t, "application/x-bzip2", resp.Header().Get("Content-Type"))

		var rd repoData
		require.NoError(t, json.NewDecoder(bzip2.NewReader(resp.Body)).Decode(&rd))
		assert.Equal(t, "noarch", rd.Info.Subdir)
		assert.Empty(t, rd.Packages)
		assert.Empty(t, rd.PackagesConda)
		assert.Empty(t, rd.Removed)
	})

	t.Run("non-noarch subdir returns 404", func(t *testing.T) {
		ctx, resp := newCtx(t, "linux-64", "repodata.json")
		EnumeratePackages(ctx)

		assert.Equal(t, http.StatusNotFound, resp.Code)
	})
}
