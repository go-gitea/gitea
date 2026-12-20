// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"testing"

	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	sender_service "gitea.dev/services/mailer/sender"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMailCommitComment(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	ctx := t.Context()
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	sha := "65f1bf27bc3bf70f64657658635e66094edbcb4d"

	comment, err := issues_model.CreateCommitComment(ctx, &issues_model.CreateCommitCommentOpts{
		Doer:      user2,
		Repo:      repo1,
		CommitSHA: sha,
		TreePath:  "README.md",
		Line:      1,
		Content:   "Please review @user4",
	})
	require.NoError(t, err)

	var sent []*sender_service.Message
	defer test.MockVariableValue(&setting.MailService, &setting.Mailer{FromEmail: "noreply@example.com"})()
	defer test.MockVariableValue(&SendAsync, func(msgs ...*sender_service.Message) {
		sent = append(sent, msgs...)
	})()

	require.NoError(t, MailCommitComment(ctx, user2, repo1, sha, comment, []*user_model.User{user4}))
	require.NotEmpty(t, sent, "expected email notification for mentioned user4")

	foundUser4 := false
	for _, msg := range sent {
		if msg.To == user4.EmailTo() {
			foundUser4 = true
			assert.Contains(t, msg.Subject, "Commit comment on")
			assert.Contains(t, msg.Body, "Please review")
			assert.Contains(t, msg.Body, comment.HashTag())
		}
		assert.NotEqual(t, user2.EmailTo(), msg.To, "doer should not be emailed for their own commit comment")
	}
	assert.True(t, foundUser4, "user4 should receive commit comment email")
}
