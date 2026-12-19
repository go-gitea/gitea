// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"strings"
	"testing"

	"gitea.dev/tests"
)

func TestPagesActionsDeploymentAPI(t *testing.T) {
	defer tests.PrepareTestEnv(t, 1)()
	const taskToken = "8061e833a55f6fc0157c98b883e91fcfeeb1a71a"
	const deploymentURL = "/api/v1/repos/user5/repo4/pages/deployments"

	request := NewRequestWithJSON(t, "POST", deploymentURL, map[string]any{
		"artifact_id": 42, "pages_build_version": "commit-sha", "oidc_token": "invalid-token",
	})
	MakeRequest(t, request.AddTokenAuth(taskToken), http.StatusForbidden)
	MakeRequest(t, NewRequest(t, "GET", deploymentURL+"/invalid").AddTokenAuth(taskToken), http.StatusBadRequest)
	MakeRequest(t, NewRequest(t, "POST", deploymentURL+"/"+strings.Repeat("a", 64)+"/cancel").AddTokenAuth(taskToken), http.StatusNoContent)
}
