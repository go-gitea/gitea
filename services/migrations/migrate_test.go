// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"

	"github.com/google/go-github/v93/github"
	"github.com/stretchr/testify/assert"
)

func TestIsAuthenticationError(t *testing.T) {
	errDummy := errors.New("dummy")
	cases := []struct {
		name string
		want bool
		err  error
	}{
		{"git authentication failed", true, gitcmd.NewRunStdError(errDummy, "fatal: Authentication failed for 'https://host/repo.git/'")},
		{"git could not read username", true, fmt.Errorf("%w", gitcmd.NewRunStdError(errDummy, "fatal: could not read Username for 'https://host'"))},
		{"github unauthorized", true, util.SanitizeErrorCredentialURLs(&github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusUnauthorized}})},
		{"github other", false, &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusNotFound}}},
		{"github nil response", false, &github.ErrorResponse{}},
		{"bitbucket server unauthorized", true, fmt.Errorf("wrapped: %w", &bbsStatusError{Status: http.StatusUnauthorized})},
		{"bitbucket server forbidden", true, &bbsStatusError{Status: http.StatusForbidden}},
		{"bitbucket server not found", false, &bbsStatusError{Status: http.StatusNotFound}},
		{"unrelated error", false, errDummy},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, IsAuthenticationError(c.err))
		})
	}
}

func TestMigrateWhiteBlocklist(t *testing.T) {
	defer test.MockVariableValue(&setting.Migrations.AllowedHostList, "")()
	defer test.MockVariableValue(&setting.Migrations.BlockedHostList, "8.8.4.4")()
	assert.NoError(t, IsMigrateURLAllowed("https://8.8.8.8/go-gitea/gitea.git"))
	assert.Error(t, IsMigrateURLAllowed("https://8.8.4.4/go-gitea/gitea.git"))
	assert.Error(t, IsMigrateURLAllowed("https://[64:ff9b::a9fe:a9fe]/go-gitea/gitea.git"))

	for _, addr := range []string{"/tmp", "file:///tmp", "relative/path"} {
		assert.ErrorAs(t, IsMigrateURLAllowed(addr), new(*git.ErrInvalidCloneAddr), addr)
	}
}
