// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package audit

import (
	"context"

	audit_model "gitea.dev/models/audit"
	repository_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
)

// ScopedActions holds the action variants for a resource that can be owned by a
// repository, organization, user or the instance itself. RecordScoped selects
// the matching one based on the owner/repo passed at the call site.
type ScopedActions struct {
	Repo   audit_model.Action
	Org    audit_model.Action
	User   audit_model.Action
	System audit_model.Action
}

var (
	SecretAdd = ScopedActions{
		Repo: audit_model.RepositorySecretAdd,
		Org:  audit_model.OrganizationSecretAdd,
		User: audit_model.UserSecretAdd,
	}
	SecretUpdate = ScopedActions{
		Repo: audit_model.RepositorySecretUpdate,
		Org:  audit_model.OrganizationSecretUpdate,
		User: audit_model.UserSecretUpdate,
	}
	SecretRemove = ScopedActions{
		Repo: audit_model.RepositorySecretRemove,
		Org:  audit_model.OrganizationSecretRemove,
		User: audit_model.UserSecretRemove,
	}

	OAuth2ApplicationAdd = ScopedActions{
		User:   audit_model.UserOAuth2ApplicationAdd,
		Org:    audit_model.OrganizationOAuth2ApplicationAdd,
		System: audit_model.SystemOAuth2ApplicationAdd,
	}
	OAuth2ApplicationUpdate = ScopedActions{
		User:   audit_model.UserOAuth2ApplicationUpdate,
		Org:    audit_model.OrganizationOAuth2ApplicationUpdate,
		System: audit_model.SystemOAuth2ApplicationUpdate,
	}
	OAuth2ApplicationSecret = ScopedActions{
		User:   audit_model.UserOAuth2ApplicationSecret,
		Org:    audit_model.OrganizationOAuth2ApplicationSecret,
		System: audit_model.SystemOAuth2ApplicationSecret,
	}
	OAuth2ApplicationRemove = ScopedActions{
		User:   audit_model.UserOAuth2ApplicationRemove,
		Org:    audit_model.OrganizationOAuth2ApplicationRemove,
		System: audit_model.SystemOAuth2ApplicationRemove,
	}
	OAuth2ApplicationRevoke = ScopedActions{
		User: audit_model.UserOAuth2ApplicationRevoke,
	}

	ManagedSSHKeyGenerate = ScopedActions{
		User: audit_model.UserManagedSSHKeyGenerate,
		Org:  audit_model.OrganizationManagedSSHKeyGenerate,
	}

	WebhookAdd = ScopedActions{
		Repo:   audit_model.RepositoryWebhookAdd,
		Org:    audit_model.OrganizationWebhookAdd,
		User:   audit_model.UserWebhookAdd,
		System: audit_model.SystemWebhookAdd,
	}
	WebhookUpdate = ScopedActions{
		Repo:   audit_model.RepositoryWebhookUpdate,
		Org:    audit_model.OrganizationWebhookUpdate,
		User:   audit_model.UserWebhookUpdate,
		System: audit_model.SystemWebhookUpdate,
	}
	WebhookRemove = ScopedActions{
		Repo:   audit_model.RepositoryWebhookRemove,
		Org:    audit_model.OrganizationWebhookRemove,
		User:   audit_model.UserWebhookRemove,
		System: audit_model.SystemWebhookRemove,
	}

	RunnerToken = ScopedActions{
		Repo:   audit_model.RepositoryRunnerToken,
		Org:    audit_model.OrganizationRunnerToken,
		User:   audit_model.UserRunnerToken,
		System: audit_model.SystemRunnerToken,
	}
	RunnerUpdate = ScopedActions{
		Repo:   audit_model.RepositoryRunnerUpdate,
		Org:    audit_model.OrganizationRunnerUpdate,
		User:   audit_model.UserRunnerUpdate,
		System: audit_model.SystemRunnerUpdate,
	}
	RunnerRegister = ScopedActions{
		Repo:   audit_model.RepositoryRunnerRegister,
		Org:    audit_model.OrganizationRunnerRegister,
		User:   audit_model.UserRunnerRegister,
		System: audit_model.SystemRunnerRegister,
	}
	RunnerEnable = ScopedActions{
		Repo:   audit_model.RepositoryRunnerEnable,
		Org:    audit_model.OrganizationRunnerEnable,
		User:   audit_model.UserRunnerEnable,
		System: audit_model.SystemRunnerEnable,
	}
	RunnerDisable = ScopedActions{
		Repo:   audit_model.RepositoryRunnerDisable,
		Org:    audit_model.OrganizationRunnerDisable,
		User:   audit_model.UserRunnerDisable,
		System: audit_model.SystemRunnerDisable,
	}
	RunnerRemove = ScopedActions{
		Repo:   audit_model.RepositoryRunnerRemove,
		Org:    audit_model.OrganizationRunnerRemove,
		User:   audit_model.UserRunnerRemove,
		System: audit_model.SystemRunnerRemove,
	}

	RunnerGroupAdd = ScopedActions{
		Org:    audit_model.OrganizationRunnerGroupAdd,
		User:   audit_model.UserRunnerGroupAdd,
		System: audit_model.SystemRunnerGroupAdd,
	}
	RunnerGroupUpdate = ScopedActions{
		Org:    audit_model.OrganizationRunnerGroupUpdate,
		User:   audit_model.UserRunnerGroupUpdate,
		System: audit_model.SystemRunnerGroupUpdate,
	}
	RunnerGroupRemove = ScopedActions{
		Org:    audit_model.OrganizationRunnerGroupRemove,
		User:   audit_model.UserRunnerGroupRemove,
		System: audit_model.SystemRunnerGroupRemove,
	}
	RunnerGroupToken = ScopedActions{
		Org:    audit_model.OrganizationRunnerGroupToken,
		User:   audit_model.UserRunnerGroupToken,
		System: audit_model.SystemRunnerGroupToken,
	}

	VariableAdd = ScopedActions{
		Repo:   audit_model.RepositoryVariableAdd,
		Org:    audit_model.OrganizationVariableAdd,
		User:   audit_model.UserVariableAdd,
		System: audit_model.SystemVariableAdd,
	}
	VariableUpdate = ScopedActions{
		Repo:   audit_model.RepositoryVariableUpdate,
		Org:    audit_model.OrganizationVariableUpdate,
		User:   audit_model.UserVariableUpdate,
		System: audit_model.SystemVariableUpdate,
	}
	VariableRemove = ScopedActions{
		Repo:   audit_model.RepositoryVariableRemove,
		Org:    audit_model.OrganizationVariableRemove,
		User:   audit_model.UserVariableRemove,
		System: audit_model.SystemVariableRemove,
	}

	PackageRemove = ScopedActions{
		Org:  audit_model.OrganizationPackageRemove,
		User: audit_model.UserPackageRemove,
	}
)

