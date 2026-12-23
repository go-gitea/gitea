// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package utils

import (
	stdctx "context"
	"net/http"
	"testing"
	"time"

	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	"gitea.dev/models/webhook"
	"gitea.dev/modules/reqctx"
	"gitea.dev/modules/structs"
	webhook_module "gitea.dev/modules/webhook"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTestHookValidation(t *testing.T) {
	unittest.PrepareTestEnv(t)

	cases := []struct {
		name     string
		hookType string
		config   map[string]string
		status   int
	}{
		{"Test Validation", "gitea", map[string]string{"content_type": "json", "url": "https://example.com/webhook"}, 0}, // not written yet
		{"Test Validation with invalid URL", "gitea", map[string]string{"content_type": "json", "url": "example.com/webhook"}, http.StatusUnprocessableEntity},
		{"Test Validation with invalid webhook type", "unknown", map[string]string{"content_type": "json", "url": "example.com/webhook"}, http.StatusUnprocessableEntity},
		{"Test Validation with empty content type", "unknown", map[string]string{"url": "https://example.com/webhook"}, http.StatusUnprocessableEntity},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
			contexttest.LoadRepo(t, ctx, 1)
			contexttest.LoadRepoCommit(t, ctx)
			contexttest.LoadUser(t, ctx, 2)

			checkCreateHookOption(ctx, &structs.CreateHookOption{
				Type:   tc.hookType,
				Config: tc.config,
			})
			assert.Equal(t, tc.status, ctx.Resp.WrittenStatus())
		})
	}
}

func TestEditHook(t *testing.T) {
	unittest.PrepareTestEnv(t)

	hook := &webhook.Webhook{
		RepoID:      1,
		URL:         "https://example.com/webhook",
		ContentType: webhook.ContentTypeJSON,
		Secret:      "old",
		IsActive:    true,
		HookEvent: &webhook_module.HookEvent{
			BranchFilter: "main",
			ChooseEvents: true,
			HookEvents:   webhook_module.HookEvents{webhook_module.HookEventIssues: true},
		},
	}
	require.NoError(t, hook.SetHeaderAuthorization("Bearer secret"))
	require.NoError(t, hook.UpdateEvent())
	require.NoError(t, db.Insert(t.Context(), hook))

	t.Run("KeepsOmittedFields", func(t *testing.T) {
		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		assert.True(t, editHook(ctx, &structs.EditHookOption{
			Active: new(false),
			Events: []string{},
			Config: map[string]string{"url": hook.URL},
		}, hook))

		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.False(t, updated.IsActive)
		assert.Equal(t, "main", updated.BranchFilter)
		assert.True(t, updated.HasEvent(webhook_module.HookEventIssues))
		assert.False(t, updated.HasEvent(webhook_module.HookEventPush))
		header, err := updated.HeaderAuthorization()
		require.NoError(t, err)
		assert.Equal(t, "Bearer secret", header)
		assert.Equal(t, "old", updated.Secret)
	})

	t.Run("NewURLClearsOnlyAuthorizationHeader", func(t *testing.T) {
		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		assert.True(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{"url": "https://example.org/webhook"}}, hook))
		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.Empty(t, updated.HeaderAuthorizationEncrypted)
		assert.Equal(t, "old", updated.Secret)
	})

	t.Run("Config", func(t *testing.T) {
		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		assert.True(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{
			"url":          "https://example.net/webhook",
			"content_type": "form",
			"secret":       "new",
		}}, hook))
		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.Equal(t, "https://example.net/webhook", updated.URL)
		assert.Equal(t, webhook.ContentTypeForm, updated.ContentType)
		assert.Equal(t, "new", updated.Secret)

		slack := &webhook.Webhook{RepoID: 1, Type: webhook_module.SLACK}
		require.NoError(t, db.Insert(t.Context(), slack))
		assert.True(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{
			"channel":  "#general",
			"username": "gitea",
			"icon_url": "https://example.com/icon.png",
			"color":    "#ff0000",
		}}, slack))
		assert.JSONEq(t, `{"channel":"#general","username":"gitea","icon_url":"https://example.com/icon.png","color":"#ff0000"}`, unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: slack.ID}).Meta)
	})
}

