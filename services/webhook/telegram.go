// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package webhook

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf16"

	webhook_model "gitea.dev/models/webhook"
	"gitea.dev/modules/git"
	"gitea.dev/modules/json"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"

	nethtml "golang.org/x/net/html"
)

// telegramRichMessageTextLimit is the maximum length of the text of a rich message.
// https://core.telegram.org/bots/api#rich-message-limits
const telegramRichMessageTextLimit = 32768

type (
	// TelegramPayload represents
	TelegramPayload struct {
		RichMessage InputRichMessage `json:"rich_message"`
	}

	// InputRichMessage represents input rich message
	InputRichMessage struct {
		HTML string `json:"html"`
	}

	// TelegramMeta contains the telegram metadata
	TelegramMeta struct {
		BotToken string `json:"bot_token"`
		ChatID   string `json:"chat_id"`
		ThreadID string `json:"thread_id"`
	}
)

// GetTelegramHook returns telegram metadata
func GetTelegramHook(w *webhook_model.Webhook) *TelegramMeta {
	s := &TelegramMeta{}
	if err := json.Unmarshal([]byte(w.Meta), s); err != nil {
		log.Error("webhook.GetTelegramHook(%d): %v", w.ID, err)
	}
	return s
}

type telegramConvertor struct{}

// Create implements PayloadConvertor Create method
func (t telegramConvertor) Create(p *api.CreatePayload) (TelegramPayload, error) {
	// created tag/branch
	refName := git.RefName(p.Ref).ShortName()
	title := fmt.Sprintf(`[%s] %s %s created`,
		htmlLinkFormatter(p.Repo.HTMLURL, p.Repo.FullName),
		html.EscapeString(p.RefType),
		htmlLinkFormatter(p.Repo.HTMLURL+"/src/"+util.PathEscapeSegments(refName), refName),
	)

	return createTelegramPayloadHTML(title), nil
}

// Delete implements PayloadConvertor Delete method
func (t telegramConvertor) Delete(p *api.DeletePayload) (TelegramPayload, error) {
	// created tag/branch
	refName := git.RefName(p.Ref).ShortName()
	title := fmt.Sprintf(`[%s] %s %s deleted`,
		htmlLinkFormatter(p.Repo.HTMLURL, p.Repo.FullName),
		html.EscapeString(p.RefType),
		htmlLinkFormatter(p.Repo.HTMLURL+"/src/"+util.PathEscapeSegments(refName), refName),
	)
	return createTelegramPayloadHTML(title), nil
}

// Fork implements PayloadConvertor Fork method
func (t telegramConvertor) Fork(p *api.ForkPayload) (TelegramPayload, error) {
	title := fmt.Sprintf(`%s is forked to %s`, html.EscapeString(p.Forkee.FullName), htmlLinkFormatter(p.Repo.HTMLURL, p.Repo.FullName))
	return createTelegramPayloadHTML(title), nil
}

// Push implements PayloadConvertor Push method
func (t telegramConvertor) Push(p *api.PushPayload) (TelegramPayload, error) {
	branchName := git.RefName(p.Ref).ShortName()
	var titleLink, commitDesc string
	if p.TotalCommits == 1 {
		commitDesc = "1 new commit"
		titleLink = p.Commits[0].URL
	} else {
		commitDesc = fmt.Sprintf("%d new commits", p.TotalCommits)
		titleLink = p.CompareURL
	}
	if titleLink == "" {
		titleLink = p.Repo.HTMLURL + "/src/" + util.PathEscapeSegments(branchName)
	}
	title := fmt.Sprintf(`[%s:%s] %s`, htmlLinkFormatter(p.Repo.HTMLURL, p.Repo.FullName), htmlLinkFormatter(titleLink, branchName), html.EscapeString(commitDesc))

	var htmlCommits strings.Builder
	for _, commit := range p.Commits {
		fmt.Fprintf(&htmlCommits, "\n[%s] %s", htmlLinkFormatter(commit.URL, commit.ID[:7]), html.EscapeString(strings.TrimRight(commit.Message, "\r\n")))
		if commit.Author != nil {
			htmlCommits.WriteString(" - " + html.EscapeString(commit.Author.Name))
		}
	}
	return createTelegramPayloadHTML(title + htmlCommits.String()), nil
}

// Issue implements PayloadConvertor Issue method
func (t telegramConvertor) Issue(p *api.IssuePayload) (TelegramPayload, error) {
	text, _, extraMarkdown, _ := getIssuesPayloadInfo(p, htmlLinkFormatter, true)
	// TODO: at the moment the markdown can't be rendered easily because it has context-aware links (eg: attachments)
	return createTelegramPayloadHTML(text + "\n\n" + html.EscapeString(extraMarkdown)), nil
}

