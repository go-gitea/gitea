// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package webhook

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWechatworkPayload(t *testing.T) {
	const multiBlock = "# summary\n\n##\r\n\r\n## Heading\n \n#1 text\n  indented"
	const singleBlock = "summary\nHeading\n#1 text\n  indented"

	t.Run("Push", func(t *testing.T) {
		pl, err := wechatworkConvertor{}.Push(pushTestPayloadWithCommitMessage(multiBlock))
		require.NoError(t, err)
		assert.Contains(t, pl.Markdown.Content, `<font color="info">`+singleBlock+`</font>`)
		assert.Contains(t, pl.Markdown.Content, "2 new commits")
	})

	t.Run("PullRequest", func(t *testing.T) {
		p := pullRequestTestPayload()
		p.PullRequest.Body = multiBlock
		pl, err := wechatworkConvertor{}.PullRequest(p)
		require.NoError(t, err)
		assert.Contains(t, pl.Markdown.Content, `<font color="comment">`+singleBlock+` </font>`)
	})
}
