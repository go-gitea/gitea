// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"context"
	"fmt"

	activities_model "gitea.dev/models/activities"
	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	password_module "gitea.dev/modules/auth/password"
	issue_indexer "gitea.dev/modules/indexer/issues"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/system"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	repo_service "gitea.dev/services/repository"
)

type UpdateOptionField[T any] struct {
	FieldValue T
	FromSync   bool
}

func UpdateOptionFieldFromValue[T any](value T) optional.Option[UpdateOptionField[T]] {
	return optional.Some(UpdateOptionField[T]{FieldValue: value})
}

func UpdateOptionFieldFromSync[T any](value T) optional.Option[UpdateOptionField[T]] {
	return optional.Some(UpdateOptionField[T]{FieldValue: value, FromSync: true})
}

func UpdateOptionFieldFromPtr[T any](value *T) optional.Option[UpdateOptionField[T]] {
	if value == nil {
		return optional.None[UpdateOptionField[T]]()
	}
	return UpdateOptionFieldFromValue(*value)
}

type UpdateOptions struct {
	KeepEmailPrivate             optional.Option[bool]
	FullName                     optional.Option[string]
	Website                      optional.Option[string]
	Location                     optional.Option[string]
	Description                  optional.Option[string]
	AllowGitHook                 optional.Option[bool]
	MaxRepoCreation              optional.Option[int]
	IsRestricted                 optional.Option[bool]
	Visibility                   optional.Option[structs.VisibleType]
	KeepActivityPrivate          optional.Option[bool]
	Language                     optional.Option[string]
	Theme                        optional.Option[string]
	DiffViewStyle                optional.Option[string]
	AllowCreateOrganization      optional.Option[bool]
	IsActive                     optional.Option[UpdateOptionField[bool]]
	IsAdmin                      optional.Option[UpdateOptionField[bool]]
	UserType                     optional.Option[user_model.UserType]
	EmailNotificationsPreference optional.Option[string]
	SetLastLogin                 bool
	RepoAdminChangeTeamAccess    optional.Option[bool]
}

