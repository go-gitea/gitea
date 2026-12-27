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

func TestSecurityNotifyMails(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	defer test.MockVariableValue(&setting.MailService, &setting.Mailer{From: "Gitea", FromEmail: "noreply@example.com"})()
	defer test.MockVariableValue(&setting.AppURL, "https://example.com/")()

	var sent []*sender_service.Message
	defer test.MockVariableValue(&SendAsync, func(msgs ...*sender_service.Message) { sent = append(sent, msgs...) })()

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	user.EmailNotificationsPreference = user_model.EmailNotificationsDisabled // security mails are sent regardless of the preference
	// the unit tests use the mock locale, which prints the key and its arguments
	const settingsLink = "mail.security.not_you%!(EXTRA string=https://example.com/user/settings/security)"

	t.Run("PasswordChanged", func(t *testing.T) {
		sent = nil
		SendPasswordChangedMail(user)
		require.Len(t, sent, 1)
		assert.Equal(t, user.EmailTo(), sent[0].To)
		assert.Equal(t, "mail.security.password_changed", sent[0].Subject)
		assert.Contains(t, sent[0].Body, "mail.security.password_changed.text%!(EXTRA string=user2, ")
		assert.Contains(t, sent[0].Body, settingsLink)
	})

	t.Run("PrimaryEmailChanged", func(t *testing.T) {
		sent = nil
		SendPrimaryEmailChangedMail(user, "old@example.com", "new<b>@example.com")
		require.Len(t, sent, 1)
		assert.Equal(t, "old@example.com", sent[0].To) // the old address, not the user's current one
		assert.Equal(t, "mail.security.primary_email_changed", sent[0].Subject)
		assert.Contains(t, sent[0].Body, "string=old@example.com, string=new&lt;b&gt;@example.com)")
		assert.Contains(t, sent[0].Body, settingsLink)

		sent = nil
		SendPrimaryEmailChangedMail(user, "", "new@example.com")
		assert.Empty(t, sent)
	})

	t.Run("TwoFactor", func(t *testing.T) {
		sent = nil
		SendTwoFactorEnabledMail(user)
		SendTwoFactorDisabledMail(user)
		require.Len(t, sent, 2)
		assert.Equal(t, "mail.security.twofa_enabled", sent[0].Subject)
		assert.Contains(t, sent[0].Body, "mail.security.twofa_enabled.text%!(EXTRA string=user2, ")
		assert.Equal(t, "mail.security.twofa_disabled", sent[1].Subject)
		assert.Contains(t, sent[1].Body, "mail.security.twofa_disabled.text%!(EXTRA string=user2, ")
		assert.Contains(t, sent[1].Body, settingsLink)
	})

	t.Run("SecurityKeysRemoved", func(t *testing.T) {
		sent = nil
		SendSecurityKeysRemovedMail(user, "<i>key</i>")
		require.Len(t, sent, 1)
		assert.Equal(t, user.EmailTo(), sent[0].To)
		assert.Equal(t, "mail.security.keys_removed", sent[0].Subject)
		assert.Contains(t, sent[0].Body, "mail.security.keys_removed.text_1%!(EXTRA string=user2, ")
		assert.Contains(t, sent[0].Body, "<li>&lt;i&gt;key&lt;/i&gt;</li>")
		assert.Contains(t, sent[0].Body, settingsLink)

		sent = nil
		SendSecurityKeysRemovedMail(user, "key 1", "key 2")
		require.Len(t, sent, 1)
		assert.Contains(t, sent[0].Body, "mail.security.keys_removed.text_n%!(EXTRA string=user2, ")
		assert.Contains(t, sent[0].Body, "<li>key 1</li><li>key 2</li>")

		sent = nil
		SendSecurityKeysRemovedMail(user)
		assert.Empty(t, sent)
	})

	t.Run("SecurityKeyAdded", func(t *testing.T) {
		sent = nil
		SendSecurityKeyAddedMail(user, "<i>key</i>")
		require.Len(t, sent, 1)
		assert.Equal(t, user.EmailTo(), sent[0].To)
		assert.Equal(t, "mail.security.key_added", sent[0].Subject)
		assert.Contains(t, sent[0].Body, "string=&lt;i&gt;key&lt;/i&gt;)")
		assert.Contains(t, sent[0].Body, settingsLink)
	})

	t.Run("RecoveryKeyRegenerated", func(t *testing.T) {
		sent = nil
		SendTwoFactorRecoveryKeyRegeneratedMail(user)
		require.Len(t, sent, 1)
		assert.Equal(t, user.EmailTo(), sent[0].To)
		assert.Equal(t, "mail.security.twofa_recovery_key_regenerated", sent[0].Subject)
		assert.Contains(t, sent[0].Body, "mail.security.twofa_recovery_key_regenerated.text%!(EXTRA string=user2, ")
		assert.Contains(t, sent[0].Body, settingsLink)
	})

	t.Run("NotMailable", func(t *testing.T) {
		sent = nil
		inactive := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 9})
		require.False(t, inactive.IsActive)
		org := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})
		for _, u := range []*user_model.User{inactive, org} {
			SendPasswordChangedMail(u)
			SendPrimaryEmailChangedMail(u, "old@example.com", "new@example.com")
			SendTwoFactorEnabledMail(u)
			SendTwoFactorDisabledMail(u)
			SendSecurityKeysRemovedMail(u, "key")
			SendSecurityKeyAddedMail(u, "key")
			SendTwoFactorRecoveryKeyRegeneratedMail(u)
		}
		assert.Empty(t, sent)

		defer test.MockVariableValue(&setting.MailService, nil)()
		SendPasswordChangedMail(user)
		assert.Empty(t, sent)
	})
}
