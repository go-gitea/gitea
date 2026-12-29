// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"context"
	"net"
	"net/mail"
	"strings"
	"text/template"
	"time"

	"gitea.dev/modules/log"
	"gitea.dev/modules/util"

	"github.com/kballard/go-shellquote"
)

// Mailer represents mail service.
type Mailer struct {
	Name                 string              `ini:"NAME"` // only shown on the admin config page
	SubjectPrefix        string              `ini:"SUBJECT_PREFIX"`
	OverrideHeader       map[string][]string `ini:"-"`
	Protocol             string              `ini:"PROTOCOL" enum:"smtp,smtps,smtp+starttls,smtp+unix,sendmail,dummy"`
	SMTPAddr             string              `ini:"SMTP_ADDR"`
	SMTPPort             string              `ini:"SMTP_PORT"`
	EnableHelo           bool                `ini:"ENABLE_HELO"`
	HeloHostname         string              `ini:"HELO_HOSTNAME"`
	ForceTrustServerCert bool                `ini:"FORCE_TRUST_SERVER_CERT"`

	// Use client certificate in connection.
	UseClientCert                 bool               `ini:"USE_CLIENT_CERT"`
	ClientCertFile                string             `ini:"CLIENT_CERT_FILE"`
	ClientKeyFile                 string             `ini:"CLIENT_KEY_FILE"`
	From                          string             `ini:"FROM"`
	EnvelopeFrom                  string             `ini:"ENVELOPE_FROM"`
	OverrideEnvelopeFrom          bool               `ini:"-"`
	FromName                      string             `ini:"-"`
	FromEmail                     string             `ini:"-"`
	FromDisplayNameFormat         string             `ini:"FROM_DISPLAY_NAME_FORMAT"`
	FromDisplayNameFormatTemplate *template.Template `ini:"-"`
	User                          string             `ini:"USER"`
	Passwd                        string             `ini:"PASSWD"`
	SendAsPlainText               bool               `ini:"SEND_AS_PLAIN_TEXT"`
	SendmailPath                  string             `ini:"SENDMAIL_PATH"`
	SendmailArgs                  []string           `ini:"-"`
	SendmailTimeout               time.Duration      `ini:"SENDMAIL_TIMEOUT" zero:"allowed"`
	SendmailConvertCRLF           bool               `ini:"SENDMAIL_CONVERT_CRLF"`
	EmbedAttachmentImages         bool
}

// MailService the global mailer
var MailService *Mailer

func loadMailsFrom(rootCfg ConfigProvider) {
	loadMailerFrom(rootCfg)
	loadRegisterMailFrom(rootCfg)
	loadNotifyMailFrom(rootCfg)
	loadIncomingEmailFrom(rootCfg)
}

