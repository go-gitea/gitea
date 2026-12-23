// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
)

// Admin settings
var Admin = struct {
	DisableRegularOrgCreation   bool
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
		UserDisabledFeatures        []string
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
