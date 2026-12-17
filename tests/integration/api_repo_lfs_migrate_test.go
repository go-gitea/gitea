// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

func TestAPIRepoLFSMigrateLocalEndpoint(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	token := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteRepository)
	opts := &api.MigrateRepoOptions{
		CloneAddr: "https://8.8.8.8/owner/repo.git",
		RepoName:  "lfs-test-endpoint",
		LFS:       true,
	}
	for _, endpoint := range []string{"./objects", setting.RepoRootPath, "/does/not/exist", "file://objects"} {
		opts.LFSEndpoint = endpoint
		req := NewRequestWithJSON(t, "POST", "/api/v1/repos/migrate", opts).AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusUnprocessableEntity)
		assert.Equal(t, "The provided URL protocol is not allowed, local paths are not supported.", DecodeJSON(t, resp, &api.APIError{}).Message, endpoint)
	}
}
