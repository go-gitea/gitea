// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"time"

	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	security_report_model "gitea.dev/models/security_report"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/translation"
	sender_service "gitea.dev/services/mailer/sender"
)

const tplSecurityReport templates.TplName = "mail/repo/security_report"

// generateMessageIDForSecurityReport without a suffix is the ID of the first mail, which the later mails reply to
func generateMessageIDForSecurityReport(report *security_report_model.Report, suffix string) string {
	return fmt.Sprintf("<%s/security/reports/%d%s@%s>", report.Repo.FullName(), report.Index, suffix, setting.AppDomain)
}

// MailNewSecurityReport notifies the triagers, rechecked because access rows of org repos carry the repo-wide mode
func MailNewSecurityReport(ctx context.Context, doer *user_model.User, report *security_report_model.Report) {
	if setting.MailService == nil || !loadSecurityReportRepo(ctx, report) {
		return
	}
	ids, err := access_model.GetUserIDsWithAnyUnitAccess(ctx, report.Repo, perm.AccessModeWrite, unit.TypeSecurityReports)
	if err != nil {
		log.Error("GetUserIDsWithAnyUnitAccess(%d): %v", report.RepoID, err)
		return
	}
	recipients := securityReportRecipients(ctx, doer, report, ids, func(perms security_report_model.Permissions) bool { return perms.IsTriager })
	sendSecurityReportMail(doer, report, recipients, "mail.security_report.created", "")
}

func MailSecurityReportCommented(ctx context.Context, doer *user_model.User, report *security_report_model.Report, comment *security_report_model.Activity) {
	mailSecurityReportParticipants(ctx, doer, report, comment.IsInternal, "mail.security_report.commented", fmt.Sprintf("/comments/%d", comment.ID))
}

func MailSecurityReportStateChanged(ctx context.Context, doer *user_model.User, report *security_report_model.Report) {
	mailSecurityReportParticipants(ctx, doer, report, false, "mail.security_report.state_changed", fmt.Sprintf("/state/%d", time.Now().UnixNano()))
}

func mailSecurityReportParticipants(ctx context.Context, doer *user_model.User, report *security_report_model.Report, triagersOnly bool, localeKey, threadSuffix string) {
	if setting.MailService == nil || !loadSecurityReportRepo(ctx, report) {
		return
	}
	ids, err := security_report_model.GetParticipantIDs(ctx, report)
	if err != nil {
		log.Error("GetParticipantIDs(%d): %v", report.ID, err)
		return
	}
	recipients := securityReportRecipients(ctx, doer, report, ids, func(perms security_report_model.Permissions) bool {
		return perms.IsTriager || (perms.CanComment && !triagersOnly)
	})
	sendSecurityReportMail(doer, report, recipients, localeKey, threadSuffix)
}

func loadSecurityReportRepo(ctx context.Context, report *security_report_model.Report) bool {
	if err := report.LoadRepo(ctx); err != nil {
		log.Error("LoadRepo(%d): %v", report.ID, err)
		return false
	}
	return true
}

// securityReportRecipients rechecks every recipient, who may have lost access since taking part
func securityReportRecipients(ctx context.Context, doer *user_model.User, report *security_report_model.Report, ids container.Set[int64], canReceive func(security_report_model.Permissions) bool) []*user_model.User {
	ids.Remove(doer.ID)
	recipients, err := user_model.GetMailableUsersByIDs(ctx, ids.Values(), false)
	if err != nil {
		log.Error("GetMailableUsersByIDs: %v", err)
		return nil
	}
	return slices.DeleteFunc(recipients, func(user *user_model.User) bool {
		perms, err := security_report_model.UserPermissions(ctx, user, report)
		if err != nil {
			log.Error("UserPermissions(%d, %d): %v", user.ID, report.ID, err)
			return true
		}
		return !canReceive(perms)
	})
}

func sendSecurityReportMail(doer *user_model.User, report *security_report_model.Report, recipients []*user_model.User, localeKey, threadSuffix string) {
	langMap := make(map[string][]*user_model.User)
	for _, user := range recipients {
		langMap[user.Language] = append(langMap[user.Language], user)
	}
	for lang, tos := range langMap {
		mailSecurityReportToLang(doer, report, localeKey, threadSuffix, lang, tos)
	}
}

// mailSecurityReportToLang only names the report by number, its title can reveal the vulnerability
func mailSecurityReportToLang(doer *user_model.User, report *security_report_model.Report, localeKey, threadSuffix, lang string, tos []*user_model.User) {
	locale := translation.NewLocale(lang)
	subject := locale.TrString("mail.security_report.subject", report.Repo.FullName(), report.Index)
	link := report.Repo.HTMLURL() + fmt.Sprintf("/security/reports/%d", report.Index)
	mailMeta := map[string]any{
		"locale":   locale,
		"Subject":  subject,
		"TextKey":  localeKey,
		"Language": locale.Language(),
		"DoerName": doer.Name,
		"Title":    fmt.Sprintf("#%d", report.Index),
		"Link":     link,
		"RepoName": report.Repo.FullName(),
		"RepoLink": report.Repo.HTMLURL(),
	}

	var mailBody bytes.Buffer
	if err := LoadedTemplates().BodyTemplates.ExecuteTemplate(&mailBody, string(tplSecurityReport), mailMeta); err != nil {
		log.Error("ExecuteTemplate [%s]: %v", tplSecurityReport, err)
		return
	}

	threadID, messageID := generateMessageIDForSecurityReport(report, ""), generateMessageIDForSecurityReport(report, threadSuffix)
	msgs := make([]*sender_service.Message, 0, len(tos))
	for _, to := range tos {
		msg := sender_service.NewMessageFrom(to.EmailTo(), fromDisplayName(doer), setting.MailService.FromEmail, subject, mailBody.String())
		msg.Info = subject
		msg.SetHeader("Message-ID", messageID)
		if messageID != threadID {
			msg.SetHeader("In-Reply-To", threadID)
			msg.SetHeader("References", threadID)
		}
		msgs = append(msgs, msg)
	}
	SendAsync(msgs...)
}
