// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
)

// Admin settings
var Admin = struct {
	// Disallow regular (non-admin) users from creating organizations.
	DisableRegularOrgCreation bool

	// Default configuration for email notifications for users (user configurable). Options: enabled, onmention, andyourown, disabled
	DefaultEmailNotification    string                `ini:"DEFAULT_EMAIL_NOTIFICATIONS" enum:"enabled,onmention,andyourown,disabled"`
	UserDisabledFeatures        container.Set[string] `ini:"-"`
	ExternalUserDisableFeatures container.Set[string] `ini:"-"`
}{
	DefaultEmailNotification: "enabled",
}

var validUserFeatures = container.SetOf(
	UserFeatureDeletion,
	UserFeatureManageSSHKeys,
	UserFeatureManageGPGKeys,
	UserFeatureManageMFA,
	UserFeatureManageCredentials,
	UserFeatureChangeUsername,
	UserFeatureChangeFullName,
)

var defaultAdmin = Admin

func loadAdminFrom(rootCfg ConfigProvider) {
	Admin = defaultAdmin
	mustMapSetting(rootCfg, "admin", &Admin)
	var lists struct {
		// Disabled features for users could be "deletion", "manage_ssh_keys", "manage_gpg_keys", "manage_mfa", "manage_credentials" more features can be disabled in future
		// - deletion: a user cannot delete their own account
		// - manage_ssh_keys: a user cannot configure ssh keys
		// - manage_gpg_keys: a user cannot configure gpg keys
		// - manage_mfa: a user cannot configure mfa devices
		// - manage_credentials: a user cannot configure emails or passwords
		UserDisabledFeatures []string

		// Comma separated list of disabled features ONLY if the user has an external login type (eg. LDAP, Oauth, etc.), could be "deletion", "manage_ssh_keys", "manage_gpg_keys", "manage_mfa", "manage_credentials". This setting is independent from `USER_DISABLED_FEATURES` and supplements its behavior.
		// - deletion: a user cannot delete their own account
		// - manage_ssh_keys: a user cannot configure ssh keys
		// - manage_gpg_keys: a user cannot configure gpg keys
		// - manage_mfa: a user cannot configure mfa devices
		// - manage_credentials: a user cannot configure emails or passwords
		// - change_username: a user cannot change their username
		// - change_full_name: a user cannot change their full name
		ExternalUserDisableFeatures []string
	}
	mustMapSetting(rootCfg, "admin", &lists)
	Admin.UserDisabledFeatures = container.SetOf(lists.UserDisabledFeatures...)
	Admin.ExternalUserDisableFeatures = container.SetOf(lists.ExternalUserDisableFeatures...).Union(Admin.UserDisabledFeatures)

	for feature := range Admin.UserDisabledFeatures {
		if !validUserFeatures.Contains(feature) {
			LogStartupProblem(1, log.WARN, "USER_DISABLED_FEATURES contains unknown feature %q", feature)
		}
	}
	for feature := range Admin.ExternalUserDisableFeatures {
		if !validUserFeatures.Contains(feature) && !Admin.UserDisabledFeatures.Contains(feature) {
			LogStartupProblem(1, log.WARN, "EXTERNAL_USER_DISABLE_FEATURES contains unknown feature %q", feature)
		}
	}
}

const (
	UserFeatureDeletion          = "deletion"
	UserFeatureManageSSHKeys     = "manage_ssh_keys"
	UserFeatureManageGPGKeys     = "manage_gpg_keys"
	UserFeatureManageMFA         = "manage_mfa"
	UserFeatureManageCredentials = "manage_credentials"
	UserFeatureChangeUsername    = "change_username"
	UserFeatureChangeFullName    = "change_full_name"
)
