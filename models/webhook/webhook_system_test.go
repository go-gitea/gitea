// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package webhook

import (
	"testing"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/optional"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListSystemWebhookOptions(t *testing.T) {
	require.NoError(t, prepareWebhookTestData())

	hookSystem := unittest.AssertExistsAndLoadBean(t, &Webhook{URL: "https://www.example.com/system"})
	hookDefault := unittest.AssertExistsAndLoadBean(t, &Webhook{URL: "https://www.example.com/default"})
	opts := ListSystemWebhookOptions{IsSystem: optional.None[bool]()}
	hooks, _, err := GetGlobalWebhooks(t.Context(), &opts)
	require.NoError(t, err)
	require.Len(t, hooks, 2)
	assert.Equal(t, hookSystem.ID, hooks[0].ID)
	assert.Equal(t, hookDefault.ID, hooks[1].ID)

	opts.IsSystem = optional.Some(true)
	hooks, _, err = GetGlobalWebhooks(t.Context(), &opts)
	require.NoError(t, err)
	require.Len(t, hooks, 1)
	assert.Equal(t, hookSystem.ID, hooks[0].ID)

	opts.IsSystem = optional.Some(false)
	hooks, _, err = GetGlobalWebhooks(t.Context(), &opts)
	require.NoError(t, err)
	require.Len(t, hooks, 1)
	assert.Equal(t, hookDefault.ID, hooks[0].ID)
}

func TestSystemOrDefaultWebhookByID(t *testing.T) {
	require.NoError(t, prepareWebhookTestData())
	hook := unittest.AssertExistsAndLoadBean(t, &Webhook{URL: "https://www.example.com/system"})

	for _, id := range []int64{0, unittest.NonexistentID} {
		_, err := GetSystemOrDefaultWebhook(t.Context(), id)
		assert.True(t, IsErrWebhookNotExist(err))
		assert.True(t, IsErrWebhookNotExist(DeleteDefaultSystemWebhook(t.Context(), id)))
	}

	found, err := GetSystemOrDefaultWebhook(t.Context(), hook.ID)
	require.NoError(t, err)
	assert.Equal(t, hook.URL, found.URL)
	require.NoError(t, DeleteDefaultSystemWebhook(t.Context(), hook.ID))
	unittest.AssertNotExistsBean(t, &Webhook{ID: hook.ID})
	unittest.AssertExistsAndLoadBean(t, &Webhook{URL: "https://www.example.com/default"})
}
