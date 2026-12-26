// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"html/template"
	"io"
	"mime/quotedprintable"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	texttmpl "text/template"
	"time"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/asymkey"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	"gitea.dev/models/gituser"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/system"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"
	"gitea.dev/services/attachment"
	issue_service "gitea.dev/services/issue"
	sender_service "gitea.dev/services/mailer/sender"
	notify_service "gitea.dev/services/notify"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const subjectTpl = `
{{.SubjectPrefix}}[{{.Repo}}] @{{.Doer.Name}} #{{.Issue.Index}} - {{.Issue.Title}}
`

const bodyTpl = `
<!DOCTYPE html>
<html>
<head>
	<meta http-equiv="Content-Type" content="text/html; charset=utf-8" />
	<title>{{.Subject}}</title>
</head>

<body>
	<p>{{.Body}}</p>
	<p><a href="{{.Link}}">#{{.Issue.Index}}</a>.</p>
</body>
</html>
`

func prepareMailerTest(t *testing.T) (doer *user_model.User, repo *repo_model.Repository, issue *issues_model.Issue, comment *issues_model.Comment) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	setting.MailService = &setting.Mailer{From: "test@gitea.com"}
	setting.AppURL = "https://try.gitea.io/"

	doer = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	repo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1, Owner: doer})
	issue = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1, Repo: repo, Poster: doer})
	comment = unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{ID: 2, Issue: issue})
	require.NoError(t, issue.LoadRepo(t.Context()))
	return doer, repo, issue, comment
}

func prepareMailerBase64Test(t *testing.T) (doer *user_model.User, repo *repo_model.Repository, issue *issues_model.Issue, att1, att2 *repo_model.Attachment) {
	user, repo, issue, comment := prepareMailerTest(t)
	setting.MailService.EmbedAttachmentImages = true

	att1, err := attachment.NewAttachment(t.Context(), &repo_model.Attachment{
		RepoID:     repo.ID,
		IssueID:    issue.ID,
		UploaderID: user.ID,
		CommentID:  comment.ID,
		Name:       "test.png",
	}, bytes.NewReader([]byte("\x89\x50\x4e\x47\x0d\x0a\x1a\x0a")), 8)
	require.NoError(t, err)

	att2, err = attachment.NewAttachment(t.Context(), &repo_model.Attachment{
		RepoID:     repo.ID,
		IssueID:    issue.ID,
		UploaderID: user.ID,
		CommentID:  comment.ID,
		Name:       "test.png",
	}, bytes.NewReader([]byte("\x89\x50\x4e\x47\x0d\x0a\x1a\x0a"+strings.Repeat("\x00", 1024))), 8+1024)
	require.NoError(t, err)

	return user, repo, issue, att1, att2
}

func mockMailTemplates(name, subjectTmpl, bodyTmpl string) func() {
	return templates.MailRenderer().MockTemplate(name, subjectTmpl, bodyTmpl)
}

