// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package incoming

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	net_mail "net/mail"
	"regexp"
	"strings"
	"sync"
	"time"

	"gitea.dev/modules/log"
	"gitea.dev/modules/process"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/typesniffer"
	"gitea.dev/services/mailer/token"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/commands"
	"github.com/emersion/go-imap/responses"
	"github.com/jhillyerd/enmime/v2"
)

func Init(ctx context.Context) error {
	if !setting.IncomingEmail.Enabled {
		return nil
	}
	go func() {
		ctx, _, finished := process.GetManager().AddTypedContext(ctx, "Incoming Email", process.SystemProcessType, true)
		defer finished()

		// This background job processes incoming emails. It uses the IMAP IDLE command to get notified about incoming emails.
		// The following loop restarts the processing logic after errors until ctx indicates to stop.

		for {
			select {
			case <-ctx.Done():
				return
			default:
				if err := processIncomingEmails(ctx); err != nil {
					log.Error("Error while processing incoming emails: %v", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.NewTimer(10 * time.Second).C:
				}
			}
		}
	}()

	return nil
}

// processIncomingEmails is the "main" method with the wait/process loop
func processIncomingEmails(ctx context.Context) error {
	server := fmt.Sprintf("%s:%d", setting.IncomingEmail.Host, setting.IncomingEmail.Port)

	var c *client.Client
	var err error
	if setting.IncomingEmail.UseTLS {
		c, err = client.DialTLS(server, &tls.Config{InsecureSkipVerify: setting.IncomingEmail.SkipTLSVerify})
	} else {
		c, err = client.Dial(server)
	}
	if err != nil {
		return fmt.Errorf("could not connect to server '%s': %w", server, err)
	}

	if err := c.Login(setting.IncomingEmail.Username, setting.IncomingEmail.Password); err != nil {
		return fmt.Errorf("could not login: %w", err)
	}
	defer func() {
		if err := c.Logout(); err != nil {
			log.Error("Logout from incoming email server failed: %v", err)
		}
	}()

	if _, err := c.Select(setting.IncomingEmail.Mailbox, false); err != nil {
		return fmt.Errorf("selecting box '%s' failed: %w", setting.IncomingEmail.Mailbox, err)
	}

	// The following loop processes messages. If there are no messages available, IMAP IDLE is used to wait for new messages.
	// This process is repeated until an IMAP error occurs or ctx indicates to stop.

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
			if err := processMessages(ctx, c); err != nil {
				return fmt.Errorf("could not process messages: %w", err)
			}
			if err := waitForUpdates(ctx, c); err != nil {
				return fmt.Errorf("wait for updates failed: %w", err)
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.NewTimer(time.Second).C:
			}
		}
	}
}

