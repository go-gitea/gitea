// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"path/filepath"
	"strings"
	"text/template"
	"time"

	"gitea.dev/modules/consts"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"

	gossh "golang.org/x/crypto/ssh"
)

type sshSettings struct {
	// Disable SSH feature when not available
	Disabled bool `ini:"DISABLE_SSH"`

	// Whether to use the builtin SSH server or not.
	StartBuiltinServer bool `ini:"START_SSH_SERVER"`

	// Expect PROXY protocol header on connections to the built-in SSH server
	UseProxyProtocol bool `ini:"SSH_SERVER_USE_PROXY_PROTOCOL"`

	// Username to use for the builtin SSH server. If blank, then it is the value of RUN_USER.
	BuiltinServerUser string `ini:"BUILTIN_SSH_SERVER_USER" example:""`

	// Domain name to be exposed in clone URL, defaults to the domain part of ROOT_URL
	Domain string `ini:"SSH_DOMAIN" example:""`

	// Port number to be exposed in clone URL.
	// If you need a different "SSH clone port" from the real "SSH listen port", set the SSH_LISTEN_PORT separately.
	Port int `ini:"SSH_PORT"`

	// The network interface that the builtin SSH server should listen on
	ListenHost string `ini:"SSH_LISTEN_HOST"`
	ListenPort int    `ini:"-"` // defaults to Port

	// SSH username displayed in clone URLs. It defaults to BUILTIN_SSH_SERVER_USER or RUN_USER.
	// If it is set to "(DOER_USERNAME)", it will use current signed-in user's username.
	// This option is only for some advanced users who have configured their SSH reverse-proxy
	// and need to use different usernames for git SSH clone.
	// Most users should just leave it blank.
	User string `ini:"SSH_USER"`

	// Root path of SSH user directory for the system's standalone SSH server if Gitea is not using its builtin SSH server.
	// Default is the '.ssh' directory in the run user's home directory.
	RootPath string `ini:"SSH_ROOT_PATH" example:""`

	// Gitea will create an authorized_keys file by default when it is not using the builtin SSH server
	// If you intend to use the AuthorizedKeysCommand functionality then you should turn this off.
	CreateAuthorizedKeysFile bool `ini:"SSH_CREATE_AUTHORIZED_KEYS_FILE"`

	// Gitea will create an authorized_principals file by default when it is not using the builtin SSH server
	// If you intend to use the AuthorizedPrincipalsCommand functionality then you should turn this off.
	CreateAuthorizedPrincipalsFile bool `ini:"SSH_CREATE_AUTHORIZED_PRINCIPALS_FILE"`

	// For the builtin SSH server, choose the supported ciphers/key-exchange-algorithms/MACs for SSH connections.
	// The supported names are listed in https://github.com/golang/crypto/blob/master/ssh/common.go.
	// Leave them empty to use the Golang crypto's recommended default values.
	// For system SSH (non-builtin SSH server), this setting has no effect.
	ServerCiphers      []string `ini:"SSH_SERVER_CIPHERS"`
	ServerKeyExchanges []string `ini:"SSH_SERVER_KEY_EXCHANGES"`
	ServerMACs         []string `ini:"SSH_SERVER_MACS"`

	// For the built-in SSH server, choose the keypair to offer as the host key
	// The private key should be at SSH_SERVER_HOST_KEY and the public SSH_SERVER_HOST_KEY.pub
	// relative paths are made absolute relative to the APP_DATA_PATH
	// Missing gitea.* default keys are created on startup
	ServerHostKeys []string `ini:"SSH_SERVER_HOST_KEYS"`

	// Enable SSH Authorized Key Backup when rewriting all keys, default is false
	AuthorizedKeysBackup bool `ini:"SSH_AUTHORIZED_KEYS_BACKUP"`

	// Template for the command of each key in the authorized_keys file, available variables: AppPath, AppWorkPath, CustomConf, CustomPath, Key
	AuthorizedKeysCommandTemplate         string             `ini:"SSH_AUTHORIZED_KEYS_COMMAND_TEMPLATE"`
	AuthorizedKeysCommandTemplateTemplate *template.Template `ini:"-"`

	// Determines which principals to allow
	// - empty: if SSH_TRUSTED_USER_CA_KEYS is empty this will default to off, otherwise will default to email, username.
	// - off: Do not allow authorized principals
	// - email: the principal must match the user's email
	// - username: the principal must match the user's username
	// - anything: there will be no checking on the content of the principal
	AuthorizedPrincipalsAllow   []string `ini:"SSH_AUTHORIZED_PRINCIPALS_ALLOW" example:"email, username"`
	AuthorizedPrincipalsEnabled bool     `ini:"-"`

	// Enable SSH Authorized Principals Backup when rewriting all keys, default is true
	AuthorizedPrincipalsBackup bool `ini:"SSH_AUTHORIZED_PRINCIPALS_BACKUP"`

	// Specifies the public keys of certificate authorities that are trusted to sign user certificates for authentication.
	// Multiple keys should be comma separated.
	// E.g."ssh-<algorithm> <key>". or "ssh-<algorithm> <key1>, ssh-<algorithm> <key2>".
	// For more information see "TrustedUserCAKeys" in the sshd config manpages.
	TrustedUserCAKeys []string `ini:"SSH_TRUSTED_USER_CA_KEYS"`

	// Absolute path of the `TrustedUserCaKeys` file gitea will manage.
	// Default this `RUN_USER`/.ssh/gitea-trusted-user-ca-keys.pem
	// If you're running your own ssh server and you want to use the gitea managed file you'll also need to modify your
	// sshd_config to point to this file. The official docker image will automatically work without further configuration.
	TrustedUserCAKeysFile   string            `ini:"SSH_TRUSTED_USER_CA_KEYS_FILENAME"`
	TrustedUserCAKeysParsed []gossh.PublicKey `ini:"-"`

	// Enable exposure of SSH clone URL to anonymous visitors, default is false
	ExposeAnonymous bool `ini:"SSH_EXPOSE_ANONYMOUS"`

	// Timeout for any write to ssh connections. (Set to -1 to disable all timeouts.)
	// Will default to the PER_WRITE_TIMEOUT.
	PerWriteTimeout time.Duration `ini:"SSH_PER_WRITE_TIMEOUT" zero:"allowed"`

	// Timeout per Kb written to ssh connections.
	// Will default to the PER_WRITE_PER_KB_TIMEOUT.
	PerWritePerKbTimeout time.Duration `ini:"SSH_PER_WRITE_PER_KB_TIMEOUT" zero:"allowed"`

	// Indicate whether to check minimum key size with corresponding type
	MinimumKeySizeCheck bool
	MinimumKeySizes     map[string]int `ini:"-"`
}