func TestComposeIssueComment(t *testing.T) {
	doer, _, issue, comment := prepareMailerTest(t)

	markup.Init(&markup.RenderHelperFuncs{
		IsUsernameMentionable: func(ctx context.Context, username string) bool {
			return username == doer.Name
		},
	})

	defer test.MockVariableValue(&setting.IncomingEmail.Enabled, true)()
	defer mockMailTemplates("mail/repo/issue/comment", subjectTpl, bodyTpl)()

	recipients := []*user_model.User{{Name: "Test", Email: "test@gitea.com"}, {Name: "Test2", Email: "test2@gitea.com"}}
	msgs, err := composeIssueCommentMessages(t.Context(), &mailComment{
		Issue: issue, Doer: doer, ActionType: activities_model.ActionCommentIssue,
		Content: fmt.Sprintf("test @%s %s#%d body", doer.Name, issue.Repo.FullName(), issue.Index),
		Comment: comment,
	}, "en-US", recipients, false, "issue comment")
	assert.NoError(t, err)
	assert.Len(t, msgs, 2)
	gomailMsg := msgs[0].ToMessage()
	replyTo := gomailMsg.GetGenHeader("Reply-To")[0]
	subject := gomailMsg.GetGenHeader("Subject")[0]

	assert.Len(t, gomailMsg.GetAddrHeader("To"), 1, "exactly one recipient is expected in the To field")
	tokenRegex := regexp.MustCompile(`\Aincoming\+(.+)@localhost\z`)
	assert.Regexp(t, tokenRegex, replyTo)
	token := tokenRegex.FindAllStringSubmatch(replyTo, 1)[0][1]
	assert.Equal(t, "Re: ", subject[:4], "Comment reply subject should contain Re:")
	assert.Equal(t, "Re: [user2/repo1] @user2 #1 - issue1", subject)
	assert.Equal(t, "<user2/repo1/issues/1@localhost>", gomailMsg.GetGenHeader("In-Reply-To")[0], "In-Reply-To header doesn't match")
	assert.ElementsMatch(t, []string{"<user2/repo1/issues/1@localhost>", "<reply-" + token + "@localhost>"}, gomailMsg.GetGenHeader("References"), "References header doesn't match")
	assert.Equal(t, "<user2/repo1/issues/1/comment/2@localhost>", gomailMsg.GetGenHeader("Message-ID")[0], "Message-ID header doesn't match")
	assert.Equal(t, "<mailto:"+replyTo+">", gomailMsg.GetGenHeader("List-Post")[0])
	assert.Len(t, gomailMsg.GetGenHeader("List-Unsubscribe"), 2) // url + mailto

	var buf bytes.Buffer
	_, err = gomailMsg.WriteTo(&buf)
	require.NoError(t, err)

	b, err := io.ReadAll(quotedprintable.NewReader(&buf))
	assert.NoError(t, err)

	// text/plain
	assert.Contains(t, string(b), fmt.Sprintf(`( %s )`, doer.HTMLURL(t.Context())))
	assert.Contains(t, string(b), fmt.Sprintf(`( %s )`, issue.HTMLURL(t.Context())))

	// text/html
	assert.Contains(t, string(b), fmt.Sprintf(`href="%s"`, doer.HTMLURL(t.Context())))
	assert.Contains(t, string(b), fmt.Sprintf(`href="%s"`, issue.HTMLURL(t.Context())))
}

func TestMailMentionsComment(t *testing.T) {
	doer, _, issue, comment := prepareMailerTest(t)
	comment.Poster = doer
	defer mockMailTemplates("mail/repo/issue/comment", subjectTpl, bodyTpl)()
	mails := 0

	defer test.MockVariableValue(&SendAsync, func(msgs ...*sender_service.Message) {
		mails = len(msgs)
	})()

	err := MailParticipantsComment(t.Context(), comment, activities_model.ActionCommentIssue, issue, []*user_model.User{})
	require.NoError(t, err)
	assert.Equal(t, 3, mails)
}

func TestMailParticipantsOnMentionCustomWatch(t *testing.T) {
	doer, repo, issue, comment := prepareMailerTest(t)
	comment.Poster = doer
	defer mockMailTemplates("mail/repo/issue/comment", subjectTpl, bodyTpl)()

	// users 4 and 9 only get mail on mention and watch repo 1 with all activity
	customWatcher := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	allWatcher := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 9})
	require.NoError(t, repo_model.WatchRepoWithOptions(t.Context(), customWatcher, repo, repo_model.WatchOptions{Mode: repo_model.WatchModeCustom, WatchPullRequests: true, WatchIssues: true, WatchReleases: true}))

	var recipients []string
	defer test.MockVariableValue(&SendAsync, func(msgs ...*sender_service.Message) {
		for _, msg := range msgs {
			recipients = append(recipients, msg.To)
		}
	})()

	require.NoError(t, MailParticipantsComment(t.Context(), comment, activities_model.ActionCommentIssue, issue, nil))
	assert.Contains(t, recipients, customWatcher.Email)
	assert.NotContains(t, recipients, allWatcher.Email)
}

func TestMailsSkipBots(t *testing.T) {
	doer, repo, issue, comment := prepareMailerTest(t)
	comment.Poster = doer
	var recipients []string
	defer test.MockVariableValue(&SendAsync, func(msgs ...*sender_service.Message) {
		for _, msg := range msgs {
			recipients = append(recipients, msg.To)
		}
	})()

	require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 5, Type: user_model.UserTypeBot}, "type"))
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	bot := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	require.NoError(t, SendIssueAssignedMail(t.Context(), issue, doer, "", comment, []*user_model.User{user, bot}))
	require.NoError(t, MailParticipantsComment(t.Context(), comment, activities_model.ActionCommentIssue, issue, []*user_model.User{bot}))
	require.NoError(t, SendRepoTransferNotifyMail(t.Context(), doer, bot, repo))
	SendCollaboratorMail(bot, doer, repo)
	SendRegisterNotifyMail(bot)
	assert.Contains(t, recipients, user.Email)
	assert.NotContains(t, strings.Join(recipients, " "), bot.Email)
}

