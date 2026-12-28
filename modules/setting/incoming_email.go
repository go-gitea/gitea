// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"

	"gitea.dev/modules/log"
)

const IncomingEmailTokenPlaceholder = "%{token}"

var IncomingEmail = struct {
	// Enable handling of incoming emails.
	Enabled bool

	// The email address including the %{token} placeholder that will be replaced per user/action.
	// Example: incoming+%{token}@example.com
	// The placeholder must appear in the user part of the address (before the @).
	ReplyToAddress string

	// IMAP server host
	Host string

	// IMAP server port
	Port int `example:""`

	// Username of the receiving account
	Username string

	// Password of the receiving account
	Password string

	// Whether the IMAP server uses TLS.
	UseTLS bool `ini:"USE_TLS"`

	// If set to true, completely ignores server certificate validation errors. This option is unsafe.
	SkipTLSVerify bool `ini:"SKIP_TLS_VERIFY"`

	// The mailbox name where incoming mail will end up.
	Mailbox string

	// Whether handled messages should be deleted from the mailbox.
	DeleteHandledMessage bool

	// Maximum size of a message to handle. Bigger messages are ignored. Set to 0 to allow every size.
	MaximumMessageSize uint32
}{
	Mailbox:              "INBOX",
	DeleteHandledMessage: true,
	MaximumMessageSize:   10485760,
}

var defaultIncomingEmail = IncomingEmail

func loadIncomingEmailFrom(rootCfg ConfigProvider) {
	IncomingEmail = defaultIncomingEmail
	mustMapSetting(rootCfg, "email.incoming", &IncomingEmail)

	if !IncomingEmail.Enabled {
		return
	}

	if err := checkReplyToAddress(); err != nil {
		log.Fatal("Invalid incoming_mail.REPLY_TO_ADDRESS (%s): %v", IncomingEmail.ReplyToAddress, err)
	}
}

func checkReplyToAddress() error {
	parsed, err := mail.ParseAddress(IncomingEmail.ReplyToAddress)
	if err != nil {
		return err
	}

	if parsed.Name != "" {
		return errors.New("name must not be set")
	}

	placeholderCount := strings.Count(IncomingEmail.ReplyToAddress, IncomingEmailTokenPlaceholder)
	userPart, _, _ := strings.Cut(IncomingEmail.ReplyToAddress, "@")
	if placeholderCount != 1 || !strings.Contains(userPart, IncomingEmailTokenPlaceholder) {
		return fmt.Errorf("%s must appear in the user part of the address (before the @)", IncomingEmailTokenPlaceholder)
	}
	return nil
}