var SSH = defaultSSHSettings()

func defaultSSHSettings() sshSettings {
	return sshSettings{
		Port:                           22,
		MinimumKeySizeCheck:            true,
		MinimumKeySizes:                map[string]int{"ed25519": consts.AsymKeyMinBitsEC, "ed25519-sk": consts.AsymKeyMinBitsEC, "ecdsa": consts.AsymKeyMinBitsEC, "ecdsa-sk": consts.AsymKeyMinBitsEC, "mldsa44-ed25519": consts.AsymKeyMinBitsMLDSA44, "rsa": consts.AsymKeyMinBitsRsa},
		ServerHostKeys:                 []string{"ssh/gitea.rsa", "ssh/gitea.ed25519", "ssh/gitea.ecdsa", "ssh/gitea.mldsa44-ed25519", "ssh/gogs.rsa"},
		AuthorizedKeysCommandTemplate:  "{{.AppPath}} --config={{.CustomConf}} serv key-{{.Key.ID}}",
		CreateAuthorizedKeysFile:       true,
		AuthorizedPrincipalsBackup:     true,
		CreateAuthorizedPrincipalsFile: true,
		PerWriteTimeout:                PerWriteTimeout,
		PerWritePerKbTimeout:           PerWritePerKbTimeout,
	}
}

