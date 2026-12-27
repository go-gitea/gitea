// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package incoming

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"

	"gitea.dev/modules/setting"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/jhillyerd/enmime/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsAutomaticReply(t *testing.T) {
	cases := []struct {
		Headers  map[string]string
		Expected bool
	}{
		{
			Headers:  map[string]string{},
			Expected: false,
		},
		{
			Headers: map[string]string{
				"Auto-Submitted": "no",
			},
			Expected: false,
		},
		{
			Headers: map[string]string{
				"Auto-Submitted": "yes",
			},
			Expected: true,
		},
		{
			Headers: map[string]string{
				"X-Autoreply": "no",
			},
			Expected: false,
		},
		{
			Headers: map[string]string{
				"X-Autoreply": "yes",
			},
			Expected: true,
		},
		{
			Headers: map[string]string{
				"X-Autorespond": "yes",
			},
			Expected: true,
		},
	}

	for _, c := range cases {
		b := enmime.Builder().
			From("Dummy", "dummy@gitea.io").
			To("Dummy", "dummy@gitea.io")
		for k, v := range c.Headers {
			b = b.Header(k, v)
		}
		root, err := b.Build()
		assert.NoError(t, err)
		env, err := enmime.EnvelopeFromPart(root)
		assert.NoError(t, err)

		assert.Equal(t, c.Expected, isAutomaticReply(env))
	}
}

func TestSearchTokenInHeadersCaseInsensitive(t *testing.T) {
	setting.AppDomain = "DoMain.com"
	setting.IncomingEmail.ReplyToAddress = "InComing+%{token}@ExAmPle.com"
	mkEnv := func(s string) *enmime.Envelope {
		env, _ := enmime.ReadEnvelope(strings.NewReader(s + "\r\n\r\n"))
		return env
	}
	assert.Equal(t, "abc", searchTokenInHeaders(mkEnv("To: incoming+abc@EXAMPLE.COM")))
	assert.Equal(t, "abc", searchTokenInHeaders(mkEnv("Delivered-To: INCOMING+abc@example.com")))
	assert.Equal(t, "abc", searchTokenInHeaders(mkEnv("References: <ReplY-abc@DomaiN.COM>")))
}