func TestComposeIssueMessage(t *testing.T) {
	doer, _, issue, _ := prepareMailerTest(t)

	defer mockMailTemplates("mail/repo/issue/new", subjectTpl, bodyTpl)()
	recipients := []*user_model.User{{Name: "Test", Email: "test@gitea.com"}, {Name: "Test2", Email: "test2@gitea.com"}}
	msgs, err := composeIssueCommentMessages(t.Context(), &mailComment{
		Issue: issue, Doer: doer, ActionType: activities_model.ActionCreateIssue,
		Content: "test body",
	}, "en-US", recipients, false, "issue create")
	assert.NoError(t, err)
	assert.Len(t, msgs, 2)

	gomailMsg := msgs[0].ToMessage()
	mailto := gomailMsg.GetAddrHeader("To")
	subject := gomailMsg.GetGenHeader("Subject")
	messageID := gomailMsg.GetGenHeader("Message-ID")
	inReplyTo := gomailMsg.GetGenHeader("In-Reply-To")
	references := gomailMsg.GetGenHeader("References")

	assert.Len(t, mailto, 1, "exactly one recipient is expected in the To field")
	assert.Equal(t, "[user2/repo1] @user2 #1 - issue1", subject[0])
	assert.Equal(t, "<user2/repo1/issues/1@localhost>", inReplyTo[0], "In-Reply-To header doesn't match")
	assert.Equal(t, "<user2/repo1/issues/1@localhost>", references[0], "References header doesn't match")
	assert.Equal(t, "<user2/repo1/issues/1@localhost>", messageID[0], "Message-ID header doesn't match")
	assert.Empty(t, gomailMsg.GetGenHeader("List-Post"))         // incoming mail feature disabled
	assert.Len(t, gomailMsg.GetGenHeader("List-Unsubscribe"), 1) // url without mailto
}

