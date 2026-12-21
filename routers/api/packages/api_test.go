// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package packages

import (
	stdctx "context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/reqctx"
	"gitea.dev/modules/web"
	"gitea.dev/services/auth"
	"gitea.dev/services/context"

	"github.com/stretchr/testify/assert"
)

type testAuthMethod struct {
	err error
}

func (m *testAuthMethod) Name() string {
	return "test"
}

func (m *testAuthMethod) Verify(*http.Request, http.ResponseWriter, auth.DataStore, auth.SessionStore) (*user_model.User, error) {
	return nil, m.err
}

func testVerifyAuth(t *testing.T, err error, opts verifyAuthOptions, reqEndedErr error) *httptest.ResponseRecorder {
	t.Helper()

	r := web.NewRouter()
	r.AfterRouting(context.PackageContexter())
	verifyAuth(r, []auth.Method{&testAuthMethod{err: err}}, opts)
	r.Get("/test", func(ctx *context.Context) {
		ctx.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req = req.WithContext(reqctx.NewRequestContextForTest(t))
	if reqEndedErr != nil {
		var reqCtx stdctx.Context
		var cancel stdctx.CancelFunc
		if errors.Is(reqEndedErr, stdctx.DeadlineExceeded) {
			reqCtx, cancel = stdctx.WithDeadline(req.Context(), time.Now().Add(-time.Second))
		} else {
			reqCtx, cancel = stdctx.WithCancel(req.Context())
			cancel()
		}
		defer cancel()
		req = req.WithContext(reqCtx)
	}
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	return resp
}

func TestVerifyAuthErrorStatus(t *testing.T) {
	assert.Equal(t, http.StatusUnauthorized, testVerifyAuth(t, errors.New("invalid credentials"), verifyAuthOptions{}, nil).Code)
	assert.Equal(t, http.StatusOK, testVerifyAuth(t, nil, verifyAuthOptions{}, nil).Code)
	assert.Equal(t, http.StatusInternalServerError, testVerifyAuth(t, stdctx.Canceled, verifyAuthOptions{}, nil).Code)
	assert.Equal(t, http.StatusServiceUnavailable, testVerifyAuth(t, stdctx.DeadlineExceeded, verifyAuthOptions{}, nil).Code)
	assert.Equal(t, context.StatusClientClosedRequest, testVerifyAuth(t, errors.New("query canceled"), verifyAuthOptions{}, stdctx.Canceled).Code)
	assert.Equal(t, context.StatusClientClosedRequest, testVerifyAuth(t, stdctx.Canceled, verifyAuthOptions{}, stdctx.Canceled).Code)
	assert.Equal(t, http.StatusServiceUnavailable, testVerifyAuth(t, stdctx.DeadlineExceeded, verifyAuthOptions{}, stdctx.DeadlineExceeded).Code)
}

func TestVerifyContainerAuthErrorStatus(t *testing.T) {
	resp := testVerifyAuth(t, stdctx.DeadlineExceeded, verifyAuthOptions{afterAuthCallback: containerAuthErrorCallback}, nil)
	assert.Equal(t, http.StatusServiceUnavailable, resp.Code)
	assert.Empty(t, resp.Header().Get("WWW-Authenticate"))

	resp = testVerifyAuth(t, stdctx.Canceled, verifyAuthOptions{afterAuthCallback: containerAuthErrorCallback}, nil)
	assert.Equal(t, http.StatusInternalServerError, resp.Code)
	assert.Empty(t, resp.Header().Get("WWW-Authenticate"))

	resp = testVerifyAuth(t, stdctx.Canceled, verifyAuthOptions{afterAuthCallback: containerAuthErrorCallback}, stdctx.Canceled)
	assert.Equal(t, context.StatusClientClosedRequest, resp.Code)
	assert.Empty(t, resp.Header().Get("WWW-Authenticate"))

	resp = testVerifyAuth(t, stdctx.DeadlineExceeded, verifyAuthOptions{afterAuthCallback: containerAuthErrorCallback}, stdctx.DeadlineExceeded)
	assert.Equal(t, http.StatusServiceUnavailable, resp.Code)
	assert.Empty(t, resp.Header().Get("WWW-Authenticate"))
}
