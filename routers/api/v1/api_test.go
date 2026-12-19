// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v1

import (
	"net/http"
	"testing"

	user_model "gitea.dev/models/user"
	module_auth "gitea.dev/modules/auth"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/routers/common"
	codespace_service "gitea.dev/services/codespace"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSudoRejectsCodespaceToken(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
		set  func(header http.Header)
	}{
		{
			name: "query",
			path: "GET /api/v1/user?sudo=user2",
		},
		{
			name: "header",
			path: "GET /api/v1/user",
			set: func(header http.Header) {
				header.Set("Sudo", "user2")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := contexttest.MockAPIContext(t, tc.path)
			if tc.set != nil {
				tc.set(ctx.Req.Header)
			}
			ctx.IsSigned = true
			ctx.Doer = &user_model.User{ID: 1, Name: "admin", IsAdmin: true}
			ctx.GetData()[module_auth.CodespaceTokenAuthDataKey] = &codespace_service.GiteaTokenAuthSnapshot{RepoID: 1}

			sudo()(ctx)

			assert.Equal(t, http.StatusForbidden, ctx.Resp.WrittenStatus())
			assert.Equal(t, int64(1), ctx.Doer.ID)
		})
	}
}

func TestCodespaceTokenRouteGuard(t *testing.T) {
	for _, tc := range []struct {
		policy     string
		wantStatus int
	}{
		{codespaceTokenRoutePolicySelf, 0},
		{codespaceTokenRoutePolicyPublicInfo, 0},
		{codespaceTokenRoutePolicySignedArtifact, 0},
		{codespaceTokenRoutePolicyRepository, 0},
		{"", http.StatusForbidden},
	} {
		ctx, _ := contexttest.MockAPIContext(t, "GET /api/v1/repos/user2/repo1")
		ctx.Data[module_auth.CodespaceTokenAuthDataKey] = &codespace_service.GiteaTokenAuthSnapshot{RepoID: 1}
		if tc.policy != "" {
			ctx.Data[codespaceTokenRoutePolicyDataKey] = tc.policy
		}
		codespaceTokenRouteGuard(ctx)
		assert.Equal(t, tc.wantStatus, ctx.Resp.WrittenStatus(), "policy %q", tc.policy)
	}
}

func TestSignedArtifactRouteSkipsRegularAPIAuth(t *testing.T) {
	ctx, _ := contexttest.MockAPIContext(t, "GET /api/v1/repos/user2/repo1/actions/artifacts/1/zip/raw")
	ctx.Req.Header.Set("Authorization", "Bearer gcs_invalid")
	ctx.GetData()[codespaceTokenRoutePolicyDataKey] = codespaceTokenRoutePolicySignedArtifact

	apiAuth(buildAuthGroup())(ctx)
	assert.Equal(t, 0, ctx.Resp.WrittenStatus())
	assert.Nil(t, ctx.Doer)

	verifyAuthWithOptionsAPI(&common.VerifyOptions{SignInRequired: true})(ctx)
	assert.Equal(t, 0, ctx.Resp.WrittenStatus())
}

func TestDoerNeedTwoFactorAuth(t *testing.T) {
	defer test.MockVariableValue(&setting.TwoFactorAuthEnforced, true)()

	for _, doer := range []*user_model.User{nil, user_model.NewActionsUser(), user_model.NewDeployKeyUser()} {
		need, err := doerNeedTwoFactorAuth(t.Context(), doer)
		require.NoError(t, err)
		assert.False(t, need)
	}
}