// IssueComment implements PayloadConvertor IssueComment method
func (t telegramConvertor) IssueComment(p *api.IssueCommentPayload) (TelegramPayload, error) {
	text, _, _ := getIssueCommentPayloadInfo(p, htmlLinkFormatter, true)
	return createTelegramPayloadHTML(text + "\n" + html.EscapeString(p.Comment.Body)), nil
}

// PullRequest implements PayloadConvertor PullRequest method
func (t telegramConvertor) PullRequest(p *api.PullRequestPayload) (TelegramPayload, error) {
	text, _, extraMarkdown, _ := getPullRequestPayloadInfo(p, htmlLinkFormatter, true)
	return createTelegramPayloadHTML(text + "\n" + html.EscapeString(extraMarkdown)), nil
}

// Review implements PayloadConvertor Review method
func (t telegramConvertor) Review(p *api.PullRequestPayload, event webhook_module.HookEventType) (TelegramPayload, error) {
	var text, extraMarkdown string
	switch p.Action {
	case api.HookIssueReviewed, api.HookIssueReviewDismissed:
		action, err := parseHookPullRequestEventType(event)
		if err != nil {
			return TelegramPayload{}, err
		}

		text = fmt.Sprintf("[%s] Pull request review %s: #%d %s", html.EscapeString(p.Repository.FullName), html.EscapeString(action), p.Index, html.EscapeString(p.PullRequest.Title))
		extraMarkdown = p.Review.Content
	}

	return createTelegramPayloadHTML(text + "\n" + html.EscapeString(extraMarkdown)), nil
}

// Repository implements PayloadConvertor Repository method
func (t telegramConvertor) Repository(p *api.RepositoryPayload) (TelegramPayload, error) {
	var title string
	switch p.Action {
	case api.HookRepoCreated:
		title = fmt.Sprintf(`[%s] Repository created`, htmlLinkFormatter(p.Repository.HTMLURL, p.Repository.FullName))
		return createTelegramPayloadHTML(title), nil
	case api.HookRepoDeleted:
		title = fmt.Sprintf("[%s] Repository deleted", html.EscapeString(p.Repository.FullName))
		return createTelegramPayloadHTML(title), nil
	case api.HookRepoRenamed, api.HookRepoTransferred:
		title = fmt.Sprintf("[%s] Repository %s from %s", htmlLinkFormatter(p.Repository.HTMLURL, p.Repository.FullName), p.Action, html.EscapeString(getRepoChangedFrom(p)))
		return createTelegramPayloadHTML(title), nil
	}
	return TelegramPayload{}, nil
}

// Wiki implements PayloadConvertor Wiki method
func (t telegramConvertor) Wiki(p *api.WikiPayload) (TelegramPayload, error) {
	text, _, _ := getWikiPayloadInfo(p, htmlLinkFormatter, true)

	return createTelegramPayloadHTML(text), nil
}

// Release implements PayloadConvertor Release method
func (t telegramConvertor) Release(p *api.ReleasePayload) (TelegramPayload, error) {
	text, _ := getReleasePayloadInfo(p, htmlLinkFormatter, true)

	return createTelegramPayloadHTML(text), nil
}

func (t telegramConvertor) Package(p *api.PackagePayload) (TelegramPayload, error) {
	text, _ := getPackagePayloadInfo(p, htmlLinkFormatter, true)

	return createTelegramPayloadHTML(text), nil
}

func (t telegramConvertor) Status(p *api.CommitStatusPayload) (TelegramPayload, error) {
	text, _ := getStatusPayloadInfo(p, htmlLinkFormatter, true)

	return createTelegramPayloadHTML(text), nil
}

func (telegramConvertor) WorkflowRun(p *api.WorkflowRunPayload) (TelegramPayload, error) {
	text, _ := getWorkflowRunPayloadInfo(p, htmlLinkFormatter, true)

	return createTelegramPayloadHTML(text), nil
}

func (telegramConvertor) MergeGroup(payload *api.MergeGroupPayload) (TelegramPayload, error) {
	text, _, _ := getMergeGroupPayloadInfo(payload, htmlLinkFormatter, true)
	return createTelegramPayloadHTML(text), nil
}