func parseAuthorizedPrincipalsAllow(values []string) ([]string, bool) {
	anything := false
	email := false
	username := false
	for _, value := range values {
		v := strings.ToLower(strings.TrimSpace(value))
		switch v {
		case "off":
			return []string{"off"}, false
		case "email":
			email = true
		case "username":
			username = true
		case "anything":
			anything = true
		}
	}
	if anything {
		return []string{"anything"}, true
	}

	authorizedPrincipalsAllow := []string{}
	if username {
		authorizedPrincipalsAllow = append(authorizedPrincipalsAllow, "username")
	}
	if email {
		authorizedPrincipalsAllow = append(authorizedPrincipalsAllow, "email")
	}

	return authorizedPrincipalsAllow, true
}

func loadSSHFrom(rootCfg ConfigProvider) {
	homeDir, err := util.HomeDir()
	if err != nil {
		log.Fatal("Failed to get home directory: %v", err)
	}
	homeDir = strings.ReplaceAll(homeDir, "\\", "/")
	SSH = defaultSSHSettings()
	SSH.RootPath = filepath.Join(homeDir, ".ssh")
	SSH.Domain = AppDomain
	SSH.BuiltinServerUser = RunUser // ensure loadRunModeFrom has been executed before this
	mustMapSetting(rootCfg, "server", &SSH)
	var opts struct {
		// The port number that the builtin SSH server should listen on, defaults to SSH_PORT
		ListenPort optional.Option[int] `ini:"SSH_LISTEN_PORT"`
	}
	mustMapSetting(rootCfg, "server", &opts)
	SSH.ListenPort = opts.ListenPort.ValueOrDefault(SSH.Port)
	SSH.User = util.IfZero(SSH.User, SSH.BuiltinServerUser)

	for i, key := range SSH.ServerHostKeys {
		if !filepath.IsAbs(key) {
			SSH.ServerHostKeys[i] = filepath.Join(AppDataPath, key)
		}
	}

	// When disable SSH, start builtin server value is ignored.
	if SSH.Disabled {
		SSH.StartBuiltinServer = false
	}

	SSH.TrustedUserCAKeysFile = util.IfZero(SSH.TrustedUserCAKeysFile, filepath.Join(SSH.RootPath, "gitea-trusted-user-ca-keys.pem"))

	for _, caKey := range SSH.TrustedUserCAKeys {
		pubKey, _, _, _, err := gossh.ParseAuthorizedKey([]byte(caKey))
		if err != nil {
			log.Fatal("Failed to parse TrustedUserCaKeys: %s %v", caKey, err)
		}

		SSH.TrustedUserCAKeysParsed = append(SSH.TrustedUserCAKeysParsed, pubKey)
	}
	defaultPrincipalsAllow := util.Iif(len(SSH.TrustedUserCAKeys) > 0, []string{"username", "email"}, []string{"off"})
	principalsAllow := util.IfEmpty(SSH.AuthorizedPrincipalsAllow, defaultPrincipalsAllow)
	SSH.AuthorizedPrincipalsAllow, SSH.AuthorizedPrincipalsEnabled = parseAuthorizedPrincipalsAllow(principalsAllow)

	minimumKeySizes := rootCfg.Section("ssh.minimum_key_sizes").Keys()
	for _, key := range minimumKeySizes {
		if size := key.MustInt(); size != -1 {
			SSH.MinimumKeySizes[strings.ToLower(key.Name())] = size
		} else {
			delete(SSH.MinimumKeySizes, strings.ToLower(key.Name()))
		}
	}

	if !SSH.AuthorizedPrincipalsEnabled {
		SSH.AuthorizedPrincipalsBackup = false
		SSH.CreateAuthorizedPrincipalsFile = false
	}

	SSH.AuthorizedKeysCommandTemplateTemplate = template.Must(template.New("").Parse(SSH.AuthorizedKeysCommandTemplate))
}