func TestGetContentFromMailReader(t *testing.T) {
	mailString := "Content-Type: multipart/mixed; boundary=message-boundary\r\n" +
		"\r\n" +
		"--message-boundary\r\n" +
		"Content-Type: multipart/alternative; boundary=text-boundary\r\n" +
		"\r\n" +
		"--text-boundary\r\n" +
		"Content-Type: text/plain\r\n" +
		"Content-Disposition: inline\r\n" +
		"\r\n" +
		"mail content\r\n" +
		"--text-boundary--\r\n" +
		"--message-boundary\r\n" +
		"Content-Type: text/plain\r\n" +
		"Content-Disposition: attachment; filename=attachment.txt\r\n" +
		"\r\n" +
		"attachment content\r\n" +
		"--message-boundary--\r\n"

	env, err := enmime.ReadEnvelope(strings.NewReader(mailString))
	assert.NoError(t, err)
	content := getContentFromMailReader(env)
	assert.Equal(t, "mail content", content.Content)
	assert.Len(t, content.Attachments, 1)
	assert.Equal(t, "attachment.txt", content.Attachments[0].Name)
	assert.Equal(t, []byte("attachment content"), content.Attachments[0].Content)

	mailString = "Content-Type: multipart/mixed; boundary=message-boundary\r\n" +
		"\r\n" +
		"--message-boundary\r\n" +
		"Content-Type: multipart/alternative; boundary=text-boundary\r\n" +
		"\r\n" +
		"--text-boundary\r\n" +
		"Content-Type: text/html\r\n" +
		"Content-Disposition: inline\r\n" +
		"\r\n" +
		"<p>mail content</p>\r\n" +
		"--text-boundary--\r\n" +
		"--message-boundary--\r\n"

	env, err = enmime.ReadEnvelope(strings.NewReader(mailString))
	assert.NoError(t, err)
	content = getContentFromMailReader(env)
	assert.Equal(t, "mail content", content.Content)
	assert.Empty(t, content.Attachments)

	mailString = "Content-Type: multipart/mixed; boundary=message-boundary\r\n" +
		"\r\n" +
		"--message-boundary\r\n" +
		"Content-Type: multipart/alternative; boundary=text-boundary\r\n" +
		"\r\n" +
		"--text-boundary\r\n" +
		"Content-Type: text/plain\r\n" +
		"Content-Disposition: inline\r\n" +
		"\r\n" +
		"mail content without signature\r\n" +
		"--\r\n" +
		"signature\r\n" +
		"--text-boundary--\r\n" +
		"--message-boundary--\r\n"

	env, err = enmime.ReadEnvelope(strings.NewReader(mailString))
	assert.NoError(t, err)
	content = getContentFromMailReader(env)
	assert.NoError(t, err)
	assert.Equal(t, "mail content without signature", content.Content)
	assert.Empty(t, content.Attachments)

	png := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	mailString = "Content-Type: multipart/alternative; boundary=ALT\r\n" +
		"\r\n" +
		"--ALT\r\n" +
		"Content-Type: text/plain\r\n" +
		"\r\n" +
		"[cid:e033f86e-eac0-4593-aef6-0904db52db91]\r\n" +
		"\r\n" +
		"Kind Regards,\r\n" +
		"\r\n" +
		"[cid:3278a2f4-3796-4da0-983e-f9e8bd210659]\r\n" +
		"--ALT\r\n" +
		"Content-Type: multipart/related; type=\"text/html\"; boundary=REL\r\n" +
		"\r\n" +
		"--REL\r\n" +
		"Content-Type: text/html\r\n" +
		"\r\n" +
		"<img src=\"cid:e033f86e-eac0-4593-aef6-0904db52db91\"><p>Kind Regards,</p><img src=\"cid:3278a2f4-3796-4da0-983e-f9e8bd210659\">\r\n" +
		"--REL\r\n" +
		"Content-Type: image/png; name=image1.png\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-ID: <e033f86e-eac0-4593-aef6-0904db52db91>\r\n" +
		"Content-Disposition: inline; filename=image1.png\r\n" +
		"\r\n" +
		png + "\r\n" +
		"--REL\r\n" +
		"Content-Type: image/png; name=image2.png\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-ID: <3278a2f4-3796-4da0-983e-f9e8bd210659>\r\n" +
		"Content-Disposition: inline; filename=image2.png\r\n" +
		"\r\n" +
		png + "\r\n" +
		"--REL--\r\n" +
		"--ALT--\r\n"

	env, err = enmime.ReadEnvelope(strings.NewReader(mailString))
	assert.NoError(t, err)
	content = getContentFromMailReader(env)
	assert.Equal(t, "[cid:e033f86e-eac0-4593-aef6-0904db52db91]\n\nKind Regards,\n\n[cid:3278a2f4-3796-4da0-983e-f9e8bd210659]", content.Content)
	assert.Len(t, content.Attachments, 2)
	assert.Equal(t, "image1.png", content.Attachments[0].Name)
	assert.Equal(t, "e033f86e-eac0-4593-aef6-0904db52db91", content.Attachments[0].ContentID)
	assert.Equal(t, "image2.png", content.Attachments[1].Name)
	assert.Equal(t, "3278a2f4-3796-4da0-983e-f9e8bd210659", content.Attachments[1].ContentID)

	mailString = "Content-Type: multipart/related; boundary=REL\r\n" +
		"\r\n" +
		"--REL\r\n" +
		"Content-Type: text/plain\r\n" +
		"\r\n" +
		"[cid:abc]\r\n" +
		"--REL\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-ID: <abc>\r\n" +
		"Content-Disposition: inline\r\n" +
		"\r\n" +
		png + "\r\n" +
		"--REL--\r\n"

	env, err = enmime.ReadEnvelope(strings.NewReader(mailString))
	assert.NoError(t, err)
	content = getContentFromMailReader(env)
	assert.Equal(t, "[cid:abc]", content.Content)
	assert.Len(t, content.Attachments, 1)
	assert.Equal(t, "inline.png", content.Attachments[0].Name)
	assert.Equal(t, "abc", content.Attachments[0].ContentID)

	mailString = "Content-Type: multipart/mixed; boundary=MIX\r\n" +
		"\r\n" +
		"--MIX\r\n" +
		"Content-Type: text/plain\r\n" +
		"\r\n" +
		"[cid:abc]\r\n" +
		"--MIX\r\n" +
		"Content-Type: image/png; name=shot.png\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-ID: <abc>\r\n" +
		"Content-Disposition: attachment; filename=shot.png\r\n" +
		"\r\n" +
		png + "\r\n" +
		"--MIX--\r\n"

	env, err = enmime.ReadEnvelope(strings.NewReader(mailString))
	assert.NoError(t, err)
	content = getContentFromMailReader(env)
	assert.Equal(t, "[cid:abc]", content.Content)
	assert.Len(t, content.Attachments, 1)
	assert.Equal(t, "shot.png", content.Attachments[0].Name)
	assert.Equal(t, "abc", content.Attachments[0].ContentID)

	mailString = "Content-Type: multipart/related; boundary=REL\r\n" +
		"\r\n" +
		"--REL\r\n" +
		"Content-Type: text/html\r\n" +
		"\r\n" +
		"<p>hello</p><img src=\"cid:abc\" alt=\"shot\">\r\n" +
		"--REL\r\n" +
		"Content-Type: image/png; name=shot.png\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-ID: <abc>\r\n" +
		"Content-Disposition: inline; filename=shot.png\r\n" +
		"\r\n" +
		png + "\r\n" +
		"--REL--\r\n"

	env, err = enmime.ReadEnvelope(strings.NewReader(mailString))
	assert.NoError(t, err)
	content = getContentFromMailReader(env)
	assert.Equal(t, "hello", content.Content)
	assert.Len(t, content.Attachments, 1)
	assert.Equal(t, "shot.png", content.Attachments[0].Name)
	assert.Equal(t, "abc", content.Attachments[0].ContentID)

	mailString = "Content-Type: multipart/related; boundary=REL\r\n" +
		"\r\n" +
		"--REL\r\n" +
		"Content-Type: multipart/alternative; boundary=ALT\r\n" +
		"\r\n" +
		"--ALT\r\n" +
		"Content-Type: text/plain\r\n" +
		"\r\n" +
		"[image: abc.png]\r\n" +
		"--ALT\r\n" +
		"Content-Type: text/html\r\n" +
		"\r\n" +
		"<img src=\"cid:ii_12bf191c5eab934e\" alt=\"abc.png\">\r\n" +
		"--ALT--\r\n" +
		"--REL\r\n" +
		"Content-Type: image/png; name=abc.png\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-ID: <ii_12bf191c5eab934e>\r\n" +
		"Content-Disposition: inline; filename=abc.png\r\n" +
		"\r\n" +
		png + "\r\n" +
		"--REL--\r\n"

	env, err = enmime.ReadEnvelope(strings.NewReader(mailString))
	assert.NoError(t, err)
	content = getContentFromMailReader(env)
	assert.Equal(t, "[image: abc.png]", content.Content)
	assert.Len(t, content.Attachments, 1)
	assert.Equal(t, "abc.png", content.Attachments[0].Name)
	assert.Equal(t, "ii_12bf191c5eab934e", content.Attachments[0].ContentID)
}

