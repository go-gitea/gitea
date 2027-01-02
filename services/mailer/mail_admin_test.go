// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"errors"
	"testing"

	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/system"
	"gitea.dev/modules/test"
	"gitea.dev/modules/updatechecker"
	sender_service "gitea.dev/services/mailer/sender"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComposeUpdateNotificationsToAdmins(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	defer test.MockVariableValue(&setting.MailService, &setting.Mailer{From: "Gitea", FromEmail: "noreply@example.com"})()

	admin := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	require.True(t, admin.IsAdmin)

	t.Run("Compose", func(t *testing.T) {
		msgs, err := composeUpdateNotificationsToAdmins(t.Context(), "1.25.0", "1.26.0")
		require.NoError(t, err)
		require.Len(t, msgs, 1)
		assert.Equal(t, admin.EmailTo(), msgs[0].To)
		assert.Contains(t, msgs[0].Subject, "1.26.0")
		assert.Contains(t, msgs[0].Body, "1.25.0")
		assert.Contains(t, msgs[0].Body, "https://github.com/go-gitea/gitea/releases/tag/v1.26.0")
	})

	t.Run("NonPublicAdmin", func(t *testing.T) {
		defer func() {
			admin.Visibility = structs.VisibleTypePublic
			require.NoError(t, user_model.UpdateUserCols(t.Context(), admin, "visibility"))
		}()
		for _, visibility := range []structs.VisibleType{structs.VisibleTypeLimited, structs.VisibleTypePrivate} {
			admin.Visibility = visibility
			require.NoError(t, user_model.UpdateUserCols(t.Context(), admin, "visibility"))
			msgs, err := composeUpdateNotificationsToAdmins(t.Context(), "1.25.0", "1.26.0")
			require.NoError(t, err)
			assert.Len(t, msgs, 1)
		}
	})

	t.Run("TemplateError", func(t *testing.T) {
		defer mockMailTemplates(string(mailAdminUpdateNotification), "", `{{template "no-such-template"}}`)()
		msgs, err := composeUpdateNotificationsToAdmins(t.Context(), "1.25.0", "1.26.0")
		require.Error(t, err)
		assert.Empty(t, msgs)
	})

	t.Run("MailerDisabled", func(t *testing.T) {
		defer test.MockVariableValue(&setting.MailService, nil)()
		msgs, err := composeUpdateNotificationsToAdmins(t.Context(), "1.25.0", "1.26.0")
		require.NoError(t, err)
		assert.Empty(t, msgs)
	})

	t.Run("InactiveOrProhibitedAdmin", func(t *testing.T) {
		defer func() {
			admin.IsActive, admin.ProhibitLogin = true, false
			require.NoError(t, user_model.UpdateUserCols(t.Context(), admin, "is_active", "prohibit_login"))
		}()
		admin.ProhibitLogin = true
		require.NoError(t, user_model.UpdateUserCols(t.Context(), admin, "prohibit_login"))
		msgs, err := composeUpdateNotificationsToAdmins(t.Context(), "1.25.0", "1.26.0")
		require.NoError(t, err)
		assert.Empty(t, msgs)

		admin.IsActive, admin.ProhibitLogin = false, false
		require.NoError(t, user_model.UpdateUserCols(t.Context(), admin, "is_active", "prohibit_login"))
		msgs, err = composeUpdateNotificationsToAdmins(t.Context(), "1.25.0", "1.26.0")
		require.NoError(t, err)
		assert.Empty(t, msgs)
	})

	t.Run("NotificationsDisabledByUser", func(t *testing.T) {
		admin.EmailNotificationsPreference = user_model.EmailNotificationsDisabled
		require.NoError(t, user_model.UpdateUserCols(t.Context(), admin, "email_notifications_preference"))
		msgs, err := composeUpdateNotificationsToAdmins(t.Context(), "1.25.0", "1.26.0")
		require.NoError(t, err)
		assert.Empty(t, msgs)
	})
}