// RunnerToggle returns the actions for enabling or disabling a runner.
func RunnerToggle(disabled bool) ScopedActions {
	if disabled {
		return RunnerDisable
	}
	return RunnerEnable
}

// resolveScope maps an (owner, repo) pair to the scoped action and audit scope.
// The rules cover every multi-scope resource (secrets, OAuth2 apps, webhooks):
// a repo wins when set, a nil owner means the instance, otherwise the owner's
// kind decides.
func resolveScope(actions ScopedActions, owner *user_model.User, repo *repository_model.Repository) (audit_model.Action, audit_model.EntityRef) {
	switch {
	case repo != nil:
		return actions.Repo, ScopeFromRepository(repo)
	case owner == nil:
		return actions.System, ScopeSystem()
	case owner.IsOrganization():
		return actions.Org, ScopeFromUser(owner)
	default:
		return actions.User, ScopeFromUser(owner)
	}
}

// RecordScoped records an audit event for a resource owned by a repository (repo
// set), organization, user, or the instance (owner nil, repo nil). It picks the
// scoped action and scope; each variant carries its own message template, so the
// wording follows automatically. Metadata is supplied as alternating
// string-key/value pairs, like Record.
func RecordScoped(ctx context.Context, owner *user_model.User, repo *repository_model.Repository, actions ScopedActions, metadata ...any) {
	action, scope := resolveScope(actions, owner, repo)
	if action == "" {
		log.Error("audit: no action configured for scope type %s", scope.Type)
		return
	}
	Record(ctx, action, scope, metadata...)
}

func RecordScopedByID(ctx context.Context, ownerID, repoID int64, actions ScopedActions, metadata ...any) {
	if !setting.AuditRecordEnabled() {
		return
	}
	var owner *user_model.User
	var repo *repository_model.Repository
	var err error
	if repoID != 0 {
		repo, err = repository_model.GetRepositoryByID(ctx, repoID)
	} else if ownerID != 0 {
		owner, err = user_model.GetUserByID(ctx, ownerID)
	}
	if err != nil {
		log.Error("audit: load scope owner=%d repo=%d: %v", ownerID, repoID, err)
		return
	}
	RecordScoped(ctx, owner, repo, actions, metadata...)
}