func TestTemplateSelection(t *testing.T) {
	t.Run("legacy custom template", func(t *testing.T) {
		restoreCustomPath := test.MockVariableValue(&setting.CustomPath, t.TempDir())
		t.Cleanup(func() {
			restoreCustomPath()
			require.NoError(t, templates.MailRendererReload())
		})
		templatePath := filepath.Join(setting.CustomPath, "templates/mail/repo/issue")
		require.NoError(t, os.MkdirAll(templatePath, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(templatePath, "default.tmpl"), []byte("custom subject\n---\ncustom body"), 0o644))
		require.NoError(t, templates.MailRendererReload())

		for _, name := range []string{"mail/repo/issue/default", "repo/issue/default"} {
			var subject, body bytes.Buffer
			require.NoError(t, LoadedTemplates().SubjectTemplates.ExecuteTemplate(&subject, name, nil))
			require.NoError(t, LoadedTemplates().BodyTemplates.ExecuteTemplate(&body, name, nil))
			assert.Equal(t, "custom subject\n", subject.String())
			assert.Equal(t, "\ncustom body", body.String())
		}
	})

	for _, name := range []string{"base/footer", "base/head"} {
		assert.True(t, LoadedTemplates().BodyTemplates.HasTemplate("mail/"+name))
		assert.True(t, LoadedTemplates().BodyTemplates.HasTemplate(name))
		assert.NotContains(t, LoadedTemplates().TemplateNames, "mail/"+name)
		var rendered bytes.Buffer
		require.NoError(t, LoadedTemplates().BodyTemplates.ExecuteTemplate(&rendered, name, "test"))
	}

	doer, repo, issue, comment := prepareMailerTest(t)
	recipients := []*user_model.User{{Name: "Test", Email: "test@gitea.com"}}

	defer mockMailTemplates("mail/repo/issue/default", "repo/issue/default/subject", "repo/issue/default/body")()
	defer mockMailTemplates("mail/repo/issue/new", "repo/issue/new/subject", "repo/issue/new/body")()
	defer mockMailTemplates("mail/repo/pull/comment", "repo/pull/comment/subject", "repo/pull/comment/body")()
	defer mockMailTemplates("mail/repo/issue/close", "", "repo/issue/close/body")() // Must default to a fallback subject

	expect := func(t *testing.T, msg *sender_service.Message, expSubject, expBody string) {
		subject := msg.ToMessage().GetGenHeader("Subject")
		msgbuf := new(bytes.Buffer)
		_, _ = msg.ToMessage().WriteTo(msgbuf)
		wholemsg := msgbuf.String()
		assert.Equal(t, []string{expSubject}, subject)
		assert.Contains(t, wholemsg, expBody)
	}

	msg := testComposeIssueCommentMessage(t, &mailComment{
		Issue: issue, Doer: doer, ActionType: activities_model.ActionCreateIssue,
		Content: "test body",
	}, recipients, false, "TestTemplateSelection")
	expect(t, msg, "repo/issue/new/subject", "repo/issue/new/body")

	msg = testComposeIssueCommentMessage(t, &mailComment{
		Issue: issue, Doer: doer, ActionType: activities_model.ActionCommentIssue,
		Content: "test body", Comment: comment,
	}, recipients, false, "TestTemplateSelection")
	expect(t, msg, "repo/issue/default/subject", "repo/issue/default/body")

	pull := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2, Repo: repo, Poster: doer})
	comment = unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{ID: 4, Issue: pull})
	msg = testComposeIssueCommentMessage(t, &mailComment{
		Issue: pull, Doer: doer, ActionType: activities_model.ActionCommentPull,
		Content: "test body", Comment: comment,
	}, recipients, false, "TestTemplateSelection")
	expect(t, msg, "repo/pull/comment/subject", "repo/pull/comment/body")

	msg = testComposeIssueCommentMessage(t, &mailComment{
		Issue: issue, Doer: doer, ActionType: activities_model.ActionCloseIssue,
		Content: "test body", Comment: comment,
	}, recipients, false, "TestTemplateSelection")
	expect(t, msg, "Re: [user2/repo1] issue1 (#1)", "repo/issue/close/body")
}

func TestTemplateServices(t *testing.T) {
	doer, _, issue, comment := prepareMailerTest(t)
	assert.NoError(t, issue.LoadRepo(t.Context()))

	expect := func(t *testing.T, issue *issues_model.Issue, comment *issues_model.Comment, doer *user_model.User,
		actionType activities_model.ActionType, fromMention bool, tplSubject, tplBody, expSubject, expBody string,
	) {
		defer mockMailTemplates("mail/repo/issue/default", tplSubject, tplBody)()
		recipients := []*user_model.User{{Name: "Test", Email: "test@gitea.com"}}
		msg := testComposeIssueCommentMessage(t, &mailComment{
			Issue: issue, Doer: doer, ActionType: actionType,
			Content: "test body", Comment: comment,
		}, recipients, fromMention, "TestTemplateServices")

		subject := msg.ToMessage().GetGenHeader("Subject")
		msgbuf := new(bytes.Buffer)
		_, _ = msg.ToMessage().WriteTo(msgbuf)
		wholemsg := msgbuf.String()

		assert.Equal(t, []string{expSubject}, subject)
		assert.Contains(t, wholemsg, "\r\n"+expBody+"\r\n")
	}

	expect(t, issue, comment, doer, activities_model.ActionCommentIssue, false,
		"{{.SubjectPrefix}}[{{.Repo}}]: @{{.Doer.Name}} commented on #{{.Issue.Index}} - {{.Issue.Title}}",
		"//{{.ActionType}},{{.ActionName}},{{if .IsMention}}norender{{end}}//",
		"Re: [user2/repo1]: @user2 commented on #1 - issue1",
		"//issue,comment,//")

	expect(t, issue, comment, doer, activities_model.ActionCommentIssue, true,
		"{{if .IsMention}}must render{{end}}",
		"//subject is: {{.Subject}}//",
		"must render",
		"//subject is: must render//")

	expect(t, issue, comment, doer, activities_model.ActionCommentIssue, true,
		"{{.FallbackSubject}}",
		"//{{.SubjectPrefix}}//",
		"Re: [user2/repo1] issue1 (#1)",
		"//Re: //")
}