func TestEditSlackHookConfig(t *testing.T) {
	unittest.PrepareTestEnv(t)

	newSlackHook := func(t *testing.T) *webhook.Webhook {
		t.Helper()
		hook := &webhook.Webhook{
			RepoID: 1,
			Type:   webhook_module.SLACK,
			Meta:   `{"channel":"#old","username":"olduser","icon_url":"https://example.com/old.png","color":"#111111"}`,
		}
		require.NoError(t, db.Insert(t.Context(), hook))
		return hook
	}

	t.Run("PartialChannelPreservesOtherFields", func(t *testing.T) {
		hook := newSlackHook(t)
		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		assert.True(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{"channel": " #new "}}, hook))
		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.JSONEq(t, `{"channel":"#new","username":"olduser","icon_url":"https://example.com/old.png","color":"#111111"}`, updated.Meta)
	})

	t.Run("PartialUsernameUpdatesWithoutChannel", func(t *testing.T) {
		hook := newSlackHook(t)
		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		assert.True(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{"username": "newuser"}}, hook))
		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.JSONEq(t, `{"channel":"#old","username":"newuser","icon_url":"https://example.com/old.png","color":"#111111"}`, updated.Meta)
	})

	t.Run("ExplicitEmptyClearsField", func(t *testing.T) {
		hook := newSlackHook(t)
		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		assert.True(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{"username": "", "color": ""}}, hook))
		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.JSONEq(t, `{"channel":"#old","username":"","icon_url":"https://example.com/old.png","color":""}`, updated.Meta)
	})

	t.Run("InvalidChannelRejected", func(t *testing.T) {
		hook := newSlackHook(t)
		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		assert.False(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{"channel": "   "}}, hook))
		assert.Equal(t, http.StatusBadRequest, ctx.WrittenStatus())
		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.JSONEq(t, `{"channel":"#old","username":"olduser","icon_url":"https://example.com/old.png","color":"#111111"}`, updated.Meta)
	})

	t.Run("StaleHookReloadedBeforeMerge", func(t *testing.T) {
		hook := newSlackHook(t)
		stale := *hook

		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		assert.True(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{"username": "newuser"}}, hook))

		ctx, _ = contexttest.MockAPIContext(t, "user2/repo1/hooks")
		assert.True(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{"color": "#222222"}}, &stale))
		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.JSONEq(t, `{"channel":"#old","username":"newuser","icon_url":"https://example.com/old.png","color":"#222222"}`, updated.Meta)
	})

	t.Run("CompleteConfigRepairsCorruptMeta", func(t *testing.T) {
		hook := &webhook.Webhook{RepoID: 1, Type: webhook_module.SLACK, Meta: "not-json"}
		require.NoError(t, db.Insert(t.Context(), hook))
		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		assert.True(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{
			"channel":  "#general",
			"username": "gitea",
			"icon_url": "https://example.com/icon.png",
			"color":    "#ff0000",
		}}, hook))
		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.JSONEq(t, `{"channel":"#general","username":"gitea","icon_url":"https://example.com/icon.png","color":"#ff0000"}`, updated.Meta)
	})

	t.Run("PartialConfigRejectsCorruptMeta", func(t *testing.T) {
		hook := &webhook.Webhook{RepoID: 1, Type: webhook_module.SLACK, Meta: "not-json"}
		require.NoError(t, db.Insert(t.Context(), hook))
		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		assert.False(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{"username": "newuser"}}, hook))
		assert.Equal(t, http.StatusInternalServerError, ctx.WrittenStatus())
		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.Equal(t, "not-json", updated.Meta)
	})

	t.Run("CanceledRequestDoesNotWrite", func(t *testing.T) {
		hook := newSlackHook(t)
		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		canceledCtx, cancel := stdctx.WithCancel(ctx.Base.RequestContext)
		cancel()
		requestCtx := reqctx.FromContext(canceledCtx)
		ctx.Base.RequestContext = requestCtx
		ctx.Base.Req = ctx.Base.Req.WithContext(requestCtx)

		assert.False(t, editHook(ctx, &structs.EditHookOption{Config: map[string]string{"username": "newuser"}}, hook))
		assert.Equal(t, http.StatusInternalServerError, ctx.WrittenStatus())
		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.JSONEq(t, `{"channel":"#old","username":"olduser","icon_url":"https://example.com/old.png","color":"#111111"}`, updated.Meta)
	})

	t.Run("CanceledWhileWaitingForLock", func(t *testing.T) {
		hook := newSlackHook(t)
		lockCtx, lockCommitter, err := db.TxContext(t.Context())
		require.NoError(t, err)
		require.NoError(t, webhook.LockWebhook(lockCtx, hook.ID))

		ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/hooks")
		requestCtx, cancel := stdctx.WithTimeout(ctx.Base.RequestContext, 100*time.Millisecond)
		defer cancel()
		ctx.Base.RequestContext = reqctx.FromContext(requestCtx)
		ctx.Base.Req = ctx.Base.Req.WithContext(ctx.Base.RequestContext)

		done := make(chan bool, 1)
		go func() {
			done <- editHook(ctx, &structs.EditHookOption{Config: map[string]string{"username": "newuser"}}, hook)
		}()

		timedOut := false
		select {
		case ok := <-done:
			assert.False(t, ok)
		case <-time.After(2 * time.Second):
			timedOut = true
		}
		require.NoError(t, lockCommitter.Close())
		if timedOut {
			<-done
			t.Fatal("editHook did not return after request context expired")
		}

		updated := unittest.AssertExistsAndLoadBean(t, &webhook.Webhook{ID: hook.ID})
		assert.JSONEq(t, `{"channel":"#old","username":"olduser","icon_url":"https://example.com/old.png","color":"#111111"}`, updated.Meta)
	})
}
