// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package context

import (
	std_ctx "context"
	"net/http"
	"net/http/httptest"
	"testing"

	packages_model "gitea.dev/models/packages"
	"gitea.dev/models/perm"
	"gitea.dev/models/user"
	"gitea.dev/modules/structs"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
)

func TestDeterminePackageAccessMode(t *testing.T) {
	owner := &user.User{ID: 1, Visibility: structs.VisibleTypeLimited}

	accessMode, _, err := determineAccessMode(&Base{}, owner, &user.User{ID: 2, IsActive: true})
	assert.NoError(t, err)
	assert.Equal(t, perm.AccessModeRead, accessMode)

	accessMode, _, err = determineAccessMode(&Base{}, owner, &user.User{ID: 3, IsActive: true, IsRestricted: true})
	assert.NoError(t, err)
	assert.Equal(t, perm.AccessModeNone, accessMode)

	publicOnlyAdmin := &user.User{ID: 4, IsActive: true, IsAdmin: true, ExtDoerData: user.NewTokenExtDoerData(user.CredentialAccessToken, 1, "public-only,read:package")}
	accessMode, _, err = determineAccessMode(&Base{}, owner, publicOnlyAdmin)
	assert.NoError(t, err)
	assert.Equal(t, perm.AccessModeNone, accessMode)

	actionsUser := user.NewActionsUserWithTaskID(1)
	accessMode, _, err = determineAccessMode(&Base{}, actionsUser, actionsUser)
	assert.NoError(t, err)
	assert.Equal(t, perm.AccessModeNone, accessMode)
}

func TestTerraformAssignment(t *testing.T) {
	owner := &user.User{ID: 1, IsActive: true, Visibility: structs.VisibleTypePublic}
	publicOnlyOwner := &user.User{ID: owner.ID, IsActive: true, ExtDoerData: user.NewTokenExtDoerData(user.CredentialAccessToken, 1, "public-only,read:package")}
	route := chi.NewRouteContext()
	route.URLParams.Add("name", "new-state")
	base := &Base{Req: httptest.NewRequestWithContext(std_ctx.WithValue(t.Context(), chi.RouteCtxKey, route), http.MethodPost, "/", nil)}
	for _, testCase := range []struct {
		name string
		doer *user.User
		mode perm.AccessMode
	}{
		{"anonymous", nil, perm.AccessModeNone},
		{"public-only owner", publicOnlyOwner, perm.AccessModeNone},
		{"owner", owner, perm.AccessModeOwner},
		{"admin", &user.User{ID: 2, IsAdmin: true, IsActive: true}, perm.AccessModeOwner},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			ctx := &packageAssignmentCtx{Base: base, Doer: testCase.doer, ContextUser: owner}
			pkg := packageAssignment(ctx, packages_model.TypeTerraformState, func(err error) { t.Fatal(err) })
			assert.Equal(t, testCase.mode, pkg.AccessMode)
			assert.Nil(t, pkg.Descriptor)
		})
	}
}