func TestNonIssueMailSubjects(t *testing.T) {
	doer, repo, _, _ := prepareMailerTest(t)
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})

	var sent []*sender_service.Message
	defer test.MockVariableValue(&SendAsync, func(msgs ...*sender_service.Message) { sent = append(sent, msgs...) })()

	cases := []struct {
		name       string
		tplName    templates.TplName
		tplSubject string
		send       func()
		expSubject string
	}{
		{"custom", mailAuthResetPassword, "custom: {{.FallbackSubject}}", func() { SendResetPasswordMail(user) }, "custom: mail.reset_password"},
		{"fallback", mailAuthResetPassword, "", func() { SendResetPasswordMail(user) }, "mail.reset_password"},
		{"non-ascii", mailNotifyCollaborator, "Einladung für {{.RepoName}}", func() { SendCollaboratorMail(user, doer, repo) }, "Einladung für user2/repo1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sent = nil
			defer mockMailTemplates(string(c.tplName), c.tplSubject, "<p>{{.Subject}}</p>")()
			c.send()
			require.Len(t, sent, 1)
			assert.Equal(t, c.expSubject, sent[0].Subject)
			assert.Equal(t, "<p>"+c.expSubject+"</p>", sent[0].Body)
		})
	}
}

func testComposeIssueCommentMessage(t *testing.T, ctx *mailComment, recipients []*user_model.User, fromMention bool, info string) *sender_service.Message {
	msgs, err := composeIssueCommentMessages(t.Context(), ctx, "en-US", recipients, fromMention, info)
	assert.NoError(t, err)
	assert.Len(t, msgs, 1)
	return msgs[0]
}

func TestGenerateAdditionalHeadersForIssue(t *testing.T) {
	doer, _, issue, _ := prepareMailerTest(t)

	comment := &mailComment{Issue: issue, Doer: doer}
	recipient := &user_model.User{Name: "test", Email: "test@gitea.com"}

	headers := generateAdditionalHeadersForIssue(t.Context(), comment, "dummy-reason", recipient)

	expected := map[string]string{
		"List-ID":                   "user2/repo1 <repo1.user2.localhost>",
		"List-Archive":              "<https://try.gitea.io/user2/repo1>",
		"X-Gitea-Reason":            "dummy-reason",
		"X-Gitea-Sender":            "user2",
		"X-Gitea-Recipient":         "test",
		"X-Gitea-Recipient-Address": "test@gitea.com",
		"X-Gitea-Repository":        "repo1",
		"X-Gitea-Repository-Path":   "user2/repo1",
		"X-Gitea-Repository-Link":   "https://try.gitea.io/user2/repo1",
		"X-Gitea-Issue-ID":          "1",
		"X-Gitea-Issue-Link":        "https://try.gitea.io/user2/repo1/issues/1",
	}

	for key, value := range expected {
		if assert.Contains(t, headers, key) {
			assert.Equal(t, value, headers[key])
		}
	}
}

