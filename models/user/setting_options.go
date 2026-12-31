// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

const (
	// SettingsKeyHiddenCommentTypes is the setting key for hidden comment types
	SettingsKeyHiddenCommentTypes = "issue.hidden_comment_types"
	// SettingsKeyIssueTimelineOrder is the setting key for issue and pull request timeline order
	SettingsKeyIssueTimelineOrder = "issue.timeline_order"
	// SettingsKeyDiffWhitespaceBehavior is the setting key for whitespace behavior of diff
	SettingsKeyDiffWhitespaceBehavior = "diff.whitespace_behaviour"
	// SettingsKeyShowOutdatedComments is the setting key whether or not to show outdated comments in PRs
	SettingsKeyShowOutdatedComments = "comment_code.show_outdated"

	// SignupIP is the IP address that the user signed up with
	SignupIP = "signup.ip"
	// SignupUserAgent is the user agent that the user signed up with
	SignupUserAgent = "signup.user_agent"

	SettingsKeyCodeViewShowFileTree = "code_view.show_file_tree"

	SettingsKeyDashboardTab        = "dashboard.tab" // last viewed tab
	SettingsKeyDashboardDefaultTab = "dashboard.default_tab"
	DashboardTabOverview           = "overview"
	DashboardTabActivity           = "activity"

	SettingsKeyEmailNotificationGiteaActions        = "email_notification.gitea_actions"
	SettingEmailNotificationGiteaActionsAll         = "all"
	SettingEmailNotificationGiteaActionsFailureOnly = "failure-only" // Default for actions email preference
	SettingEmailNotificationGiteaActionsDisabled    = "disabled"

	SettingsKeyManagedSSHKey = "managed_ssh.key"

	SettingsKeyActionsConfig = "actions.config"

	// SettingsKeyAccountDeactivated is set while an account is deactivated, unlike for a registration that waits for its confirmation
	SettingsKeyAccountDeactivated = "account.deactivated"
	SettingAccountDeactivated     = "true"
	SettingAccountDeactivatedSync = "sync" // by the sync of an authentication source, which can activate it again
)