// waitForUpdates uses IMAP IDLE to wait for new emails
func waitForUpdates(ctx context.Context, c *client.Client) error {
	updates := make(chan client.Update, 1)

	c.Updates = updates
	defer func() {
		c.Updates = nil
	}()

	errs := make(chan error, 1)
	stop := make(chan struct{})
	go func() {
		errs <- c.Idle(stop, nil)
	}()

	stopped := false
	for {
		select {
		case update := <-updates:
			switch update.(type) {
			case *client.MailboxUpdate:
				if !stopped {
					close(stop)
					stopped = true
				}
			default:
			}
		case err := <-errs:
			if err != nil {
				return fmt.Errorf("imap idle failed: %w", err)
			}
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// searchMessages omits CHARSET, which Aliyun Mail rejects without the BADCHARSET code client.Search needs to fall back
func searchMessages(c *client.Client, criteria *imap.SearchCriteria) ([]uint32, error) {
	res := new(responses.Search)
	status, err := c.Execute(&commands.Search{Criteria: criteria}, res)
	if err != nil {
		return nil, err
	}
	return res.Ids, status.Err()
}

// processMessages searches unread mails and processes them.
func processMessages(ctx context.Context, c *client.Client) error {
	criteria := imap.NewSearchCriteria()
	criteria.WithoutFlags = []string{imap.SeenFlag}
	criteria.Smaller = setting.IncomingEmail.MaximumMessageSize
	ids, err := searchMessages(c, criteria)
	if err != nil {
		return fmt.Errorf("imap search failed: %w", err)
	}

	if len(ids) == 0 {
		return nil
	}

	seqset := new(imap.SeqSet)
	seqset.AddNum(ids...)
	messages := make(chan *imap.Message, 10)

	section := &imap.BodySectionName{}

	errs := make(chan error, 1)
	go func() {
		errs <- c.Fetch(
			seqset,
			[]imap.FetchItem{section.FetchItem()},
			messages,
		)
	}()

	handledSet := new(imap.SeqSet)
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case msg, ok := <-messages:
			if !ok {
				if setting.IncomingEmail.DeleteHandledMessage && !handledSet.Empty() {
					if err := c.Store(
						handledSet,
						imap.FormatFlagsOp(imap.AddFlags, true),
						[]any{imap.DeletedFlag},
						nil,
					); err != nil {
						return fmt.Errorf("imap store failed: %w", err)
					}

					if err := c.Expunge(nil); err != nil {
						return fmt.Errorf("imap expunge failed: %w", err)
					}
				}
				return nil
			}

			err := func() error {
				r := msg.GetBody(section)
				if r == nil {
					return errors.New("could not get body from message")
				}

				env, err := enmime.ReadEnvelope(r)
				if err != nil {
					return fmt.Errorf("could not read envelope: %w", err)
				}

				if isAutomaticReply(env) {
					log.Debug("Skipping automatic email reply")
					return nil
				}

				t := searchTokenInHeaders(env)
				if t == "" {
					log.Debug("Incoming email token not found in headers")
					return nil
				}

				handlerType, user, payload, err := token.DecodeToken(ctx, t)
				if err != nil {
					if _, ok := err.(*token.ErrToken); ok {
						log.Info("Invalid incoming email token: %v", err)
						return nil
					}
					return err
				}

				handler, ok := handlers[handlerType]
				if !ok {
					return fmt.Errorf("unexpected handler type: %v", handlerType)
				}

				content := getContentFromMailReader(env)

				if err := handler.Handle(ctx, content, user, payload); err != nil {
					return fmt.Errorf("could not handle message: %w", err)
				}

				handledSet.AddNum(msg.SeqNum)

				return nil
			}()
			if err != nil {
				log.Error("Error while processing incoming email[%v]: %v", msg.Uid, err)
			}
		}
	}

	if err := <-errs; err != nil {
		return fmt.Errorf("imap fetch failed: %w", err)
	}

	return nil
}

// isAutomaticReply tests if the headers indicate an automatic reply
func isAutomaticReply(env *enmime.Envelope) bool {
	autoSubmitted := env.GetHeader("Auto-Submitted")
	if autoSubmitted != "" && autoSubmitted != "no" {
		return true
	}
	autoReply := env.GetHeader("X-Autoreply")
	if autoReply == "yes" {
		return true
	}
	autoRespond := env.GetHeader("X-Autorespond")
	return autoRespond != ""
}

func extractToken(s, tokenPrefix, tokenSuffix string) string {
	if len(s) <= len(tokenPrefix)+len(tokenSuffix) {
		return ""
	}
	prefix, suffix := s[0:len(tokenPrefix)], s[len(s)-len(tokenSuffix):]
	if strings.EqualFold(prefix, tokenPrefix) && strings.EqualFold(suffix, tokenSuffix) {
		return s[len(tokenPrefix) : len(s)-len(tokenSuffix)]
	}
	return ""
}

// searchTokenInHeaders looks for the token in To, Delivered-To and References
func searchTokenInHeaders(env *enmime.Envelope) string {
	to, _ := env.AddressList("To")

	token := searchTokenInAddresses(to)
	if token != "" {
		return token
	}

	deliveredTo, _ := env.AddressList("Delivered-To")

	token = searchTokenInAddresses(deliveredTo)
	if token != "" {
		return token
	}

	references := env.GetHeader("References")
	for {
		begin := strings.IndexByte(references, '<')
		if begin == -1 {
			break
		}
		begin++

		end := strings.IndexByte(references, '>')
		if end == -1 || begin > end {
			break
		}
		t := extractToken(references[begin:end], "reply-", "@"+setting.AppDomain)
		if t != "" {
			return t
		}

		references = references[end+1:]
	}

	return ""
}

// searchTokenInAddresses looks for the token in an address
func searchTokenInAddresses(addresses []*net_mail.Address) string {
	tokenPrefix, tokenSuffix, _ := strings.Cut(setting.IncomingEmail.ReplyToAddress, setting.IncomingEmailTokenPlaceholder)
	if tokenSuffix == "" {
		return ""
	}
	for _, address := range addresses {
		if t := extractToken(address.Address, tokenPrefix, tokenSuffix); t != "" {
			return t
		}
	}
	return ""
}

type MailContent struct {
	Content     string
	Attachments []*Attachment
}

type Attachment struct {
	Name      string
	Content   []byte
	ContentID string
}

type inlineImage struct {
	name      string
	uuid      string
	contentID string
	used      bool
}

var gmailImagePlaceholder = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`\[image:\s*([^\]]+)\]`)
})

