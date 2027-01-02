// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/unittest"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm/contexts"
)

func TestAPIAuth(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	req := NewRequestf(t, "GET", "/api/v1/user").AddBasicAuth("user2")
	MakeRequest(t, req, http.StatusOK)

	req = NewRequestf(t, "GET", "/api/v1/user").AddBasicAuth("user2", "wrong-password")
	resp := MakeRequest(t, req, http.StatusUnauthorized)
	assert.Contains(t, resp.Body.String(), `{"message":"invalid username, password or token"`)

	req = NewRequestf(t, "GET", "/api/v1/user").AddBasicAuth("user-not-exist")
	resp = MakeRequest(t, req, http.StatusUnauthorized)
	assert.Contains(t, resp.Body.String(), `{"message":"invalid username, password or token"`)

	req = NewRequestf(t, "GET", "/api/v1/users/user2/repos").AddTokenAuth("Bearer wrong_token")
	resp = MakeRequest(t, req, http.StatusUnauthorized)
	assert.Contains(t, resp.Body.String(), `{"message":"invalid username, password or token"`)
}

type failAuthLookup struct {
	table   string
	enabled atomic.Bool
}

func (h *failAuthLookup) BeforeProcess(c *contexts.ContextHook) (context.Context, error) {
	if h.enabled.Load() && strings.HasPrefix(c.SQL, "SELECT") && strings.Contains(c.SQL, h.table) {
		return c.Ctx, errors.New("simulated database failure")
	}
	return c.Ctx, nil
}

func (*failAuthLookup) AfterProcess(*contexts.ContextHook) error { return nil }

func TestAuthTokenLookupFailure(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	token := &auth_model.AccessToken{UID: 2, Name: "auth-lookup-test", Scope: auth_model.AccessTokenScopeAll}
	require.NoError(t, auth_model.NewAccessToken(t.Context(), token))

	hook := &failAuthLookup{table: "access_token"}
	unittest.GetXORMEngine().AddHook(hook)
	t.Cleanup(func() { hook.enabled.Store(false) })

	requests := []struct {
		name string
		make func(string) *RequestWrapper
	}{
		{"API bearer", func(value string) *RequestWrapper {
			return NewRequest(t, "GET", "/api/v1/user").AddTokenAuth(value)
		}},
		{"API basic", func(value string) *RequestWrapper {
			return NewRequest(t, "GET", "/api/v1/user").AddBasicAuth("user2", value)
		}},
		{"Git basic", func(value string) *RequestWrapper {
			return NewRequest(t, "GET", "/user2/repo2.git/info/refs?service=git-upload-pack").AddBasicAuth("user2", value)
		}},
	}
	for _, tc := range requests {
		t.Run(tc.name, func(t *testing.T) {
			MakeRequest(t, tc.make(token.Token), http.StatusOK)
			hook.enabled.Store(true)
			resp := MakeRequest(t, tc.make(token.Token), http.StatusInternalServerError)
			assert.NotContains(t, resp.Body.String(), "simulated database failure")
			hook.enabled.Store(false)
			MakeRequest(t, tc.make(token.Token), http.StatusOK)
			MakeRequest(t, tc.make("wrong-token"), http.StatusUnauthorized)
		})
	}

	taskHook := &failAuthLookup{table: "action_task"}
	unittest.GetXORMEngine().AddHook(taskHook)
	t.Cleanup(func() { taskHook.enabled.Store(false) })
	for _, tc := range requests {
		t.Run(tc.name+" task token", func(t *testing.T) {
			unknownToken := strings.Repeat("a", 40)
			taskHook.enabled.Store(true)
			MakeRequest(t, tc.make(unknownToken), http.StatusInternalServerError)
			taskHook.enabled.Store(false)
			MakeRequest(t, tc.make(unknownToken), http.StatusUnauthorized)
		})
	}
}
