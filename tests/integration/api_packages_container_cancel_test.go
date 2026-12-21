// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	gitea_context "gitea.dev/services/context"
	package_service "gitea.dev/services/packages"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm/contexts"
)

type containerCancelKey struct{}

type containerCancelTrigger struct {
	once   sync.Once
	cancel context.CancelFunc
	match  func(*contexts.ContextHook) bool
	fired  atomic.Bool
}

func (t *containerCancelTrigger) fire() {
	t.once.Do(func() {
		t.fired.Store(true)
		t.cancel()
	})
}

type containerCancelHook struct{}

func (*containerCancelHook) BeforeProcess(c *contexts.ContextHook) (context.Context, error) {
	if trigger, ok := c.Ctx.Value(containerCancelKey{}).(*containerCancelTrigger); ok && trigger.match(c) {
		trigger.fire()
	}
	return c.Ctx, nil
}

func (*containerCancelHook) AfterProcess(*contexts.ContextHook) error {
	return nil
}

func matchUserByNameQuery(username string) func(*contexts.ContextHook) bool {
	return func(c *contexts.ContextHook) bool {
		if !strings.Contains(c.SQL, "lower_name") {
			return false
		}
		for _, arg := range c.Args {
			if argUsername, ok := arg.(string); ok && strings.EqualFold(argUsername, username) {
				return true
			}
		}
		return false
	}
}

func isTeamUnitQuery(c *contexts.ContextHook) bool {
	return strings.Contains(c.SQL, "team_unit")
}

func TestPackageContainerCanceledUploadPermission(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 36})
	token, err := package_service.CreateAuthorizationToken(user, auth_model.AccessTokenScopeAll)
	require.NoError(t, err)

	url := fmt.Sprintf("%sv2/%s/test/blobs/uploads", setting.AppURL, owner.Name)
	req := NewRequest(t, "POST", url).AddTokenAuth("Bearer " + token)
	MakeRequest(t, req, http.StatusAccepted)

	unittest.GetXORMEngine().AddHook(&containerCancelHook{})

	for _, testCase := range []struct {
		name  string
		match func(*contexts.ContextHook) bool
	}{
		{"UserAssignmentWeb", matchUserByNameQuery(owner.LowerName)},
		{"PackageAssignment", isTeamUnitQuery},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			reqCtx, cancel := context.WithCancel(t.Context())
			defer cancel()
			trigger := &containerCancelTrigger{cancel: cancel, match: testCase.match}
			reqCtx = context.WithValue(reqCtx, containerCancelKey{}, trigger)

			req := NewRequest(t, "POST", url).AddTokenAuth("Bearer " + token)
			req.Request = req.Request.WithContext(reqCtx)
			resp := MakeRequest(t, req, NoExpectedStatus)
			assert.True(t, trigger.fired.Load())
			assert.Equal(t, gitea_context.StatusClientClosedRequest, resp.Code)
			assert.Empty(t, resp.Header().Get("WWW-Authenticate"))
		})
	}
}