// getContentFromMailReader grabs the plain content and the attachments from the mail.
// A potential reply/signature gets stripped from the content.
func getContentFromMailReader(env *enmime.Envelope) *MailContent {
	attachments := make([]*Attachment, 0, len(env.Attachments)+len(env.Inlines)+len(env.OtherParts))
	for _, part := range env.Attachments {
		attachments = append(attachments, mailAttachmentFromPart(part, false))
	}
	// enmime lists the text body as inline when it has Content-Disposition: inline.
	for _, part := range env.Inlines {
		if isInlineImagePart(part) {
			attachments = append(attachments, mailAttachmentFromPart(part, true))
		}
	}
	for _, part := range env.OtherParts {
		if isInlineImagePart(part) {
			attachments = append(attachments, mailAttachmentFromPart(part, true))
		}
	}

	return &MailContent{
		Content:     extractReply(env.Text),
		Attachments: attachments,
	}
}

func mailAttachmentFromPart(part *enmime.Part, fallbackName bool) *Attachment {
	name := part.FileName
	if fallbackName && name == "" {
		name = inlineImageFileName(part)
	}
	return &Attachment{
		Name:      name,
		Content:   part.Content,
		ContentID: part.ContentID,
	}
}

func isInlineImagePart(part *enmime.Part) bool {
	return strings.HasPrefix(part.ContentType, "image/") || typesniffer.DetectContentType(part.Content).IsImage()
}

func inlineImageFileName(part *enmime.Part) string {
	switch typesniffer.DetectContentType(part.Content).GetMimeType() {
	case "image/jpeg":
		return "inline.jpg"
	case "image/png":
		return "inline.png"
	case "image/gif":
		return "inline.gif"
	case "image/webp":
		return "inline.webp"
	case "image/avif":
		return "inline.avif"
	case typesniffer.MimeTypeImageJxl:
		return "inline.jxl"
	case typesniffer.MimeTypeImageSvg:
		return "inline.svg"
	}
	switch part.ContentType {
	case "image/jpeg", "image/jpg":
		return "inline.jpg"
	case "image/gif":
		return "inline.gif"
	case "image/webp":
		return "inline.webp"
	case "image/avif":
		return "inline.avif"
	case typesniffer.MimeTypeImageJxl:
		return "inline.jxl"
	case typesniffer.MimeTypeImageSvg:
		return "inline.svg"
	default:
		return "inline.png"
	}
}

func replaceInlineImages(content string, images []*inlineImage) string {
	if content == "" || len(images) == 0 {
		return content
	}
	content = replaceInlineCIDImages(content, images)
	return replaceGmailImagePlaceholders(content, images)
}

func inlineImageMarkdown(img *inlineImage) string {
	return "![" + img.name + "](attachments/" + img.uuid + ")"
}

func replaceInlineCIDImages(content string, images []*inlineImage) string {
	for _, img := range images {
		if img.contentID == "" {
			continue
		}
		markdown := inlineImageMarkdown(img)
		replaced := false
		for _, placeholder := range []string{
			"[cid:" + img.contentID + "]",
			"[cid:<" + img.contentID + ">]",
		} {
			if strings.Contains(content, placeholder) {
				content = strings.ReplaceAll(content, placeholder, markdown)
				replaced = true
			}
		}
		for _, placeholder := range []string{
			"](cid:" + img.contentID + ")",
			"](cid:<" + img.contentID + ">)",
		} {
			if strings.Contains(content, placeholder) {
				content = strings.ReplaceAll(content, placeholder, "](attachments/"+img.uuid+")")
				replaced = true
			}
		}
		if replaced {
			img.used = true
		}
	}
	return content
}

func replaceGmailImagePlaceholders(content string, images []*inlineImage) string {
	matches := gmailImagePlaceholder().FindAllStringSubmatch(content, -1)
	if len(matches) == 0 {
		return content
	}

	assigned := make([]*inlineImage, len(matches))
	for i, match := range matches {
		assigned[i] = takeUnusedInlineImageByName(images, strings.TrimSpace(match[1]))
	}
	for i := range matches {
		if assigned[i] == nil {
			assigned[i] = takeNextUnusedInlineImage(images)
		}
	}
	for i, match := range matches {
		if assigned[i] == nil {
			continue
		}
		content = strings.Replace(content, match[0], inlineImageMarkdown(assigned[i]), 1)
	}
	return content
}

func takeUnusedInlineImageByName(images []*inlineImage, name string) *inlineImage {
	for _, img := range images {
		if !img.used && img.name == name {
			img.used = true
			return img
		}
	}
	return nil
}

func takeNextUnusedInlineImage(images []*inlineImage) *inlineImage {
	for _, img := range images {
		if !img.used && img.contentID != "" {
			img.used = true
			return img
		}
	}
	return nil
}
