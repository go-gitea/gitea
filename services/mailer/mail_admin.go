// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/translation"
	"gitea.dev/modules/updatechecker"
	sender_service "gitea.dev/services/mailer/sender"
)

const mailAdminUpdateNotification templates.TplName = "mail/admin/update_notification"

// sendSync sends an email and waits for the result (make it mockable)
var sendSync = func(msg *sender_service.Message) error {
	return sender_service.Send(sender, msg)
}

// SendUpdateNotificationToAdmins emails the administrators when a new Gitea version is available, once per version.
// It needs the remote version to be fetched by the update checker first.
func SendUpdateNotificationToAdmins(ctx context.Context) error {
	if setting.MailService == nil {
		return nil
	}
	needEmail, currentVersion, newVersion := updatechecker.GetNeedEmailNotification(ctx)
	if !needEmail {
		return nil
	}
	msgs, err := composeUpdateNotificationsToAdmins(ctx, currentVersion, newVersion)
	if err != nil || len(msgs) == 0 {
		return err
	}

	// Record the version before sending anything: if it can't be recorded, no email is sent,
	// otherwise the same emails would be sent again on every run.
	lastEmailedVersion, err := updatechecker.GetLastEmailedVersion(ctx)
	if err != nil {
		return err
	}
	if err := updatechecker.UpdateLastEmailedVersion(ctx, newVersion); err != nil {
		return err
	}

	sent, sendErr := sendUpdateNotifications(msgs)
	if sent == 0 {
		// nobody was notified (for example the mail server is down), so try again on the next run
		if err := updatechecker.UpdateLastEmailedVersion(ctx, lastEmailedVersion); err != nil {
			sendErr = errors.Join(sendErr, err)
		}
	}
	// if only some emails failed, the version stays recorded, the others must not get the email twice
	return sendErr
}

// composeUpdateNotificationsToAdmins builds the update notification emails for all active admin users,
// except the ones who disabled email notifications. No email is returned if any of them can't be built.
func composeUpdateNotificationsToAdmins(ctx context.Context, currentVersion, newVersion string) ([]*sender_service.Message, error) {
	if setting.MailService == nil {
		return nil, nil
	}

	// not SearchUsers: without an actor it only finds the users with a public profile
	admins, err := user_model.GetActiveAdminUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get admin users: %w", err)
	}

	msgs := make([]*sender_service.Message, 0, len(admins))
	for _, admin := range admins {
		if admin.EmailNotificationsPreference == user_model.EmailNotificationsDisabled {
			continue
		}
		msg, err := composeUpdateNotificationToAdmin(admin, currentVersion, newVersion)
		if err != nil {
			return nil, fmt.Errorf("admin %s (%d): %w", admin.Name, admin.ID, err)
		}
		msgs = append(msgs, msg)
	}
	return msgs, nil
}

// sendUpdateNotifications sends the update notification emails one by one and waits for the results,
// it returns how many of them were accepted by the mail server and the errors of the others.
// It doesn't use the mail queue, because the caller needs to know whether the administrators were notified.
func sendUpdateNotifications(msgs []*sender_service.Message) (sent int, err error) {
	if setting.MailService == nil {
		return 0, nil
	}
	var errs []error
	for _, msg := range msgs {
		if err := sendSync(msg); err != nil {
			errs = append(errs, fmt.Errorf("failed to send email (%s): %w", msg.Info, err))
			continue
		}
		sent++
	}
	return sent, errors.Join(errs...)
}

func composeUpdateNotificationToAdmin(admin *user_model.User, currentVersion, newVersion string) (*sender_service.Message, error) {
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

	msg := sender_service.NewMessage(admin.EmailTo(), sanitizeSubject(subject), content.String())
	msg.Info = fmt.Sprintf("UID: %d, update notification, current: %s, new: %s", admin.ID, currentVersion, newVersion)
	return msg, nil
}
