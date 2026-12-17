// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package webhook

import (
	"testing"

	webhook_model "gitea.dev/models/webhook"
	"gitea.dev/modules/json"
	webhook_module "gitea.dev/modules/webhook"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wechatworkTestPushContent returns the content of a push message for the payload of
// pushTestPayloadWithCommitMessage. The commit message is passed already colored, and the
// payload contains the same commit twice.
func wechatworkTestPushContent(coloredMessage string) string {
	const (
		title     = "# test/repo:test <font color=\"warning\">    </font>\r\n\r\n"
		commitURL = "http://localhost:3000/test/repo/commit/2020558fe2e34debb818a514715839cabd25e778"
		author    = "<font color=\"warning\">Author: user1</font>"
	)
	commit := " > [2020558](" + commitURL + ") \r\n >" + coloredMessage + " \n >" + author
	return title + commit + "\n" + commit
}

func TestWechatworkPushPayload(t *testing.T) {
	for _, test := range []struct {
		name     string
		message  string
		expected string
	}{
		{"single line", "commit message", "<font color=\"info\">commit message</font>"},
		{"paragraphs", "chore: This is a commit summary\n\nThis is a commit description.", "<font color=\"info\">chore: This is a commit summary</font>\r\n<font color=\"info\">This is a commit description.</font>"},
		{"markdown heading", "fix: something\n\n## Body\n\ntext", "<font color=\"info\">fix: something</font>\r\n<font color=\"info\">## Body</font>\r\n<font color=\"info\">text</font>"},
		{"CRLF line breaks", "fix: something\r\n## Body", "<font color=\"info\">fix: something</font>\r\n<font color=\"info\">## Body</font>"},
		{"blank lines", "fix: something\n\n\n\n  \ntext", "<font color=\"info\">fix: something</font>\r\n<font color=\"info\">text</font>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			pl, err := wechatworkConvertor{}.Push(pushTestPayloadWithCommitMessage(test.message))
			require.NoError(t, err)

			assert.Equal(t, "markdown", pl.Msgtype)
			assert.Equal(t, wechatworkTestPushContent(test.expected), pl.Markdown.Content)
		})
	}
}

func TestWechatworkJSONPayload(t *testing.T) {
	p := pushTestPayload()
	data, err := p.JSONPayload()
	require.NoError(t, err)

	hook := &webhook_model.Webhook{
		RepoID:     3,
		IsActive:   true,
		Type:       webhook_module.WECHATWORK,
		URL:        "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test",
		Meta:       ``,
		HTTPMethod: "POST",
	}
	task := &webhook_model.HookTask{
		HookID:         hook.ID,
		EventType:      webhook_module.HookEventPush,
		PayloadContent: string(data),
		PayloadVersion: 2,
	}

	req, reqBody, err := newWechatworkRequest(t.Context(), hook, task)
	require.NotNil(t, req)
	require.NotNil(t, reqBody)
	require.NoError(t, err)

	assert.Equal(t, "POST", req.Method)
	assert.Equal(t, hook.URL, req.URL.String())
	assert.Equal(t, "application/json", req.Header.Get("Content-Type"))
	var body WechatworkPayload
	require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
	assert.Equal(t, "markdown", body.Msgtype)
	assert.Equal(t, wechatworkTestPushContent("<font color=\"info\">commit message</font>"), body.Markdown.Content)
}