func TestReplaceInlineImages(t *testing.T) {
	apple := []*inlineImage{
		{name: "shot.png", uuid: "uuid-1", contentID: "abc"},
		{name: "other.png", uuid: "uuid-2", contentID: "ab"},
	}
	assert.Equal(t, "![shot.png](attachments/uuid-1)\n\nKind Regards,", replaceInlineImages("[cid:abc]\n\nKind Regards,", apple))
	assert.Equal(t, "![shot.png](attachments/uuid-1)", replaceInlineImages("[cid:<abc>]", []*inlineImage{
		{name: "shot.png", uuid: "uuid-1", contentID: "abc"},
	}))
	assert.Equal(t, "see ![shot](attachments/uuid-1)", replaceInlineImages("see ![shot](cid:abc)", []*inlineImage{
		{name: "shot.png", uuid: "uuid-1", contentID: "abc"},
	}))
	assert.Equal(t, "![other.png](attachments/uuid-2) ![shot.png](attachments/uuid-1)", replaceInlineImages("[cid:ab] [cid:abc]", []*inlineImage{
		{name: "shot.png", uuid: "uuid-1", contentID: "abc"},
		{name: "other.png", uuid: "uuid-2", contentID: "ab"},
	}))
	assert.Equal(t, "![shot.png](attachments/uuid-1)", replaceInlineImages("[cid:image001.png@01CB50D4.769583B0]", []*inlineImage{
		{name: "shot.png", uuid: "uuid-1", contentID: "image001.png@01CB50D4.769583B0"},
	}))

	assert.Equal(t, "![abc.png](attachments/uuid-1)", replaceInlineImages("[image: abc.png]", []*inlineImage{
		{name: "abc.png", uuid: "uuid-1", contentID: "ii_12bf191c5eab934e"},
	}))
	assert.Equal(t, "![shot.png](attachments/uuid-1)", replaceInlineImages("[image: Inline image 1]", []*inlineImage{
		{name: "shot.png", uuid: "uuid-1", contentID: "ii_12bf191c5eab934e"},
	}))
	assert.Equal(t, "![first.png](attachments/uuid-1)\n![second.png](attachments/uuid-2)", replaceInlineImages("[image: Inline image 1]\n[image: Inline image 2]", []*inlineImage{
		{name: "first.png", uuid: "uuid-1", contentID: "ii_1"},
		{name: "second.png", uuid: "uuid-2", contentID: "ii_2"},
	}))
	assert.Equal(t, "![named.png](attachments/uuid-2)\n![other.png](attachments/uuid-1)", replaceInlineImages("[image: named.png]\n[image: Inline image 2]", []*inlineImage{
		{name: "other.png", uuid: "uuid-1", contentID: "ii_1"},
		{name: "named.png", uuid: "uuid-2", contentID: "ii_2"},
	}))
	assert.Equal(t, "[image: missing.png]", replaceInlineImages("[image: missing.png]", []*inlineImage{
		{name: "notes.txt", uuid: "uuid-1"},
	}))
	assert.Equal(t, "no images", replaceInlineImages("no images", []*inlineImage{
		{name: "shot.png", uuid: "uuid-1", contentID: "abc"},
	}))
}