func (telegramConvertor) WorkflowJob(p *api.WorkflowJobPayload) (TelegramPayload, error) {
	text, _ := getWorkflowJobPayloadInfo(p, htmlLinkFormatter, true)

	return createTelegramPayloadHTML(text), nil
}

func createTelegramPayloadHTML(msgHTML string) TelegramPayload {
	// https://core.telegram.org/bots/api#formatting-options
	sanitized := strings.TrimSpace(string(markup.Sanitize(msgHTML)))
	// Rich messages collapse bare newlines like HTML, so keep line breaks as <br>.
	sanitized = strings.NewReplacer("\r\n", "<br>", "\r", "<br>", "\n", "<br>").Replace(sanitized)
	sanitized = truncateTelegramHTML(sanitized, telegramRichMessageTextLimit)
	return TelegramPayload{
		RichMessage: InputRichMessage{
			HTML: sanitized,
		},
	}
}

// telegramTextLen counts the length of text the way Telegram does (in UTF-16 code units),
// which is never less than the number of runes, so it is a safe upper bound.
func telegramTextLen(s string) (n int) {
	for _, r := range s {
		n += max(utf16.RuneLen(r), 1)
	}
	return n
}

// truncateTelegramHTML truncates the (sanitized) HTML so that its text content does not exceed
// the given limit, keeping the HTML well-formed by closing all tags that are still open.
// Telegram rejects rich messages whose text is too long.
func truncateTelegramHTML(msgHTML string, limit int) string {
	if telegramTextLen(msgHTML) <= limit {
		return msgHTML // fast path: the text content can't be longer than the HTML source
	}
	if res, truncated := truncateTelegramHTMLText(msgHTML, limit, ""); !truncated {
		return res
	}
	const ellipsis = "…"
	res, _ := truncateTelegramHTMLText(msgHTML, limit-telegramTextLen(ellipsis), ellipsis)
	return res
}

// truncateTelegramHTMLText keeps at most "limit" characters of text, appends the suffix if the text has been truncated,
// and closes the tags that are still open.
func truncateTelegramHTMLText(msgHTML string, limit int, suffix string) (_ string, truncated bool) {
	var sb strings.Builder
	var openTags []string
	textLen := 0
	tokenizer := nethtml.NewTokenizer(strings.NewReader(msgHTML))
loop:
	for {
		tt := tokenizer.Next()
		switch tt {
		case nethtml.ErrorToken:
			break loop // io.EOF
		case nethtml.TextToken:
			text := string(tokenizer.Text()) // unescaped text
			if textLen+telegramTextLen(text) <= limit {
				textLen += telegramTextLen(text)
				sb.WriteString(html.EscapeString(text))
				continue
			}
			var kept strings.Builder
			for _, r := range text {
				textLen += max(utf16.RuneLen(r), 1)
				if textLen > limit {
					break
				}
				kept.WriteRune(r)
			}
			sb.WriteString(html.EscapeString(kept.String()))
			truncated = true
			break loop
		case nethtml.StartTagToken, nethtml.SelfClosingTagToken:
			tagName, _ := tokenizer.TagName()
			if string(tagName) == "br" {
				// a line break is shown as a newline character
				if textLen++; textLen > limit {
					truncated = true
					break loop
				}
			} else if tt == nethtml.StartTagToken {
				openTags = append(openTags, string(tagName))
			}
			sb.Write(tokenizer.Raw())
		case nethtml.EndTagToken:
			tagName, _ := tokenizer.TagName()
			for i, name := range slices.Backward(openTags) {
				if name == string(tagName) {
					openTags = openTags[:i]
					break
				}
			}
			sb.Write(tokenizer.Raw())
		default:
			sb.Write(tokenizer.Raw())
		}
	}
	if truncated {
		sb.WriteString(suffix)
	}
	for _, name := range slices.Backward(openTags) {
		sb.WriteString("</" + name + ">")
	}
	return sb.String(), truncated
}

func newTelegramRequest(_ context.Context, w *webhook_model.Webhook, t *webhook_model.HookTask) (*http.Request, []byte, error) {
	u, err := url.Parse(w.URL)
	if err != nil {
		return nil, nil, err
	}
	if urlPrefix, ok := strings.CutSuffix(u.Path, "/sendMessage"); ok {
		u.Path = urlPrefix + "/sendRichMessage"
		w.URL = u.String()
	}
	var pc payloadConvertor[TelegramPayload] = telegramConvertor{}
	return newJSONRequest(pc, w, t, true)
}

func init() {
	RegisterWebhookRequester(webhook_module.TELEGRAM, newTelegramRequest)
}
