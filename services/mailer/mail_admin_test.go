// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"testing"

	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	sender_service "gitea.dev/services/mailer/sender"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSendUpdateNotificationToAdmins(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	defer test.MockVariableValue(&setting.MailService, &setting.Mailer{From: "Gitea", FromEmail: "noreply@example.com"})()

	var sent []*sender_service.Message
	defer test.MockVariableValue(&SendAsync, func(msgs ...*sender_service.Message) {
		sent = append(sent, msgs...)
	})()

	admin := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	require.True(t, admin.IsAdmin)

	t.Run("Send", func(t *testing.T) {
		sent = nil
		require.NoError(t, SendUpdateNotificationToAdmins(t.Context(), "1.25.0", "1.26.0"))
		require.Len(t, sent, 1)
		assert.Equal(t, admin.EmailTo(), sent[0].To)
		assert.Contains(t, sent[0].Subject, "1.26.0")
		assert.Contains(t, sent[0].Body, "1.25.0")
		assert.Contains(t, sent[0].Body, "https://github.com/go-gitea/gitea/releases/tag/v1.26.0")
	})

	t.Run("TemplateError", func(t *testing.T) {
		sent = nil
		defer mockMailTemplates(string(mailAdminUpdateNotification), "", `{{template "no-such-template"}}`)()
		require.Error(t, SendUpdateNotificationToAdmins(t.Context(), "1.25.0", "1.26.0"))
		assert.Empty(t, sent)
	})

	t.Run("MailerDisabled", func(t *testing.T) {
		sent = nil
		defer test.MockVariableValue(&setting.MailService, nil)()
		require.NoError(t, SendUpdateNotificationToAdmins(t.Context(), "1.25.0", "1.26.0"))
		assert.Empty(t, sent)
	})

	t.Run("NotificationsDisabledByUser", func(t *testing.T) {
		sent = nil
		admin.EmailNotificationsPreference = user_model.EmailNotificationsDisabled
		require.NoError(t, user_model.UpdateUserCols(t.Context(), admin, "email_notifications_preference"))
		require.NoError(t, SendUpdateNotificationToAdmins(t.Context(), "1.25.0", "1.26.0"))
		assert.Empty(t, sent)
	})
}