func TestExtractReply(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		expected string
	}{
		{"plain text", "Email with only text.", "Email with only text."},
		{"crlf normalized", "line one\r\nline two\r\n", "line one\nline two"},
		{"trim blank lines", "\n\n\nactual reply\n\n\n", "actual reply"},
		{"signature delimiter", "the reply\n--\nJohn Doe\nAcme", "the reply"},
		{"rfc signature delimiter", "the reply\n-- \nJohn Doe", "the reply"},
		{"mobile signature", "My answer is yes.\n\nSent from my iPhone", "My answer is yes."},
		{"quote only kept", "> Email with only quote.", "> Email with only quote."},
		{"leading quote kept", "> This is a quote.\n\nAnd this is some text.", "> This is a quote.\n\nAnd this is some text."},
		{"trailing quote stripped", "My reply.\n\n> original line 1\n> original line 2", "My reply."},
		{"attribution and quote", "Looks good.\n\nOn Mon, Jan 1, 2024 John <j@x.com> wrote:\n> please review", "Looks good."},
		{"attribution without quote marks", "My reply.\n\nOn Wed, Sep 25, 2013, richard wrote:\noriginal text", "My reply."},
		{"original message separator", "Foo\n\n-------- Original Message --------\n\nTHE END.", "Foo"},
		{"outlook header block", "This is the actual reply.\n\nFrom: Some One <a@b.com>\nSent: Monday\nTo: Someone\nSubject: hi\n\nquoted body", "This is the actual reply."},
		{"french attribution", "C'est super !\n\nLe 4 janv. 2016 19:03, \"Neil\" <a@b.com> a écrit :\n> quoted", "C'est super !"},
		{"german attribution", "Hey :)\n\nAm 03.02.2016 3:35 schrieb Max <a@b.com>:\n> quoted", "Hey :)"},
		{"cyrillic wrote verb", "Yes.\n\n6 октября 2014 lidel написал:\n> quoted", "Yes."},
		{"localized signature", "My answer.\n\nEnvoyé depuis mon iPhone", "My answer."},
		{"swedish header block", "Hi everyone!\n\nFrån: Foo <a@b.com>\nSkickat: den 5 juni\nTill: x@y.com\nÄmne: hi\n\nbody", "Hi everyone!"},
		{"attribution only is empty", "On Mon, Jan 1, 2024 at 10:00 John <j@x.com> wrote:\n> please review", ""},
		{"prose ending in wrote kept", "Hi Bob,\nThanks for the report you wrote\nI'll fix it.", "Hi Bob,\nThanks for the report you wrote\nI'll fix it."},
		{"on with year and no time kept", "Hi,\nOn the 2024 roadmap we have three items.\nPlease review.", "Hi,\nOn the 2024 roadmap we have three items.\nPlease review."},
		{"date prose kept", "Notes:\n5 issues 2024 fixed at 9:15 today\nmore notes", "Notes:\n5 issues 2024 fixed at 9:15 today\nmore notes"},
		{"header needs from first", "Quick note:\nTo: which server?\nFrom: tests pass.\nThanks", "Quick note:\nTo: which server?\nFrom: tests pass.\nThanks"},
		{"indented header block", "Reply text.\n\n  From: A <a@b.com>\n  Sent: Monday\n  To: x\n  Subject: hi\n\nbody", "Reply text."},
		{"chinese signature", "回复内容\n\n發自我的iPhone", "回复内容"},
		{"japanese signature", "返信します\n\niPhoneから送信", "返信します"},
		{"chinese header block", "回复内容\n\n发件人：张三\n收件人：李四\n主题：你好\n\n原文", "回复内容"},
		{"japanese header block", "本文です\n\n差出人：山田\n宛先：田中\n件名：こんにちは\n\n原文", "本文です"},
		{"name-first attribution", "Okay.\n\nErlend <meta@x.com> schrieb am Di., 16. Aug. 2016\num 12:52 Uhr:\n> quoted", "Okay."},
		{"chinese attribution", "你好，谢谢回复。\n\n在 2024年1月1日，张三 <z@x.com> 写道：\n> 原始内容", "你好，谢谢回复。"},
		{"japanese attribution", "了解しました。\n\n田中さんは書きました：\n> 引用", "了解しました。"},
		{"korean attribution", "감사합니다.\n\n홍길동님이 작성:\n> 인용", "감사합니다."},
		{"email mention kept", "I asked Bob <bob@x.com> and he wrote back yes.\nSo we proceed.", "I asked Bob <bob@x.com> and he wrote back yes.\nSo we proceed."},
		{"trailing mailbox glyph", "My reply here.\n\nᐧ", "My reply here."},
		{"on with year and time prose kept", "On the 2024 roadmap we should meet at 10:00.\nI'll send invites.", "On the 2024 roadmap we should meet at 10:00.\nI'll send invites."},
		{"spanish year and time prose kept", "El informe del 2024 estará listo a las 10:00.\nGracias.", "El informe del 2024 estará listo a las 10:00.\nGracias."},
		{"chinese prose kept", "谢谢，已测试。\n发自我的内心的感谢", "谢谢，已测试。\n发自我的内心的感谢"},
		{"korean prose kept", "확인했습니다.\n이 문서는 회사에서 보냄", "확인했습니다.\n이 문서는 회사에서 보냄"},
		{"japanese prose kept", "了解しました。\n資料は会議から送信", "了解しました。\n資料は会議から送信"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.expected, extractReply(c.input))
		})
	}
}

func TestSearchMessagesWithoutCharset(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	go func() {
		_, _ = io.WriteString(serverConn, "* PREAUTH [CAPABILITY IMAP4rev1] ready\r\n")
		scanner := bufio.NewScanner(serverConn)
		for scanner.Scan() {
			tag, cmd, _ := strings.Cut(scanner.Text(), " ")
			if cmd == "SEARCH UNSEEN" {
				_, _ = io.WriteString(serverConn, "* SEARCH 1 2\r\n"+tag+" OK done\r\n")
			} else {
				_, _ = io.WriteString(serverConn, tag+" BAD unexpected "+cmd+"\r\n")
			}
		}
	}()

	c, err := client.New(clientConn)
	require.NoError(t, err)
	c.SetState(imap.SelectedState, nil)
	ids, err := searchMessages(c, &imap.SearchCriteria{WithoutFlags: []string{imap.SeenFlag}})
	require.NoError(t, err)
	assert.Equal(t, []uint32{1, 2}, ids)
}
