// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"bytes"
	"context"
	"fmt"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/translation"
	sender_service "gitea.dev/services/mailer/sender"
)

const mailAdminUpdateNotification templates.TplName = "mail/admin/update_notification"

// SendUpdateNotificationToAdmins sends an update notification email to all active admin users,
// except the ones who disabled email notifications.
func SendUpdateNotificationToAdmins(ctx context.Context, currentVersion, newVersion string) error {
	if setting.MailService == nil {
		return nil
	}

	admins, _, err := user_model.SearchUsers(ctx, user_model.SearchUserOptions{
		Types:           []user_model.UserType{user_model.UserTypeIndividual},
		IsAdmin:         optional.Some(true),
		IsActive:        optional.Some(true),
		IsProhibitLogin: optional.Some(false),
	})
	if err != nil {
		return fmt.Errorf("failed to get admin users: %w", err)
	}

	// build all messages before queueing any, so a template error queues none and the next run retries without duplicates
	msgs := make([]*sender_service.Message, 0, len(admins))
	for _, admin := range admins {
		if admin.EmailNotificationsPreference == user_model.EmailNotificationsDisabled {
			continue
		}
		msg, err := newUpdateNotificationMessage(admin, currentVersion, newVersion)
		if err != nil {
			return fmt.Errorf("admin %s (%d): %w", admin.Name, admin.ID, err)
		}
		msgs = append(msgs, msg)
	}
	SendAsync(msgs...) // delivery failures are only logged by the mail queue, they are not retried
	return nil
}

func newUpdateNotificationMessage(admin *user_model.User, currentVersion, newVersion string) (*sender_service.Message, error) {
	locale := translation.NewLocale(admin.Language)
	subject := locale.TrString("mail.admin.update_notification.subject", newVersion)
	data := map[string]any{
		"locale":         locale,
		"Subject":        subject,
		"DisplayName":    admin.DisplayName(),
		"CurrentVersion": currentVersion,
		"NewVersion":     newVersion,
	}

	var content bytes.Buffer
	if err := LoadedTemplates().BodyTemplates.ExecuteTemplate(&content, string(mailAdminUpdateNotification), data); err != nil {
		return nil, fmt.Errorf("failed to execute email template: %w", err)
	}

	msg := sender_service.NewMessage(admin.EmailTo(), subject, content.String())
	msg.Info = fmt.Sprintf("UID: %d, update notification, current: %s, new: %s", admin.ID, currentVersion, newVersion)
	return msg, nil
}