func TestGenerateMessageIDForIssue(t *testing.T) {
	_, _, issue, comment := prepareMailerTest(t)
	_, _, pullIssue, _ := prepareMailerTest(t)
	pullIssue.IsPull = true

	for _, testCase := range []struct {
		name       string
		issue      *issues_model.Issue
		comment    *issues_model.Comment
		actionType activities_model.ActionType
		prefix     string
	}{
		{
			"Open Issue", issue, nil, activities_model.ActionCreateIssue,
			fmt.Sprintf("<%s/issues/%d@%s>", issue.Repo.FullName(), issue.Index, setting.AppDomain),
		},
		{
			"Open Pull", pullIssue, nil, activities_model.ActionCreatePullRequest,
			fmt.Sprintf("<%s/pulls/%d@%s>", issue.Repo.FullName(), issue.Index, setting.AppDomain),
		},
		{
			"Comment Issue", issue, comment, activities_model.ActionCommentIssue,
			fmt.Sprintf("<%s/issues/%d/comment/%d@%s>", issue.Repo.FullName(), issue.Index, comment.ID, setting.AppDomain),
		},
		{
			"Comment Pull", pullIssue, comment, activities_model.ActionCommentPull,
			fmt.Sprintf("<%s/pulls/%d/comment/%d@%s>", issue.Repo.FullName(), issue.Index, comment.ID, setting.AppDomain),
		},
		{
			"Close Issue", issue, nil, activities_model.ActionCloseIssue,
			fmt.Sprintf("<%s/issues/%d/close/", issue.Repo.FullName(), issue.Index),
		},
		{
			"Close Pull", pullIssue, nil, activities_model.ActionClosePullRequest,
			fmt.Sprintf("<%s/pulls/%d/close/", issue.Repo.FullName(), issue.Index),
		},
		{
			"Reopen Issue", issue, nil, activities_model.ActionReopenIssue,
			fmt.Sprintf("<%s/issues/%d/reopen/", issue.Repo.FullName(), issue.Index),
		},
		{
			"Reopen Pull", pullIssue, nil, activities_model.ActionReopenPullRequest,
			fmt.Sprintf("<%s/pulls/%d/reopen/", issue.Repo.FullName(), issue.Index),
		},
		{
			"Merge Pull", pullIssue, nil, activities_model.ActionMergePullRequest,
			fmt.Sprintf("<%s/pulls/%d/merge/", issue.Repo.FullName(), issue.Index),
		},
		{
			"Ready Pull", pullIssue, nil, activities_model.ActionPullRequestReadyForReview,
			fmt.Sprintf("<%s/pulls/%d/ready/", issue.Repo.FullName(), issue.Index),
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			got := generateMessageIDForIssue(testCase.issue, testCase.comment, testCase.actionType)
			assert.True(t, strings.HasPrefix(got, testCase.prefix), "%v, want %v", got, testCase.prefix)
		})
	}
}

func TestGenerateMessageIDForRelease(t *testing.T) {
	msgID := generateMessageIDForRelease(&repo_model.Release{
		ID:   1,
		Repo: &repo_model.Repository{OwnerName: "owner", Name: "repo"},
	})
	assert.Equal(t, "<owner/repo/releases/1@localhost>", msgID)
}

func TestFromDisplayName(t *testing.T) {
	tmpl, err := texttmpl.New("mailFrom").Parse("{{ .DisplayName }}")
	assert.NoError(t, err)
	setting.MailService = &setting.Mailer{FromDisplayNameFormatTemplate: tmpl}
	defer func() { setting.MailService = nil }()

	tests := []struct {
		userDisplayName string
		fromDisplayName string
	}{{
		userDisplayName: "test",
		fromDisplayName: "test",
	}, {
		userDisplayName: "Hi Its <Mee>",
		fromDisplayName: "Hi Its <Mee>",
	}, {
		userDisplayName: "Æsir",
		fromDisplayName: "=?utf-8?q?=C3=86sir?=",
	}, {
		userDisplayName: "new😀user",
		fromDisplayName: "=?utf-8?q?new=F0=9F=98=80user?=",
	}}

	for _, tc := range tests {
		t.Run(tc.userDisplayName, func(t *testing.T) {
			user := &user_model.User{FullName: tc.userDisplayName, Name: "tmp"}
			got := fromDisplayName(user)
			assert.Equal(t, tc.fromDisplayName, got)
		})
	}

	t.Run("template with all available vars", func(t *testing.T) {
		tmpl, err = texttmpl.New("mailFrom").Parse("{{ .DisplayName }} (by {{ .AppName }} on [{{ .Domain }}])")
		assert.NoError(t, err)
		setting.MailService = &setting.Mailer{FromDisplayNameFormatTemplate: tmpl}
		defer test.MockVariableValue(&setting.AppName, "Code IT")()
		defer test.MockVariableValue(&setting.AppDomain, "code.it")()
		assert.Equal(t, "Mister X (by Code IT on [code.it])", fromDisplayName(&user_model.User{FullName: "Mister X", Name: "tmp"}))
	})
}

