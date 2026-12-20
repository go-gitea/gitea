// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"bytes"
	"context"
	"fmt"
	"net/url"

	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	"gitea.dev/models/renderhelper"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/base"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/translation"
	sender_service "gitea.dev/services/mailer/sender"
)

const tplCommitCommentMail templates.TplName = "mail/repo/commit_comment"

// MailCommitComment sends email notifications for a new commit comment to the commit author,
// previous commenters, repository watchers, and directly mentioned users.
func MailCommitComment(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, commitSHA string, comment *issues_model.Comment, mentions []*user_model.User) error {
	if setting.MailService == nil || doer == nil || repo == nil || comment == nil {
		return nil
	}

	candidateIDs := make(container.Set[int64])
	mentionedIDs := make(container.Set[int64])

	for _, u := range mentions {
		if u != nil && u.ID > 0 && u.ID != doer.ID {
			candidateIDs.Add(u.ID)
			mentionedIDs.Add(u.ID)
		}
	}

	if posterIDs, err := issues_model.FindCommitCommentPosterIDs(ctx, repo.ID, commitSHA); err == nil {
		for _, id := range posterIDs {
			if id > 0 && id != doer.ID {
				candidateIDs.Add(id)
			}
		}
	}

	if watches, err := repo_model.GetWatchers(ctx, repo.ID); err == nil {
		for _, w := range watches {
			if w.UserID > 0 && w.UserID != doer.ID {
				candidateIDs.Add(w.UserID)
			}
		}
	}

	if gitRepo, err := git.OpenRepository(ctx, repo); err == nil {
		defer gitRepo.Close()
		if commit, err := gitRepo.GetCommit(ctx, commitSHA); err == nil && commit.Author != nil && commit.Author.Email != "" {
			if author, err := user_model.GetUserByEmail(ctx, commit.Author.Email); err == nil && author.ID != doer.ID {
				candidateIDs.Add(author.ID)
			}
		}
	}

	if ignorers, err := repo_model.GetRepoIgnorersIDs(ctx, repo.ID); err == nil {
		for _, id := range ignorers {
			if !mentionedIDs.Contains(id) {
				candidateIDs.Remove(id)
			}
		}
	}

	if len(candidateIDs) == 0 {
		return nil
	}

	users, err := user_model.GetMailableUsersByIDs(ctx, candidateIDs.Values(), len(mentionedIDs) > 0)
	if err != nil {
		return err
	}

	rctx := renderhelper.NewRenderContextRepoComment(ctx, repo).WithUseAbsoluteLink(true)
	renderedBody, err := markdown.RenderString(rctx, comment.Content)
	if err != nil {
		return err
	}

	shortSHA := base.ShortSha(commitSHA)
	link := fmt.Sprintf("%s/commit/%s#%s", repo.HTMLURL(ctx), url.PathEscape(commitSHA), comment.HashTag())
	subject := fmt.Sprintf("[%s] Commit comment on %s", repo.FullName(), shortSHA)
	msgID := fmt.Sprintf("<%s/commit/%s/comment/%d@%s>", repo.FullName(), commitSHA, comment.ID, setting.AppDomain)
	fromName := fromDisplayName(doer)

	msgs := make([]*sender_service.Message, 0, len(users))
	for _, recipient := range users {
		if recipient.ID == doer.ID {
			continue
		}
		isMention := mentionedIDs.Contains(recipient.ID)
		if recipient.EmailNotificationsPreference == user_model.EmailNotificationsOnMention && !isMention {
			continue
		}
		if !access_model.CheckRepoUnitUser(ctx, repo, recipient, unit.TypeCode) {
			continue
		}

		locale := translation.NewLocale(recipient.Language)
		mailMeta := map[string]any{
			"locale":    locale,
			"Doer":      doer,
			"Subject":   subject,
			"ShortSHA":  shortSHA,
			"TreePath":  comment.TreePath,
			"Line":      comment.UnsignedLine(),
			"Body":      renderedBody,
			"Link":      link,
			"IsMention": isMention,
		}
		var mailBody bytes.Buffer
		if err := LoadedTemplates().BodyTemplates.ExecuteTemplate(&mailBody, string(tplCommitCommentMail), mailMeta); err != nil {
			log.Error("ExecuteTemplate [%s]: %v", tplCommitCommentMail, err)
			continue
		}
		msg := sender_service.NewMessageFrom(recipient.EmailTo(), fromName, setting.MailService.FromEmail, subject, mailBody.String())
		msg.Info = subject
		msg.SetHeader("Message-ID", msgID)
		msgs = append(msgs, msg)
	}

	if len(msgs) > 0 {
		SendAsync(msgs...)
	}
	return nil
}
