// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"fmt"

	"gitea.dev/modules/generate"
	"gitea.dev/modules/log"
)

type ConfigOption struct {
	Section, Key, Value string
}

// SaveConfigOptions writes the options to app.ini, all other options in the file stay as they are
func SaveConfigOptions(options ...ConfigOption) error {
	// not from CfgProvider, loading the settings has changed some of its values
	file, err := NewConfigProviderFromFile(CustomConf)
	if err != nil {
		return err
	}
	for _, opt := range options {
		file.Section(opt.Section).Key(opt.Key).SetValue(opt.Value)
	}
	if err := file.Save(); err != nil {
		return err
	}
	for _, opt := range options {
		CfgProvider.Section(opt.Section).Key(opt.Key).SetValue(opt.Value)
	}
	return nil
}

// EnsureSecrets saves the missing secrets to app.ini, cluster deployments depend on it. Only the server calls it, so other commands don't write the file
func EnsureSecrets() error {
	var generated []ConfigOption
	if InternalToken == "" {
		token, err := generate.NewInternalToken()
		if err != nil {
			return fmt.Errorf("EnsureSecrets: %w", err)
		}
		generated = append(generated, ConfigOption{"security", "INTERNAL_TOKEN", token})
	}

	ensureJWTSecret := func(section, uriKey, key string) error {
		if _, err := loadJWTSecret(CfgProvider.Section(section), uriKey, key); err == nil {
			return nil
		} else if CfgProvider.Section(section).Key(uriKey).String() != "" {
			return fmt.Errorf("EnsureSecrets: [%s].%s: %w", section, uriKey, err) // generating one would conflict with the URI
		}
		_, secret := generate.NewJwtSecretWithBase64()
		generated = append(generated, ConfigOption{section, key, secret})
		return nil
	}
	// FIXME: at the moment, no matter oauth2 is enabled or not, it must generate a "oauth2 JWT_SECRET"
	// Because this secret is also used as GeneralTokenSigningSecret (as a quick not-that-breaking fix for some legacy problems).
	// Including: account validation token, etc ...
	// In main branch, the signing token should be refactored (eg: one unique for LFS/OAuth2/etc ...)
	if err := ensureJWTSecret("oauth2", "JWT_SECRET_URI", "JWT_SECRET"); err != nil {
		return err
	}
	if LFS.StartServer {
		if err := ensureJWTSecret("server", "LFS_JWT_SECRET_URI", "LFS_JWT_SECRET"); err != nil {
			return err
		}
	}
	if len(generated) == 0 {
		return nil
	}

	if err := SaveConfigOptions(generated...); err != nil {
		return fmt.Errorf("EnsureSecrets: unable to save the generated secrets: %w", err)
	}
	loadSecretsFrom(CfgProvider)
	return nil
}

// loadSecretsFrom loads the secrets which EnsureSecrets generates if they are missing
func loadSecretsFrom(rootCfg ConfigProvider) {
	InternalToken = loadSecret(rootCfg.Section("security"), "INTERNAL_TOKEN_URI", "INTERNAL_TOKEN")
	if secret, err := loadJWTSecret(rootCfg.Section("oauth2"), "JWT_SECRET_URI", "JWT_SECRET"); err == nil && InstallLock {
		generalSigningSecret.Store(&secret)
	}
	LFS.JWTSecretBytes = nil
	if LFS.StartServer && InstallLock {
		LFS.JWTSecretBytes, _ = loadJWTSecret(rootCfg.Section("server"), "LFS_JWT_SECRET_URI", "LFS_JWT_SECRET")
	}
}

// reportInvalidSecrets ignores missing secrets, EnsureSecrets generates them
func reportInvalidSecrets(rootCfg ConfigProvider) {
	report := func(section, uriKey, key string) {
		sec := rootCfg.Section(section)
		if sec.Key(uriKey).String() == "" && sec.Key(key).String() == "" {
			return
		}
		if _, err := loadJWTSecret(sec, uriKey, key); err != nil {
			LogStartupProblem(1, log.ERROR, "Invalid secret in `[%s].%s` or `%s`: %v", section, key, uriKey, err)
		}
	}
	report("oauth2", "JWT_SECRET_URI", "JWT_SECRET")
	if LFS.StartServer {
		report("server", "LFS_JWT_SECRET_URI", "LFS_JWT_SECRET")
	}
}

func loadJWTSecret(sec ConfigSection, uriKey, key string) ([]byte, error) {
	return generate.DecodeJwtSecretBase64(loadSecret(sec, uriKey, key))
}