func TestEmbedBase64Images(t *testing.T) {
	user, repo, issue, att1, att2 := prepareMailerBase64Test(t)
	// comment := &mailComment{Issue: issue, Doer: user}

	imgExternalURL := "https://via.placeholder.com/10"
	imgExternalImg := fmt.Sprintf(`<img src="%s"/>`, imgExternalURL)

	att1URL := setting.AppURL + repo.Owner.Name + "/" + repo.Name + "/attachments/" + att1.UUID
	att1Img := fmt.Sprintf(`<img src="%s"/>`, att1URL)
	att1Base64 := "data:image/png;base64,iVBORw0KGgo="
	att1ImgBase64 := fmt.Sprintf(`<img src="%s"/>`, att1Base64)

	att2URL := setting.AppURL + repo.Owner.Name + "/" + repo.Name + "/attachments/" + att2.UUID
	att2Img := fmt.Sprintf(`<img src="%s"/>`, att2URL)
	att2File, err := storage.Attachments.Open(att2.RelativePath())
	require.NoError(t, err)
	defer att2File.Close()
	att2Bytes, err := io.ReadAll(att2File)
	require.NoError(t, err)
	require.Greater(t, len(att2Bytes), 1024)
	att2Base64 := "data:image/png;base64," + base64.StdEncoding.EncodeToString(att2Bytes)
	att2ImgBase64 := fmt.Sprintf(`<img src="%s"/>`, att2Base64)

	t.Run("ComposeMessage", func(t *testing.T) {
		defer mockMailTemplates("mail/repo/issue/new", subjectTpl, bodyTpl)()

		issue.Content = fmt.Sprintf(`MSG-BEFORE <image src="attachments/%s"> MSG-AFTER`, att1.UUID)
		require.NoError(t, issues_model.UpdateIssueCols(t.Context(), issue, "content"))

		recipients := []*user_model.User{{Name: "Test", Email: "test@gitea.com"}}
		msgs, err := composeIssueCommentMessages(t.Context(), &mailComment{
			Issue:      issue,
			Doer:       user,
			ActionType: activities_model.ActionCreateIssue,
			Content:    issue.Content,
		}, "en-US", recipients, false, "issue create")
		require.NoError(t, err)

		mailBody := msgs[0].Body
		assert.Regexp(t, `MSG-BEFORE <a[^>]+><img src="data:image/png;base64,iVBORw0KGgo=".*/></a> MSG-AFTER`, mailBody)
	})

	t.Run("EmbedInstanceImageSkipExternalImage", func(t *testing.T) {
		mailBody := "<html><head></head><body><p>Test1</p>" + imgExternalImg + "<p>Test2</p>" + att1Img + "<p>Test3</p></body></html>"
		expectedMailBody := "<html><head></head><body><p>Test1</p>" + imgExternalImg + "<p>Test2</p>" + att1ImgBase64 + "<p>Test3</p></body></html>"
		b64embedder := newMailAttachmentBase64Embedder(user, repo, 1024)
		resultMailBody, err := b64embedder.Base64InlineImages(t.Context(), template.HTML(mailBody))
		require.NoError(t, err)
		assert.Equal(t, expectedMailBody, string(resultMailBody))
	})

	t.Run("LimitedEmailBodySize", func(t *testing.T) {
		mailBody := fmt.Sprintf("<html><head></head><body>%s%s</body></html>", att1Img, att2Img)
		b64embedder := newMailAttachmentBase64Embedder(user, repo, 1024)
		resultMailBody, err := b64embedder.Base64InlineImages(t.Context(), template.HTML(mailBody))
		require.NoError(t, err)
		expected := fmt.Sprintf("<html><head></head><body>%s%s</body></html>", att1ImgBase64, att2Img)
		assert.Equal(t, expected, string(resultMailBody))

		b64embedder = newMailAttachmentBase64Embedder(user, repo, 4096)
		resultMailBody, err = b64embedder.Base64InlineImages(t.Context(), template.HTML(mailBody))
		require.NoError(t, err)
		expected = fmt.Sprintf("<html><head></head><body>%s%s</body></html>", att1ImgBase64, att2ImgBase64)
		assert.Equal(t, expected, string(resultMailBody))
	})
}

func TestMailPullRequestPush(t *testing.T) {
	doer, _, issue, comment := prepareMailerTest(t)
	mc := &mailComment{
		Issue:   issue,
		Comment: comment,
		Doer:    doer,
	}
	issue.IsPull = true
	issue.PullRequest = &issues_model.PullRequest{BaseRepo: mc.Issue.Repo}
	mc.Comment.Type = issues_model.CommentTypePullRequestPush
	mc.Comment.Commits = []*git_model.SignCommitWithStatuses{
		{
			SignCommit: &asymkey.SignCommit{
				UserCommit: &gituser.UserCommit{
					GitCommit: &git.Commit{
						CommitMessage: git.CommitMessage{MessageRaw: "test commit msg"},
						ID:            git.Sha1ObjectFormat.EmptyObjectID(),
					},
				},
			},
		},
	}

	msgs, err := composeIssueCommentMessages(t.Context(), mc, "mock", []*user_model.User{{Name: "Test", Email: "test@gitea.com"}}, false, "pull request push")
	require.NoError(t, err)
	assert.Contains(t, msgs[0].Body, `<a href="https://try.gitea.io/user2/repo1/commit/0000000000000000000000000000000000000000">0000000000</a> - test commit msg`)
	assert.Contains(t, msgs[0].Body, `</html>`)
}

