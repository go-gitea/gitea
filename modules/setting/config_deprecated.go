// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"strconv"

	"gitea.dev/modules/util"
)

func invertBool(old ConfigKey) string {
	return strconv.FormatBool(!old.MustBool())
}

// deprecatedConverters are for the @deprecated options in app.example.ini whose replacement needs another value
var deprecatedConverters = map[optionName]func(old ConfigKey) string{
	{"mailer", "MAILER_TYPE"}:             func(old ConfigKey) string { return util.Iif(old.String() == "sendmail", "sendmail", "") },
	{"mailer", "IS_TLS_ENABLED"}:          func(old ConfigKey) string { return util.Iif(old.MustBool(), "smtps", "smtp+starttls") },
	{"mailer", "DISABLE_HELO"}:            invertBool,
	{"mailer", "ENABLE_HTML_ALTERNATIVE"}: invertBool,
	{"git.reflog", "ENABLED"}:             func(old ConfigKey) string { return util.Iif(old.String() == "false", "false", "true") },
	{"git.reflog", "EXPIRATION"}:          func(old ConfigKey) string { return old.String() + ".days" },
	{"repository.pull-request", "POPULATE_SQUASH_COMMENT_WITH_COMMIT_MESSAGES"}: func(old ConfigKey) string { return util.Iif(old.MustBool(), "COMMIT_MESSAGES", "PR_BODY") },
}

// applyDeprecatedKeys copies each @deprecated option to its replacement unless the replacement is present
func applyDeprecatedKeys(rootCfg ConfigProvider) {
	for _, name := range exampleConfig().deprecated {
		oldSec, _ := rootCfg.GetSection(name[0])
		if oldSec == nil || !oldSec.HasKey(name[1]) {
			continue
		}
		replacedBy := exampleConfig().rules[name].replacedBy
		deprecatedSetting(rootCfg, name[0], name[1], replacedBy[0], replacedBy[1])
		if newSec, _ := rootCfg.GetSection(replacedBy[0]); newSec != nil && newSec.HasKey(replacedBy[1]) {
			continue
		}
		oldKey := oldSec.Key(name[1])
		value := oldKey.String()
		if convert := deprecatedConverters[name]; convert != nil {
			value = convert(oldKey)
		}
		if value != "" {
			_, _ = rootCfg.Section(replacedBy[0]).NewKey(replacedBy[1], value)
		}
	}
	migrateDeprecatedStorageKeys(rootCfg)
}