func UpdateUser(ctx context.Context, u *user_model.User, opts *UpdateOptions) error {
	cols := make([]string, 0, 20)

	oldIsActive, oldIsRestricted, oldIsAdmin, oldVisibility, oldType := u.IsActive, u.IsRestricted, u.IsAdmin, u.Visibility, u.Type
	oldRepoAdminChangeTeamAccess := u.RepoAdminChangeTeamAccess

	if opts.KeepEmailPrivate.Has() {
		u.KeepEmailPrivate = opts.KeepEmailPrivate.Value()

		cols = append(cols, "keep_email_private")
	}

	if opts.FullName.Has() {
		u.FullName = opts.FullName.Value()

		cols = append(cols, "full_name")
	}
	if opts.Website.Has() {
		u.Website = opts.Website.Value()

		cols = append(cols, "website")
	}
	if opts.Location.Has() {
		u.Location = opts.Location.Value()

		cols = append(cols, "location")
	}
	if opts.Description.Has() {
		u.Description = opts.Description.Value()

		cols = append(cols, "description")
	}
	if opts.Language.Has() {
		u.Language = opts.Language.Value()

		cols = append(cols, "language")
	}
	if opts.Theme.Has() {
		u.Theme = opts.Theme.Value()

		cols = append(cols, "theme")
	}
	if opts.DiffViewStyle.Has() {
		u.DiffViewStyle = opts.DiffViewStyle.Value()

		cols = append(cols, "diff_view_style")
	}

	if opts.AllowGitHook.Has() {
		u.AllowGitHook = opts.AllowGitHook.Value()

		cols = append(cols, "allow_git_hook")
	}

	if opts.MaxRepoCreation.Has() {
		u.MaxRepoCreation = opts.MaxRepoCreation.Value()

		cols = append(cols, "max_repo_creation")
	}

	if opts.IsActive.Has() {
		isActive := opts.IsActive.Value()
		deactivated := ""
		if isActive.FromSync {
			var err error
			if deactivated, err = user_model.GetUserSetting(ctx, u.ID, user_model.SettingsKeyAccountDeactivated); err != nil {
				return err
			}
		}
		if deactivated != user_model.SettingAccountDeactivated { // a sync must not activate an account that an admin deactivated
			u.IsActive = isActive.FieldValue
			cols = append(cols, "is_active")
		}
	}
	if opts.IsRestricted.Has() {
		u.IsRestricted = opts.IsRestricted.Value()

		cols = append(cols, "is_restricted")
	}
	if opts.IsAdmin.Has() {
		if opts.IsAdmin.Value().FieldValue /* true */ {
			u.IsAdmin = opts.IsAdmin.Value().FieldValue // set IsAdmin=true
			cols = append(cols, "is_admin")
		} else if !user_model.IsLastAdminUser(ctx, u) /* not the last admin */ {
			u.IsAdmin = opts.IsAdmin.Value().FieldValue // it's safe to change it from false to true (not the last admin)
			cols = append(cols, "is_admin")
		} else /* IsAdmin=false but this is the last admin user */ { //nolint:gocritic // make it easier to read
			if !opts.IsAdmin.Value().FromSync {
				return user_model.ErrDeleteLastAdminUser{UID: u.ID}
			}
			// else: syncing from external-source, this user is the last admin, so skip the "IsAdmin=false" change
		}
	}

	// only validate and persist the visibility when it actually changes
	if opts.Visibility.Has() && opts.Visibility.Value() != u.Visibility {
		if !u.IsOrganization() && !setting.Service.AllowedUserVisibilityModesSlice.IsAllowedVisibility(opts.Visibility.Value()) {
			return fmt.Errorf("visibility mode not allowed: %s", opts.Visibility.Value().String())
		}
		u.Visibility = opts.Visibility.Value()

		cols = append(cols, "visibility")
	}
	if opts.KeepActivityPrivate.Has() {
		if forced := setting.Service.ForceUserActivityVisibility; forced != "" && opts.KeepActivityPrivate.Value() != (forced == "private") {
			return util.ErrorWrap(util.ErrUnprocessableContent, "activity visibility is forced to %s", forced)
		}
		u.KeepActivityPrivate = opts.KeepActivityPrivate.Value()

		cols = append(cols, "keep_activity_private")
	}

	if opts.AllowCreateOrganization.Has() {
		u.AllowCreateOrganization = opts.AllowCreateOrganization.Value()

		cols = append(cols, "allow_create_organization")
	}
	if opts.RepoAdminChangeTeamAccess.Has() {
		u.RepoAdminChangeTeamAccess = opts.RepoAdminChangeTeamAccess.Value()

		cols = append(cols, "repo_admin_change_team_access")
	}

	if opts.UserType.Has() && opts.UserType.Value() != u.Type {
		if err := CheckConvertUserType(u); err != nil {
			return err
		}
		u.Type = opts.UserType.Value()
		cols = append(cols, "type")
	}

	if opts.EmailNotificationsPreference.Has() {
		u.EmailNotificationsPreference = opts.EmailNotificationsPreference.Value()

		cols = append(cols, "email_notifications_preference")
	}

	if opts.SetLastLogin {
		u.SetLastLogin()

		cols = append(cols, "last_login_unix")
	}

	var repos repo_model.RepositoryList
	if err := db.WithTx(ctx, func(ctx context.Context) (err error) {
		if err := user_model.UpdateUserCols(ctx, u, cols...); err != nil {
			return err
		}
		if u.Visibility != oldVisibility {
			if repos, err = updateReposForOwnerVisibility(ctx, u); err != nil {
				return err
			}
		}
		if u.IsActive == oldIsActive {
			return nil
		}
		if u.IsActive {
			return user_model.DeleteUserSetting(ctx, u.ID, user_model.SettingsKeyAccountDeactivated)
		}
		// without it, an inactive account with an unconfirmed email is a pending registration that its user can activate
		deactivated := util.Iif(opts.IsActive.Value().FromSync, user_model.SettingAccountDeactivatedSync, user_model.SettingAccountDeactivated)
		return user_model.SetUserSetting(ctx, u.ID, user_model.SettingsKeyAccountDeactivated, deactivated)
	}); err != nil {
		return err
	}

	for _, repo := range repos { // git daemon and the issue indexer store whether a repository is public
		if err := repo_service.CheckDaemonExportOK(ctx, repo); err != nil {
			log.Error("CheckDaemonExportOK[%s]: %v", repo.FullName(), err)
		}
		issue_indexer.UpdateRepoIndexer(ctx, repo.ID)
	}

	if u.IsActive != oldIsActive {
		audit.Record(ctx, audit_model.UserActive, u, "active", u.IsActive)
	}
	if u.IsAdmin != oldIsAdmin {
		audit.Record(ctx, audit_model.UserAdmin, u, "admin", u.IsAdmin)
	}
	if u.IsRestricted != oldIsRestricted {
		audit.Record(ctx, audit_model.UserRestricted, u, "restricted", u.IsRestricted)
	}
	if u.Visibility != oldVisibility {
		action := util.Iif(u.IsOrganization(), audit_model.OrganizationVisibility, audit_model.UserVisibility)
		audit.Record(ctx, action, u, "old_visibility", oldVisibility.String(), "new_visibility", u.Visibility.String())
	}
	if u.Type != oldType {
		audit.Record(ctx, audit_model.UserType, u, "user_type", u.Type.DisplayName())
	}
	if u.RepoAdminChangeTeamAccess != oldRepoAdminChangeTeamAccess {
		audit.Record(ctx, audit_model.OrganizationTeamAccess, u, "repo_admin_change_team_access", u.RepoAdminChangeTeamAccess)
	}

	return nil
}