func TestSendUpdateNotifications(t *testing.T) {
	defer test.MockVariableValue(&setting.MailService, &setting.Mailer{From: "Gitea", FromEmail: "noreply@example.com"})()

	msgs := []*sender_service.Message{
		sender_service.NewMessage("a@example.com", "subject", "body"),
		sender_service.NewMessage("b@example.com", "subject", "body"),
	}

	var delivered []string
	defer test.MockVariableValue(&sendSync, func(msg *sender_service.Message) error {
		if msg.To == "a@example.com" {
			return errors.New("rejected")
		}
		delivered = append(delivered, msg.To)
		return nil
	})()

	// a failure doesn't stop the other emails, and both the count and the error are reported
	sent, err := sendUpdateNotifications(msgs)
	require.ErrorContains(t, err, "rejected")
	assert.Equal(t, 1, sent)
	assert.Equal(t, []string{"b@example.com"}, delivered)

	sent, err = sendUpdateNotifications(msgs[:1])
	require.Error(t, err)
	assert.Zero(t, sent)

	sent, err = sendUpdateNotifications(nil)
	require.NoError(t, err)
	assert.Zero(t, sent)
}

func TestSendUpdateNotificationToAdmins(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	defer test.MockVariableValue(&setting.MailService, &setting.Mailer{From: "Gitea", FromEmail: "noreply@example.com"})()
	defer test.MockVariableValue(&setting.AppVer, "1.25.0")()
	defer test.MockVariableValue(&system.AppState, system.StateStore(&system.DBStore{}))()

	// user1 is the only admin in the fixtures, make user2 the second one
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	user2.IsAdmin = true
	require.NoError(t, user_model.UpdateUserCols(t.Context(), user2, "is_admin"))

	var delivered []string
	var sendErr func(msg *sender_service.Message) error
	defer test.MockVariableValue(&sendSync, func(msg *sender_service.Message) error {
		if sendErr != nil {
			if err := sendErr(msg); err != nil {
				return err
			}
		}
		delivered = append(delivered, msg.To)
		return nil
	})()
	lastEmailedVersion := func() string {
		v, err := updatechecker.GetLastEmailedVersion(t.Context())
		require.NoError(t, err)
		return v
	}

	// nothing to announce
	require.NoError(t, SendUpdateNotificationToAdmins(t.Context()))
	assert.Empty(t, delivered)

	// the mail server is down: nothing is recorded, so the next run tries again
	require.NoError(t, updatechecker.UpdateRemoteVersion(t.Context(), "1.26.0"))
	sendErr = func(*sender_service.Message) error { return errors.New("mail server is down") }
	require.ErrorContains(t, SendUpdateNotificationToAdmins(t.Context()), "mail server is down")
	assert.Empty(t, delivered)
	assert.Empty(t, lastEmailedVersion())

	// an email can't be built: nobody gets one, and nothing is recorded
	sendErr = nil
	func() {
		defer mockMailTemplates(string(mailAdminUpdateNotification), "", `{{template "no-such-template"}}`)()
		require.Error(t, SendUpdateNotificationToAdmins(t.Context()))
		assert.Empty(t, delivered)
		assert.Empty(t, lastEmailedVersion())
	}()

	// one of the two emails fails: the error is reported, but the version is recorded so the other admin gets no duplicate
	sendErr = func(msg *sender_service.Message) error {
		if msg.To == user2.EmailTo() {
			return errors.New("rejected")
		}
		return nil
	}
	require.ErrorContains(t, SendUpdateNotificationToAdmins(t.Context()), "rejected")
	assert.Len(t, delivered, 1)
	assert.Equal(t, "1.26.0", lastEmailedVersion())

	sendErr, delivered = nil, nil
	require.NoError(t, SendUpdateNotificationToAdmins(t.Context()))
	assert.Empty(t, delivered)

	// the next version is announced to both admins, once
	require.NoError(t, updatechecker.UpdateRemoteVersion(t.Context(), "1.26.1"))
	require.NoError(t, SendUpdateNotificationToAdmins(t.Context()))
	assert.Len(t, delivered, 2)
	assert.Equal(t, "1.26.1", lastEmailedVersion())
	require.NoError(t, SendUpdateNotificationToAdmins(t.Context()))
	assert.Len(t, delivered, 2)

	// the mail server is down for the following version: the record goes back to the last announced one
	delivered = nil
	require.NoError(t, updatechecker.UpdateRemoteVersion(t.Context(), "1.27.0"))
	sendErr = func(*sender_service.Message) error { return errors.New("mail server is down") }
	require.Error(t, SendUpdateNotificationToAdmins(t.Context()))
	assert.Equal(t, "1.26.1", lastEmailedVersion())
	sendErr = nil
	require.NoError(t, SendUpdateNotificationToAdmins(t.Context()))
	assert.Len(t, delivered, 2)
	assert.Equal(t, "1.27.0", lastEmailedVersion())
}
