// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	package_service "gitea.dev/services/packages"
	"gitea.dev/tests"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm/contexts"
)

type containerQueryErrorKey struct{}

type containerQueryError struct {
	match    string
	argument any
	err      error
	hit      bool
}

type containerQueryErrorHook struct{}

func (containerQueryErrorHook) BeforeProcess(query *contexts.ContextHook) (context.Context, error) {
	if failure, ok := query.Ctx.Value(containerQueryErrorKey{}).(*containerQueryError); ok &&
		strings.Contains(query.SQL, failure.match) && (failure.argument == nil || slices.Contains(query.Args, failure.argument)) {
		failure.hit = true
		return query.Ctx, failure.err
	}
	return query.Ctx, nil
}

func (containerQueryErrorHook) AfterProcess(*contexts.ContextHook) error { return nil }

func TestPackageContainerUploadQueryError(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	limitedOrg := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 36})
	privateOrg := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 35})
	token, err := package_service.CreateAuthorizationToken(user, auth_model.AccessTokenScopeAll)
	require.NoError(t, err)
	pat := &auth_model.AccessToken{UID: user.ID, Name: "container-registry-query-error", Scope: auth_model.AccessTokenScopeWritePackage}
	require.NoError(t, auth_model.NewAccessToken(t.Context(), pat))
	newTokenRequest := func(t *testing.T) *RequestWrapper {
		t.Helper()
		req := NewRequestf(t, http.MethodGet, "%sv2/token", setting.AppURL)
		req.SetBasicAuth(user.Name, pat.Token)
		return req
	}
	MakeRequest(t, newTokenRequest(t), http.StatusOK)

	newUpload := func(t *testing.T, owner *user_model.User) *RequestWrapper {
		t.Helper()
		return NewRequestf(t, http.MethodPost, "%sv2/%s/test/blobs/uploads", setting.AppURL, owner.Name).AddTokenAuth("Bearer " + token)
	}
	MakeRequest(t, newUpload(t, limitedOrg), http.StatusAccepted)
	MakeRequest(t, newUpload(t, privateOrg), http.StatusUnauthorized)

	unittest.GetXORMEngine().AddHook(containerQueryErrorHook{})
	for _, testCase := range []struct {
		name     string
		owner    *user_model.User
		query    string
		argument any
	}{
		{"BearerUser", limitedOrg, "lower_name", user.ID},
		{"Owner", limitedOrg, "lower_name", limitedOrg.LowerName},
		{"TeamUnits", limitedOrg, "team_unit", nil},
		{"OrgMembership", privateOrg, "org_user", nil},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			failure := &containerQueryError{match: testCase.query, argument: testCase.argument, err: errors.New("injected container registry query failure")}
			req := newUpload(t, testCase.owner)
			req.Request = req.Request.WithContext(context.WithValue(req.Request.Context(), containerQueryErrorKey{}, failure))
			resp := MakeRequest(t, req, http.StatusInternalServerError)
			assert.True(t, failure.hit)
			assert.Empty(t, resp.Header().Values("WWW-Authenticate"))
		})
	}
	for _, testCase := range []struct {
		name   string
		err    error
		status int
	}{
		{"BasicAuthTimeout", context.DeadlineExceeded, http.StatusServiceUnavailable},
		{"BasicAuthCanceled", context.Canceled, http.StatusInternalServerError},
		{"BasicAuthPostgresTimeout", &pq.Error{Code: "57014", Message: "canceling statement due to statement timeout"}, http.StatusInternalServerError},
		{"BasicAuthUserMissing", user_model.ErrUserNotExist{UID: user.ID}, http.StatusUnauthorized},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			failure := &containerQueryError{match: "lower_name", argument: user.ID, err: testCase.err}
			req := newTokenRequest(t)
			req.Request = req.Request.WithContext(context.WithValue(req.Request.Context(), containerQueryErrorKey{}, failure))
			resp := MakeRequest(t, req, testCase.status)
			assert.True(t, failure.hit)
			if testCase.status == http.StatusUnauthorized {
				assert.NotEmpty(t, resp.Header().Values("WWW-Authenticate"))
			} else {
				assert.Empty(t, resp.Header().Values("WWW-Authenticate"))
			}
		})
	}
}