// updateReposForOwnerVisibility returns the repositories of the owner. Their forks depend on the visibility of their own owners.
func updateReposForOwnerVisibility(ctx context.Context, owner *user_model.User) (repo_model.RepositoryList, error) {
	repos, _, err := repo_model.GetUserRepositories(ctx, repo_model.SearchRepoOptions{OwnerID: owner.ID, Private: true, ListOptions: db.ListOptionsAll})
	if err != nil {
		return nil, err
	}
	for _, repo := range repos {
		repo.Owner = owner
		if err := access_model.RecalculateAccesses(ctx, repo); err != nil {
			return nil, fmt.Errorf("RecalculateAccesses: %w", err)
		}
		if !owner.IsOrganization() || owner.Visibility != structs.VisibleTypePrivate {
			continue // the stars and watches would be lost for good
		}
		if _, err := db.GetEngine(ctx).Where("repo_id = ?", repo.ID).Cols("is_private").Update(&activities_model.Action{IsPrivate: true}); err != nil {
			return nil, err
		}
		if err := repo_model.ClearRepoStars(ctx, repo.ID); err != nil {
			return nil, err
		}
		if err := repo_model.ClearRepoWatches(ctx, repo.ID); err != nil {
			return nil, err
		}
	}
	return repos, nil
}

type UpdateAuthOptions struct {
	LoginSource        optional.Option[int64]
	LoginName          optional.Option[string]
	Password           optional.Option[string]
	MustChangePassword optional.Option[bool]
	ProhibitLogin      optional.Option[bool]
}

func UpdateAuth(ctx context.Context, u *user_model.User, opts *UpdateAuthOptions) error {
	if u.IsTypeBot() && (opts.Password.Has() || opts.LoginSource.Value() != 0 || opts.LoginName.Value() != "") {
		return util.NewInvalidArgumentErrorf("a bot account cannot have a password or authentication source")
	}
	loginSourceChanged := false
	authSourceName := ""
	if opts.LoginSource.Has() {
		source, err := auth_model.GetSourceByID(ctx, opts.LoginSource.Value())
		if err != nil {
			return err
		}

		loginSourceChanged = u.LoginSource != source.ID
		authSourceName = source.Name

		u.LoginType = source.Type
		u.LoginSource = source.ID
	}
	if opts.LoginName.Has() {
		u.LoginName = opts.LoginName.Value()
	}

	deleteAuthTokens := false
	if opts.Password.Has() && (u.IsLocal() || u.IsOAuth2()) {
		password := opts.Password.Value()

		if len(password) < setting.MinPasswordLength {
			return password_module.ErrMinLength
		}
		if !password_module.IsComplexEnough(password) {
			return password_module.ErrComplexity
		}
		if err := password_module.IsPwned(ctx, password); err != nil {
			return err
		}

		if err := u.SetPassword(password); err != nil {
			return err
		}

		deleteAuthTokens = true
	}

	if opts.MustChangePassword.Has() {
		u.MustChangePassword = opts.MustChangePassword.Value()
	}
	oldProhibitLogin := u.ProhibitLogin
	if opts.ProhibitLogin.Has() {
		u.ProhibitLogin = opts.ProhibitLogin.Value()
	}

	if err := user_model.UpdateUserCols(ctx, u, "login_type", "login_source", "login_name", "passwd", "passwd_hash_algo", "salt", "must_change_password", "prohibit_login"); err != nil {
		return err
	}

	if deleteAuthTokens {
		if err := auth_model.DeleteAuthTokensByUserID(ctx, u.ID); err != nil {
			return err
		}

		audit.Record(ctx, audit_model.UserPassword, u)
	}
	if loginSourceChanged {
		audit.Record(ctx, audit_model.UserAuthenticationSource, u, "auth_source", authSourceName)
	}
	if u.ProhibitLogin != oldProhibitLogin {
		audit.Record(ctx, audit_model.UserProhibitLogin, u, "prohibit_login", u.ProhibitLogin)
	}

	return nil
}

func CheckConvertUserType(u *user_model.User) error {
	switch {
	case u.IsAdmin:
		return user_model.ErrBotCanNotBeAdmin
	case !u.IsIndividual() && !u.IsTypeBot():
		return user_model.ErrUserTypeCanNotConvert
	case !u.IsLocal():
		return user_model.ErrBotMustBeLocal
	}
	return nil
}

// SyncForcedActivityVisibility applies FORCE_USER_ACTIVITY_VISIBILITY to all users when it changed since the last start
func SyncForcedActivityVisibility(ctx context.Context) error {
	lastConfig := new(system.LastConfig)
	if err := system.AppState.Get(ctx, lastConfig); err != nil {
		return err
	}
	forced := setting.Service.ForceUserActivityVisibility
	if lastConfig.ForceUserActivityVisibility == forced {
		return nil
	}
	if forced != "" {
		log.Info("FORCE_USER_ACTIVITY_VISIBILITY changed to %q, updating all users", forced)
		if err := user_model.UpdateAllUsersKeepActivityPrivate(ctx, forced == "private"); err != nil {
			return err
		}
	}
	lastConfig.ForceUserActivityVisibility = forced
	return system.AppState.Set(ctx, lastConfig)
}
