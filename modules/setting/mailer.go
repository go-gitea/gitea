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
	// Name of the mail service on the config page of the admin panel, defaults to APP_NAME
	Name string `ini:"NAME" example:""` // only shown on the admin config page

	// Prefix displayed before subject in mail
	SubjectPrefix  string              `ini:"SUBJECT_PREFIX"`
	OverrideHeader map[string][]string `ini:"-"`

	// Mail server protocol. One of "smtp", "smtps", "smtp+starttls", "smtp+unix", "sendmail", "dummy".
	// - sendmail: use the operating system's `sendmail` command instead of SMTP. This is common on Linux systems.
	// - dummy: send email messages to the log as a testing phase.
	// If your provider does not explicitly say which protocol it uses but does provide a port,
	// you can set SMTP_PORT instead and this will be inferred.
	// (Before 1.18, see the notice, this was controlled via MAILER_TYPE and IS_TLS_ENABLED.)
	Protocol string `ini:"PROTOCOL" enum:"smtp,smtps,smtp+starttls,smtp+unix,sendmail,dummy"`

	// Mail server address, e.g. smtp.gmail.com.
	// For smtp+unix, this should be a path to a unix socket instead.
	// (Before 1.18, see the notice, this was combined with SMTP_PORT as HOST.)
	SMTPAddr string `ini:"SMTP_ADDR"`

	// Mail server port. Common ports are:
	//   25:  insecure SMTP
	//   465: SMTP Secure
	//   587: StartTLS
	// If no protocol is specified, it will be inferred by this setting.
	// (Before 1.18, this was combined with SMTP_ADDR as HOST.)
	SMTPPort string `ini:"SMTP_PORT"`

	// Enable HELO operation.
	EnableHelo bool `ini:"ENABLE_HELO"`

	// Custom hostname for HELO operation.
	// If no value is provided, one is retrieved from system.
	HeloHostname string `ini:"HELO_HOSTNAME"`

	// If set to `true`, completely ignores server certificate validation errors.
	// This option is unsafe. Consider adding the certificate to the system trust store instead.
	ForceTrustServerCert bool `ini:"FORCE_TRUST_SERVER_CERT"`

	// Use client certificate in connection.
	UseClientCert  bool   `ini:"USE_CLIENT_CERT"`
	ClientCertFile string `ini:"CLIENT_CERT_FILE" example:"custom/mailer/cert.pem"`
	ClientKeyFile  string `ini:"CLIENT_KEY_FILE" example:"custom/mailer/key.pem"`

	// Mail from address, RFC 5322. This can be just an email address, or the `"Name" <email@example.com>` format
	From string `ini:"FROM"`

	// Sometimes it is helpful to use a different address on the envelope. Set this to use ENVELOPE_FROM as the from on the envelope. Set to `<>` to send an empty address.
	EnvelopeFrom         string `ini:"ENVELOPE_FROM"`
	OverrideEnvelopeFrom bool   `ini:"-"`
	FromName             string `ini:"-"`
	FromEmail            string `ini:"-"`

	// If gitea sends mails on behave of users, it will just use the name also displayed in the WebUI. If you want e.g. `Mister X (by CodeIt) <gitea@codeit.net>`,
	// set it to `{{ .DisplayName }} (by {{ .AppName }})`. Available Variables: `.DisplayName`, `.AppName` and `.Domain`.
	FromDisplayNameFormat         string             `ini:"FROM_DISPLAY_NAME_FORMAT"`
	FromDisplayNameFormatTemplate *template.Template `ini:"-"`

	// Mailer user name and password, if required by provider.
	User string `ini:"USER"`

	// Use PASSWD = `your password` for quoting if you use special characters in the password.
	Passwd string `ini:"PASSWD"`

	// Send mails only in plain text, without HTML alternative
	SendAsPlainText bool `ini:"SEND_AS_PLAIN_TEXT"`

	// Specify an alternative sendmail binary
	SendmailPath string   `ini:"SENDMAIL_PATH"`
	SendmailArgs []string `ini:"-"`

	// Timeout for Sendmail
	SendmailTimeout time.Duration `ini:"SENDMAIL_TIMEOUT" zero:"allowed"`

	// convert \r\n to \n for Sendmail
	SendmailConvertCRLF bool `ini:"SENDMAIL_CONVERT_CRLF"`

	// convert links of attached images to inline images. Only for images hosted in this gitea instance.
	EmbedAttachmentImages bool
}

// MailService the global mailer
var MailService *Mailer

func loadMailsFrom(rootCfg ConfigProvider) {
	loadMailerFrom(rootCfg)
	loadRegisterMailFrom(rootCfg)
	loadNotifyMailFrom(rootCfg)
	loadIncomingEmailFrom(rootCfg)
}

const defaultFromDisplayNameFormat = "{{ .DisplayName }}"

func loadMailerFrom(rootCfg ConfigProvider) {
	sec := rootCfg.Section("mailer")
	mailService := &Mailer{
		Name:                  AppName,
		EnableHelo:            true,
		FromDisplayNameFormat: defaultFromDisplayNameFormat,
		SendmailPath:          "sendmail",
		SendmailTimeout:       5 * time.Minute,
		SendmailConvertCRLF:   true,
	}
	var opts struct {
		// Enable the mail service
		Enabled bool
	}
	mustMapSetting(rootCfg, "mailer", &opts)
	declareOptionsOf(sec, mailService)
	declareOptionsOf(sec, &struct {
		// Specify any extra sendmail arguments
		// WARNING: if your sendmail program interprets options you should set this to "--" or terminate these args with "--"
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

	MailService.FromDisplayNameFormatTemplate, _ = template.New("mailFrom").Parse(defaultFromDisplayNameFormat)
	if MailService.FromDisplayNameFormat != defaultFromDisplayNameFormat {
		template, err := template.New("mailFrom").Parse(MailService.FromDisplayNameFormat)
		if err != nil {
			LogStartupProblem(1, log.ERROR, "mailer.FROM_DISPLAY_NAME_FORMAT is no valid template: %v", err)
		} else {
			MailService.FromDisplayNameFormatTemplate = template
		}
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