func TestMailIssueDueReminder(t *testing.T) {
	prepareMailerTest(t)
	defer test.MockVariableValue(&system.AppState, system.StateStore(&system.DBStore{}))()
	defer test.MockVariableValue(&setting.DefaultUILocation, time.FixedZone("", -8*60*60))() // differs from the server's time zone
	defer timeutil.MockSet(time.Date(2026, 5, 10, 12, 0, 0, 0, setting.DefaultUILocation))()
	notify_service.RegisterNotifier(NewNotifier())

	var mails, bodies []string
	defer test.MockVariableValue(&SendAsync, func(msgs ...*sender_service.Message) {
		for _, msg := range msgs {
			mails = append(mails, msg.To+" "+msg.Subject)
			bodies = append(bodies, msg.Body)
		}
	})()

	for _, tc := range []struct {
		issueID, assigneeID int64
		day                 int
	}{
		{1, 5, 11},
		{1, 4, 11}, // only wants mail on mention
		{2, 10, 11},
		{2, 2, 11},  // has unsubscribed from the pull request
		{2, 8, 11},  // ignores the repository
		{3, 5, 12},  // due later
		{11, 5, 10}, // due today
		{5, 5, 11},  // closed
		{7, 5, 11},  // no access to the private repository
		{14, 5, 11}, // archived repository
	} {
		deadline := time.Date(2026, 5, tc.day, 23, 59, 59, 0, setting.DefaultUILocation)
		require.NoError(t, issues_model.UpdateIssueCols(t.Context(), &issues_model.Issue{ID: tc.issueID, DeadlineUnix: timeutil.TimeStamp(deadline.Unix())}, "deadline_unix"))
		require.NoError(t, db.Insert(t.Context(), &issues_model.IssueAssignees{IssueID: tc.issueID, AssigneeID: tc.assigneeID}))
	}

	for range 2 { // the second run on the same day must not send anything
		require.NoError(t, issue_service.SendDueReminders(t.Context(), 1))
	}
	assert.ElementsMatch(t, []string{
		"user1@example.com Re: [user2/repo1] issue1 (#1)", // assigned in the fixtures
		"user5@example.com Re: [user2/repo1] issue1 (#1)",
		"user10@example.com Re: [user2/repo1] issue2 (#2)",
	}, mails)
	for _, body := range bodies {
		assert.Contains(t, body, "2026-05-11")
	}

	mails = nil
	require.NoError(t, issue_service.SendDueReminders(t.Context(), 2))
	assert.Equal(t, []string{"user5@example.com Re: [user2/repo1] issue3 (#3)"}, mails)

	defer timeutil.MockSet(time.Date(2026, 5, 12, 12, 0, 0, 0, setting.DefaultUILocation))()
	// removing a due date stores 0, issue 6 is assigned to user1 in the fixtures
	require.NoError(t, issues_model.UpdateIssueCols(t.Context(), &issues_model.Issue{ID: 6}, "deadline_unix"))
	mails, bodies = nil, nil
	for range 2 {
		require.NoError(t, issue_service.SendOverdueReminders(t.Context()))
	}
	assert.Equal(t, []string{
		"User One <user1@example.com> mail.issue.overdue.subject_1%!(EXTRA int64=1)",
		"User Five <user5@example.com> mail.issue.overdue.subject_n%!(EXTRA int64=2)",
		"User Ten <user10@example.com> mail.issue.overdue.subject_1%!(EXTRA int64=1)",
	}, mails)
	assert.Regexp(t, `(?s)pulls/5">user2/repo1#5</a> pull5 .*2026-05-10.*issues/1">user2/repo1#1</a> issue1 .*2026-05-11`, bodies[1]) // oldest first
}