func loadMailerFrom(rootCfg ConfigProvider) {
	sec := rootCfg.Section("mailer")
	mailService := new(withDefaults(Mailer{Name: AppName}, "mailer"))
	var opts struct {
		Enabled bool
	}
	mustMapSetting(rootCfg, "mailer", &opts)
	declareOptionsOf(sec, mailService)
	declareOptionsOf(sec, &struct {
		SendmailArgs string
	}{})
	declareOptions(sec, "HOST")
	overrideHeader := rootCfg.Section("mailer.override_header").Keys()
	if !opts.Enabled {
		return
	}

	// Handle Deprecations and map on to new configuration
	// DEPRECATED should not be removed because users maybe upgrade from lower version to the latest version
	// if these are removed, the warning will not be shown
	deprecatedSetting(rootCfg, "mailer", "HOST", "mailer", "SMTP_ADDR")
	if sec.HasKey("HOST") && !sec.HasKey("SMTP_ADDR") {
		givenHost := sec.Key("HOST").String()
		var err error
		mailService.SMTPAddr, mailService.SMTPPort, err = net.SplitHostPort(givenHost)
		if err != nil && strings.Contains(err.Error(), "missing port in address") {
			mailService.SMTPAddr = givenHost
		} else if err != nil {
			log.Fatal("Invalid mailer.HOST (%s): %v", givenHost, err)
		}
		mailService.SMTPAddr = util.IfZero(mailService.SMTPAddr, "127.0.0.1")
	}

	if protocol := sec.Key("PROTOCOL"); protocol.String() == "smtp+startls" {
		LogStartupProblem(1, log.ERROR, "Deprecated fallback `[mailer]` `PROTOCOL = smtp+startls` present. Use `[mailer]` `PROTOCOL = smtp+starttls` instead.")
		protocol.SetValue("smtp+starttls")
	}

	MailService = mailService
	mustMapSetting(rootCfg, "mailer", MailService)
	MailService.From = util.IfZero(MailService.From, MailService.User)

	MailService.OverrideHeader = make(map[string][]string)
	for _, key := range overrideHeader {
		MailService.OverrideHeader[key.Name()] = key.Strings(",")
	}

	// Infer SMTPPort if not set
	if MailService.SMTPPort == "" {
		switch MailService.Protocol {
		case "smtp":
			MailService.SMTPPort = "25"
		case "smtps":
			MailService.SMTPPort = "465"
		case "smtp+starttls":
			MailService.SMTPPort = "587"
		}
	}

	// Infer Protocol
	if MailService.Protocol == "" {
		if strings.ContainsAny(MailService.SMTPAddr, "/\\") {
			MailService.Protocol = "smtp+unix"
		} else {
			switch MailService.SMTPPort {
			case "25":
				MailService.Protocol = "smtp"
			case "465":
				MailService.Protocol = "smtps"
			case "587":
				MailService.Protocol = "smtp+starttls"
			default:
				LogStartupProblem(1, log.ERROR, "unable to infer unspecified mailer.PROTOCOL from mailer.SMTP_PORT = %q, assume using smtps", MailService.SMTPPort)
				MailService.Protocol = "smtps"
				if MailService.SMTPPort == "" {
					MailService.SMTPPort = "465"
				}
			}
		}
	}

	// we want to warn if users use SMTP on a non-local IP;
	// we might as well take the opportunity to check that it has an IP at all
	// This check is not needed for sendmail
	switch MailService.Protocol {
	case "sendmail":
		var err error
		MailService.SendmailArgs, err = shellquote.Split(sec.Key("SENDMAIL_ARGS").String())
		if err != nil {
			LogStartupProblem(1, log.ERROR, "Failed to parse Sendmail args: '%s' with error %v", sec.Key("SENDMAIL_ARGS").String(), err)
		}
	case "smtp", "smtps", "smtp+starttls", "smtp+unix":
		ips := tryResolveAddr(MailService.SMTPAddr)
		if MailService.Protocol == "smtp" {
			for _, ip := range ips {
				if !ip.IP.IsLoopback() {
					log.Warn("connecting over insecure SMTP protocol to non-local address is not recommended")
					break
				}
			}
		}
	case "dummy": // just mention and do nothing
	}

	if MailService.From != "" {
		parsed, err := mail.ParseAddress(MailService.From)
		if err != nil {
			log.Fatal("Invalid mailer.FROM (%s): %v", MailService.From, err)
		}
		MailService.FromName = parsed.Name
		MailService.FromEmail = parsed.Address
	} else {
		LogStartupProblem(1, log.ERROR, "no mailer.FROM provided, email system may not work.")
	}

	var err error
	MailService.FromDisplayNameFormatTemplate, err = template.New("mailFrom").Parse(MailService.FromDisplayNameFormat)
	if err != nil {
		LogStartupProblem(1, log.ERROR, "mailer.FROM_DISPLAY_NAME_FORMAT is no valid template: %v", err)
		MailService.FromDisplayNameFormatTemplate = template.Must(template.New("mailFrom").Parse(withDefaults(Mailer{}, "mailer").FromDisplayNameFormat))
	}

	switch MailService.EnvelopeFrom {
	case "":
		MailService.OverrideEnvelopeFrom = false
	case "<>":
		MailService.EnvelopeFrom = ""
		MailService.OverrideEnvelopeFrom = true
	default:
		parsed, err := mail.ParseAddress(MailService.EnvelopeFrom)
		if err != nil {
			log.Fatal("Invalid mailer.ENVELOPE_FROM (%s): %v", MailService.EnvelopeFrom, err)
		}
		MailService.OverrideEnvelopeFrom = true
		MailService.EnvelopeFrom = parsed.Address
	}
}

func loadRegisterMailFrom(rootCfg ConfigProvider) {
	if !rootCfg.Section("service").Key("REGISTER_EMAIL_CONFIRM").MustBool() {
		return
	} else if MailService == nil {
		LogStartupProblem(1, log.WARN, "Register Mail Service: Mail Service is not enabled")
		return
	}
	Service.RegisterEmailConfirm = true
}

func loadNotifyMailFrom(rootCfg ConfigProvider) {
	if !rootCfg.Section("service").Key("ENABLE_NOTIFY_MAIL").MustBool() {
		return
	} else if MailService == nil {
		LogStartupProblem(1, log.WARN, "Notify Mail Service: Mail Service is not enabled")
		return
	}
	Service.EnableNotifyMail = true
}

func tryResolveAddr(addr string) []net.IPAddr {
	if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
		addr = addr[1 : len(addr)-1]
	}
	ip := net.ParseIP(addr)
	if ip != nil {
		return []net.IPAddr{{IP: ip}}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, addr)
	if err != nil {
		log.Warn("could not look up mailer.SMTP_ADDR: %v", err)
		return nil
	}
	return ips
}
