// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2016 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

// Package v1 Gitea API
//
// This documentation describes the Gitea API.
//
//	Schemes: https, http
//	License: MIT http://opensource.org/licenses/MIT
//
//	Consumes:
//	- application/json
//
//	Produces:
//	- application/json
//
//	Security:
//	- BasicAuth :
//	- Token :
//	- AccessToken :
//	- AuthorizationHeaderToken :
//	- SudoParam :
//	- SudoHeader :
//	- TOTPHeader :
//
//	SecurityDefinitions:
//	BasicAuth:
//	     type: basic
//	Token:
//	     type: apiKey
//	     name: token
//	     in: query
//	     description: This authentication option is deprecated and disabled by default. Set DISABLE_QUERY_AUTH_TOKEN=false temporarily to restore it. Please use AuthorizationHeaderToken instead.
//	AccessToken:
//	     type: apiKey
//	     name: access_token
//	     in: query
//	     description: This authentication option is deprecated and disabled by default. Set DISABLE_QUERY_AUTH_TOKEN=false temporarily to restore it. Please use AuthorizationHeaderToken instead.
//	AuthorizationHeaderToken:
//	     type: apiKey
//	     name: Authorization
//	     in: header
//	     description: API tokens must be prepended with "token" followed by a space.
//	SudoParam:
//	     type: apiKey
//	     name: sudo
//	     in: query
//	     description: Sudo API request as the user provided as the key. Admin privileges are required.
//	SudoHeader:
//	     type: apiKey
//	     name: Sudo
//	     in: header
//	     description: Sudo API request as the user provided as the key. Admin privileges are required.
//	TOTPHeader:
//	     type: apiKey
//	     name: X-GITEA-OTP
//	     in: header
//	     description: Must be used in combination with BasicAuth if two-factor authentication is enabled.
//
// swagger:meta
package v1

import (
	gocontext "context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/cachegroup"
	"gitea.dev/modules/httplib"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/modules/validation"
	"gitea.dev/modules/web"
	"gitea.dev/modules/web/middleware"
	"gitea.dev/routers/api/v1/admin"
	"gitea.dev/routers/api/v1/misc"
	"gitea.dev/routers/api/v1/notify"
	"gitea.dev/routers/api/v1/org"
	"gitea.dev/routers/api/v1/packages"
	"gitea.dev/routers/api/v1/repo"
	"gitea.dev/routers/api/v1/settings"
	"gitea.dev/routers/api/v1/shared"
	"gitea.dev/routers/api/v1/token"
	"gitea.dev/routers/api/v1/user"
	"gitea.dev/routers/common"
	"gitea.dev/services/audit"
	"gitea.dev/services/auth"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"

	_ "gitea.dev/routers/api/v1/swagger" // for swagger generation

	chi_middleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
)

func sudo() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		sudo := ctx.FormString("sudo")
		if len(sudo) == 0 {
			sudo = ctx.Req.Header.Get("Sudo")
		}

		if len(sudo) > 0 {
			if ctx.IsSigned && ctx.Doer.IsAdmin {
				user, err := user_model.GetUserByName(ctx, sudo)
				if err != nil {
					if user_model.IsErrUserNotExist(err) {
						ctx.APIErrorNotFound()
					} else {
						ctx.APIErrorInternal(err)
					}
					return
				}
				log.Trace("Sudo from (%s) to: %s", ctx.Doer.Name, user.Name)

				audit.Record(ctx, audit_model.UserImpersonation, user)

				user.ExtDoerData = ctx.Doer.ExtDoerData
				ctx.Doer = user
				// keep the audit actor in step with the effective doer, and keep the admin attached to it
				ctx.Data[middleware.ContextDataKeyImpersonator] = ctx.Data[middleware.ContextDataKeySignedUser]
				ctx.Data[middleware.ContextDataKeySignedUser] = user
			} else {
				ctx.JSON(http.StatusForbidden, map[string]string{
					"message": "Only administrators allowed to sudo.",
				})
				return
			}
		}
	}
}

func repoAssignment() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		userName := ctx.PathParam("username")
		repoName := ctx.PathParam("reponame")

		var (
			owner *user_model.User
			err   error
		)

		// Check if the user is the same as the repository owner.
		if ctx.IsSigned && strings.EqualFold(ctx.Doer.LowerName, userName) {
			owner = ctx.Doer
		} else {
			owner, err = user_model.GetUserByName(ctx, userName)
			if err != nil {
				if user_model.IsErrUserNotExist(err) {
					if redirectUserID, err := user_model.LookupUserRedirect(ctx, userName); err == nil {
						context.RedirectToUser(ctx.Base, ctx.Doer, userName, redirectUserID)
					} else if user_model.IsErrUserRedirectNotExist(err) {
						ctx.APIErrorNotFound()
					} else {
						ctx.APIErrorInternal(err)
					}
				} else {
					ctx.APIErrorInternal(err)
				}
				return
			}
		}
		ctx.Repo.Owner = owner
		ctx.ContextUser = owner

		// Get repository.
		repo, err := repo_model.GetRepositoryByName(ctx, owner.ID, repoName)
		if err != nil {
			if repo_model.IsErrRepoNotExist(err) {
				redirectRepoID, err := context.LookupRedirectRepo(ctx, ctx.Doer, owner.ID, repoName)
				if err == nil {
					context.RedirectToRepo(ctx.Base, redirectRepoID)
				} else if repo_model.IsErrRedirectNotExist(err) {
					ctx.APIErrorNotFound()
				} else {
					ctx.APIErrorInternal(err)
				}
			} else {
				ctx.APIErrorInternal(err)
			}
			return
		}

		repo.Owner = owner
		ctx.Repo.Repository = repo

		{
			needTwoFactor, err := doerNeedTwoFactorAuth(ctx, ctx.Doer)
			if err != nil {
				ctx.APIErrorInternal(err)
				return
			}
			if needTwoFactor {
				ctx.Repo.Permission = access_model.PermissionNoAccess()
			} else {
				ctx.Repo.Permission, err = access_model.GetDoerRepoPermission(ctx, repo, ctx.Doer)
				if err != nil {
					ctx.APIErrorInternal(err)
					return
				}
			}
			if contextCache := cache.GetContextCache(ctx); contextCache != nil {
				contextCache.Put(cachegroup.RepoUserPermission, access_model.RepoUserPermissionCacheKey(repo.ID, ctx.Doer), ctx.Repo.Permission)
			}
		}

		if !ctx.Repo.Permission.HasAnyUnitAccessOrPublicAccess() {
			ctx.APIErrorNotFound()
			return
		}
	}
}

func doerNeedTwoFactorAuth(ctx gocontext.Context, doer *user_model.User) (bool, error) {
	if !setting.TwoFactorAuthEnforced {
		return false, nil
	}
	if doer == nil || !doer.IsIndividual() { // system doers like Actions tasks or deploy-keys can never enroll 2FA
		return false, nil
	}
	has, err := auth_model.HasTwoFactorOrWebAuthn(ctx, doer.ID)
	if err != nil {
		return false, err
	}
	return !has, nil
}

func reqPackageAccess(accessMode perm.AccessMode) func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if ctx.Package.AccessMode < accessMode {
			if ctx.IsSigned {
				ctx.APIError(http.StatusForbidden, "user should have specific permission or be a site admin")
			} else {
				ctx.APIError(http.StatusUnauthorized, "token is required")
			}
		}
	}
}

func rejectPublicOnly() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !user_model.IsPublicOnlyDoer(ctx.Doer) {
			return
		}

		ctx.APIError(http.StatusForbidden, "this endpoint is not available for public-only tokens")
	}
}

func authenticatedUserAsContextUser(allowSystemUser bool) func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !user_model.DoerTokenAllowsOwner(ctx.Doer, ctx.Doer) {
			ctx.APIError(http.StatusForbidden, "this endpoint is not available for public-only tokens")
			return
		}
		isIndividualOrBot := ctx.Doer.IsIndividual() || ctx.Doer.IsTypeBot()
		isSystem := ctx.Doer.ID < 0
		if !isIndividualOrBot || isSystem && !allowSystemUser {
			ctx.APIError(http.StatusForbidden, "this endpoint is only available for individual user or bot accounts")
			return
		}
		ctx.ContextUser = ctx.Doer
	}
}

// if a token is being used for auth, we check that it contains the required scope
// if a token is not being used, reqToken will enforce other sign in methods
func tokenRequiresScopes(requiredScopeCategories ...auth_model.AccessTokenScopeCategory) func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		// no scope required
		if len(requiredScopeCategories) == 0 {
			return
		}

		// Need OAuth2 token to be present.
		scope, scopeExists := user_model.GetDoerTokenScope(ctx.Doer)
		if !scopeExists {
			return
		}

		// use the http method to determine the access level
		requiredScopeLevel := auth_model.Read
		if ctx.Req.Method == http.MethodPost || ctx.Req.Method == http.MethodPut || ctx.Req.Method == http.MethodPatch || ctx.Req.Method == http.MethodDelete {
			requiredScopeLevel = auth_model.Write
		}

		// get the required scope for the given access level and category
		requiredScopes := auth_model.GetRequiredScopes(requiredScopeLevel, requiredScopeCategories...)
		allow, err := scope.HasScope(requiredScopes...)
		if err != nil {
			ctx.APIError(http.StatusForbidden, "checking scope failed: "+err.Error())
			return
		}

		if !allow {
			ctx.APIError(http.StatusForbidden, fmt.Sprintf("token does not have at least one of required scope(s), required=%v, token scope=%v", requiredScopes, scope))
		}
	}
}

// Contexter middleware already checks token for user sign in process.
func reqToken() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		// if a real user is signed in, or the user is from a Actions task, we are good
		if ctx.IsSigned {
			return
		}
		ctx.APIError(http.StatusUnauthorized, "token is required")
	}
}

func reqExploreSignIn() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if (setting.Service.RequireSignInViewStrict || setting.Service.Explore.RequireSigninView) && !ctx.IsSigned {
			ctx.APIError(http.StatusUnauthorized, "you must be signed in to search for users")
		}
	}
}

func reqUsersExploreEnabled() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if setting.Service.Explore.DisableUsersPage {
			ctx.APIErrorNotFound()
		}
	}
}

func reqCodeSearchEnabled() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !setting.Indexer.RepoIndexerEnabled || setting.Service.Explore.DisableCodePage || unit.TypeCode.UnitGlobalDisabled() {
			ctx.APIErrorNotFound()
			return
		}
		needTwoFactor, err := doerNeedTwoFactorAuth(ctx, ctx.Doer)
		if err != nil {
			ctx.APIErrorInternal(err)
		} else if needTwoFactor {
			ctx.APIError(http.StatusForbidden, "two-factor authentication is required")
		}
	}
}

func reqBasicOrRevProxyAuth() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if ctx.IsSigned && setting.Service.EnableReverseProxyAuthAPI && ctx.Data["AuthedMethod"] == auth.ReverseProxyMethodName {
			return
		}
		if !ctx.IsBasicAuth {
			ctx.APIError(http.StatusUnauthorized, "auth required")
			return
		}
	}
}

// reqSiteAdmin user should be the site admin
func reqSiteAdmin() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !ctx.IsUserSiteAdmin() {
			ctx.APIError(http.StatusForbidden, "user should be the site admin")
			return
		}
	}
}

func reqRepoDangerZone() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !access_model.CanDoerManageRepoDangerZone(ctx, ctx.Doer, ctx.Repo.Repository, &ctx.Repo.Permission) {
			ctx.APIError(http.StatusForbidden, "user has no permission to manage the danger zone")
			return
		}
	}
}

// reqSelfOrAdmin doer should be the same as the contextUser or site admin
func reqSelfOrAdmin() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !ctx.IsUserSiteAdmin() && ctx.ContextUser != ctx.Doer {
			ctx.APIError(http.StatusForbidden, "doer should be the site admin or be same as the target user")
			return
		}
	}
}

func reqRepoAdmin() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !ctx.IsUserRepoAdmin() && !ctx.IsUserSiteAdmin() {
			ctx.APIError(http.StatusForbidden, "user should be an owner or have admin permission of the repository")
			return
		}
	}
}

// TODO: refactor to use reqRepoAdmin instead of reqAdmin in the future
func reqAdmin() func(ctx *context.APIContext) { return reqRepoAdmin() }

// reqRepoWriter user should have a permission to write to a repo, or be a site admin
func reqRepoWriter(unitTypes ...unit.Type) func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !ctx.IsUserRepoWriter(unitTypes) && !ctx.IsUserRepoAdmin() && !ctx.IsUserSiteAdmin() {
			ctx.APIError(http.StatusForbidden, "user should have a permission to write to a repo")
			return
		}
	}
}

// reqActionsJobWriter requires write access before an Actions job changes something.
// Read access lets users post as themselves, a job would post as the account that all jobs share.
func reqActionsJobWriter(unitTypes ...unit.Type) func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if _, isJob := user_model.GetActionsUserTaskID(ctx.Doer); isJob && ctx.Req.Method != http.MethodGet && !ctx.IsUserRepoWriter(unitTypes) {
			ctx.APIError(http.StatusForbidden, "user should have a permission to write to a repo")
		}
	}
}

// reqRepoReader user should have specific read permission or be a repo admin or a site admin
func reqRepoReader(unitType unit.Type) func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !ctx.Repo.Permission.CanRead(unitType) && !ctx.IsUserRepoAdmin() && !ctx.IsUserSiteAdmin() {
			ctx.APIError(http.StatusForbidden, "user should have specific read permission or be a repo admin or a site admin")
			return
		}
	}
}

// reqAnyRepoReader user should have any permission to read repository or permissions of site admin
func reqAnyRepoReader() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !ctx.Repo.Permission.HasAnyUnitAccess() && !ctx.IsUserSiteAdmin() {
			ctx.APIError(http.StatusForbidden, "user should have any permission to read repository or permissions of site admin")
			return
		}
	}
}

// reqOrgOwnership user should be an organization owner, or a site admin
func reqOrgOwnership() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if rejectPublicOnly()(ctx); ctx.Written() { // org ownership reaches the org's private repos (hooks, teams, secrets)
			return
		}
		if ctx.IsUserSiteAdmin() {
			return
		}

		var orgID int64
		if ctx.Org.Organization != nil {
			orgID = ctx.Org.Organization.ID
		} else if ctx.Org.Team != nil {
			orgID = ctx.Org.Team.OrgID
		} else {
			setting.PanicInDevOrTesting("reqOrgOwnership: unprepared context")
			ctx.APIErrorInternal(errors.New("reqOrgOwnership: unprepared context"))
			return
		}

		isOwner, err := organization.IsOrganizationOwner(ctx, orgID, ctx.Doer.ID)
		if err != nil {
			ctx.APIErrorInternal(err)
			return
		} else if !isOwner {
			if ctx.Org.Organization != nil {
				ctx.APIError(http.StatusForbidden, "Must be an organization owner")
			} else {
				ctx.APIErrorNotFound()
			}
			return
		}
	}
}

// reqOrgVisible requires the organization to be visible to the doer, or a site admin
func reqOrgVisible() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if ctx.Org.Organization == nil {
			setting.PanicInDevOrTesting("reqOrgVisible: unprepared context")
			ctx.APIErrorInternal(errors.New("reqOrgVisible: unprepared context"))
			return
		}
		if !organization.HasOrgOrUserVisible(ctx, ctx.Org.Organization.AsUser(), ctx.Doer) {
			ctx.APIErrorNotFound()
			return
		}
	}
}

func teamAccessPrivileged(ctx *context.APIContext) (orgID int64, privileged, ok bool) {
	if ctx.IsUserSiteAdmin() {
		return 0, true, true
	}
	if ctx.Org.Team == nil {
		setting.PanicInDevOrTesting("teamAccess: unprepared context")
		ctx.APIErrorInternal(errors.New("teamAccess: unprepared context"))
		return 0, false, false
	}

	orgID = ctx.Org.Team.OrgID
	isOwner, err := organization.IsOrganizationOwner(ctx, orgID, ctx.Doer.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return 0, false, false
	} else if isOwner {
		return orgID, true, true
	}

	isTeamMember, err := organization.IsTeamMember(ctx, orgID, ctx.Org.Team.ID, ctx.Doer.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return 0, false, false
	}
	return orgID, isTeamMember, true
}

func denyNonTeamMember(ctx *context.APIContext, orgID int64) {
	isOrgMember, err := organization.IsOrganizationMember(ctx, orgID, ctx.Doer.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
	} else if isOrgMember {
		ctx.APIError(http.StatusForbidden, "Must be a team member")
	} else {
		ctx.APIErrorNotFound()
	}
}

// reqTeamReadAccess allows callers who can list the team to read its metadata.
// Non-members are admitted by the team's visibility tier and parent org visibility.
// Not sufficient for mutations — use reqOrgOwnership() or reqTeamMembership() for those.
func reqTeamReadAccess() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		orgID, privileged, ok := teamAccessPrivileged(ctx)
		if !ok || privileged {
			return
		}
		if ctx.Org.Organization == nil {
			setting.PanicInDevOrTesting("reqTeamReadAccess: organization not loaded")
			ctx.APIErrorInternal(errors.New("reqTeamReadAccess: organization not loaded"))
			return
		}

		visible, err := ctx.Org.Team.CanNonMemberReadMeta(ctx, ctx.Org.Organization.AsUser(), ctx.Doer)
		if err != nil {
			ctx.APIErrorInternal(err)
			return
		}
		if !visible {
			// Not admitted by visibility: 403 for org members, 404 otherwise.
			denyNonTeamMember(ctx, orgID)
		}
	}
}

// reqTeamMembership user should be a team member, or a site admin
func reqTeamMembership() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		orgID, privileged, ok := teamAccessPrivileged(ctx)
		if !ok || privileged {
			return
		}
		denyNonTeamMember(ctx, orgID)
	}
}

// reqOrgMembership user should be an organization member, or a site admin
func reqOrgMembership() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if ctx.IsUserSiteAdmin() {
			return
		}

		var orgID int64
		if ctx.Org.Organization != nil {
			orgID = ctx.Org.Organization.ID
		} else if ctx.Org.Team != nil {
			orgID = ctx.Org.Team.OrgID
		} else {
			setting.PanicInDevOrTesting("reqOrgMembership: unprepared context")
			ctx.APIErrorInternal(errors.New("reqOrgMembership: unprepared context"))
			return
		}

		if isMember, err := organization.IsOrganizationMember(ctx, orgID, ctx.Doer.ID); err != nil {
			ctx.APIErrorInternal(err)
			return
		} else if !isMember {
			if ctx.Org.Organization != nil {
				ctx.APIError(http.StatusForbidden, "Must be an organization member")
			} else {
				ctx.APIErrorNotFound()
			}
			return
		}
	}
}

func reqGitHook() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !ctx.Doer.CanEditGitHook() {
			ctx.APIError(http.StatusForbidden, "must be allowed to edit Git hooks")
			return
		}
	}
}

// reqWebhooksEnabled requires webhooks to be enabled by admin.
func reqWebhooksEnabled() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if setting.DisableWebhooks {
			ctx.APIError(http.StatusForbidden, "webhooks disabled by administrator")
			return
		}
	}
}

// reqOAuth2Enabled requires the OAuth2 provider to be enabled by admin.
func reqOAuth2Enabled() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !setting.OAuth2.Enabled {
			ctx.APIError(http.StatusForbidden, "oauth2 provider disabled by administrator")
			return
		}
	}
}

// reqStarsEnabled requires Starring to be enabled in the config.
func reqStarsEnabled() func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if setting.Repository.DisableStars {
			ctx.APIError(http.StatusForbidden, "stars disabled by administrator")
			return
		}
	}
}

func orgAssignment(args ...bool) func(ctx *context.APIContext) {
	var (
		assignOrg  bool
		assignTeam bool
	)
	if len(args) > 0 {
		assignOrg = args[0]
	}
	if len(args) > 1 {
		assignTeam = args[1]
	}
	return func(ctx *context.APIContext) {
		ctx.Org = new(context.APIOrganization)

		var err error
		if assignOrg {
			ctx.Org.Organization, err = organization.GetOrgByName(ctx, ctx.PathParam("org"))
			if err != nil {
				if organization.IsErrOrgNotExist(err) {
					redirectUserID, err := user_model.LookupUserRedirect(ctx, ctx.PathParam("org"))
					if err == nil {
						context.RedirectToUser(ctx.Base, ctx.Doer, ctx.PathParam("org"), redirectUserID)
					} else if user_model.IsErrUserRedirectNotExist(err) {
						ctx.APIErrorNotFound()
					} else {
						ctx.APIErrorInternal(err)
					}
				} else {
					ctx.APIErrorInternal(err)
				}
				return
			}
			ctx.ContextUser = ctx.Org.Organization.AsUser()
		}

		if assignTeam {
			ctx.Org.Team, err = organization.GetTeamByID(ctx, ctx.PathParamInt64("teamid"))
			if err != nil {
				if organization.IsErrTeamNotExist(err) {
					ctx.APIErrorNotFound()
				} else {
					ctx.APIErrorInternal(err)
				}
				return
			}
			if ctx.Org.Organization == nil {
				ctx.Org.Organization, err = organization.GetOrgByID(ctx, ctx.Org.Team.OrgID)
				if err != nil {
					if organization.IsErrOrgNotExist(err) {
						ctx.APIErrorNotFound()
					} else {
						ctx.APIErrorInternal(err)
					}
					return
				}
			}
		}

		if ctx.Org.Organization != nil && !user_model.DoerTokenAllowsOwner(ctx.Doer, ctx.Org.Organization.AsUser()) {
			ctx.APIErrorNotFound()
		}
	}
}

func mustEnableIssues(ctx *context.APIContext) {
	if !ctx.Repo.Permission.CanRead(unit.TypeIssues) {
		if log.IsTrace() {
			if ctx.IsSigned {
				log.Trace("Permission Denied: User %-v cannot read %-v in Repo %-v\n"+
					"User in Repo has Permissions: %-+v",
					ctx.Doer,
					unit.TypeIssues,
					ctx.Repo.Repository,
					ctx.Repo.Permission)
			} else {
				log.Trace("Permission Denied: Anonymous user cannot read %-v in Repo %-v\n"+
					"Anonymous user in Repo has Permissions: %-+v",
					unit.TypeIssues,
					ctx.Repo.Repository,
					ctx.Repo.Permission)
			}
		}
		ctx.APIErrorNotFound()
		return
	}
}

func mustAllowPulls(ctx *context.APIContext) {
	if !(ctx.Repo.Repository.CanEnablePulls() && ctx.Repo.Permission.CanRead(unit.TypePullRequests)) {
		if ctx.Repo.Repository.CanEnablePulls() && log.IsTrace() {
			if ctx.IsSigned {
				log.Trace("Permission Denied: User %-v cannot read %-v in Repo %-v\n"+
					"User in Repo has Permissions: %-+v",
					ctx.Doer,
					unit.TypePullRequests,
					ctx.Repo.Repository,
					ctx.Repo.Permission)
			} else {
				log.Trace("Permission Denied: Anonymous user cannot read %-v in Repo %-v\n"+
					"Anonymous user in Repo has Permissions: %-+v",
					unit.TypePullRequests,
					ctx.Repo.Repository,
					ctx.Repo.Permission)
			}
		}
		ctx.APIErrorNotFound()
		return
	}
}

func mustEnableIssuesOrPulls(ctx *context.APIContext) {
	if !ctx.Repo.Permission.CanRead(unit.TypeIssues) &&
		!(ctx.Repo.Repository.CanEnablePulls() && ctx.Repo.Permission.CanRead(unit.TypePullRequests)) {
		if ctx.Repo.Repository.CanEnablePulls() && log.IsTrace() {
			if ctx.IsSigned {
				log.Trace("Permission Denied: User %-v cannot read %-v and %-v in Repo %-v\n"+
					"User in Repo has Permissions: %-+v",
					ctx.Doer,
					unit.TypeIssues,
					unit.TypePullRequests,
					ctx.Repo.Repository,
					ctx.Repo.Permission)
			} else {
				log.Trace("Permission Denied: Anonymous user cannot read %-v and %-v in Repo %-v\n"+
					"Anonymous user in Repo has Permissions: %-+v",
					unit.TypeIssues,
					unit.TypePullRequests,
					ctx.Repo.Repository,
					ctx.Repo.Permission)
			}
		}
		ctx.APIErrorNotFound()
		return
	}
}

func mustEnableUnit(unitTypes ...unit.Type) func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if !ctx.Repo.Permission.CanReadAny(unitTypes...) {
			ctx.APIErrorNotFound()
		}
	}
}

// reqProjectsUnitAccess mirrors the web's reqUnitAccess for the Projects unit. Org
// visibility is too permissive for reads, org ownership too strict for writes.
func reqProjectsUnitAccess(accessMode perm.AccessMode) func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		if ctx.IsUserSiteAdmin() {
			return
		}
		// individual visibility is handled by reqContextUserVisible
		if ctx.ContextUser.IsOrganization() &&
			organization.OrgFromUser(ctx.ContextUser).AnyRepoUnitPermission(ctx, ctx.Doer, unit.TypeProjects) < accessMode {
			ctx.APIErrorNotFound()
		}
	}
}

// addProjectRoutes registers a scope's project tree, "writeChecks" guard every mutation.
func addProjectRoutes(m *web.Router, writeChecks ...any) {
	m.Get("", shared.ListProjects)
	m.Group("/{id}", func() {
		m.Get("", shared.GetProject)
		m.Get("/columns", shared.ListProjectColumns)
		m.Group("/columns/{column_id}", func() {
			m.Get("", shared.GetProjectColumn)
			m.Get("/issues", shared.ListProjectColumnIssues)
		})
		m.Get("/workflows", shared.ListProjectWorkflows)
		m.Get("/workflows/{workflow_id}", shared.GetProjectWorkflow)
	})
	m.Group("", func() {
		m.Post("", bind(api.CreateProjectOption{}), shared.CreateProject)
		m.Group("/{id}", func() {
			m.Patch("", bind(api.EditProjectOption{}), shared.EditProject)
			m.Delete("", shared.DeleteProject)
			m.Post("/columns", bind(api.CreateProjectColumnOption{}), shared.CreateProjectColumn)
			m.Post("/columns/move", bind(api.MoveProjectColumnsOption{}), shared.MoveProjectColumns)
			m.Group("/columns/{column_id}", func() {
				m.Patch("", bind(api.EditProjectColumnOption{}), shared.EditProjectColumn)
				m.Delete("", shared.DeleteProjectColumn)
				m.Post("/default", shared.SetDefaultProjectColumn)
				m.Post("/issues/{issue_id}", shared.AddIssueToProjectColumn)
				m.Delete("/issues/{issue_id}", shared.RemoveIssueFromProjectColumn)
			})
			m.Post("/issues/{issue_id}/move", bind(api.MoveProjectIssueOption{}), shared.MoveProjectIssue)
			m.Post("/workflows", bind(api.CreateProjectWorkflowOption{}), shared.CreateProjectWorkflow)
			m.Group("/workflows/{workflow_id}", func() {
				m.Patch("", bind(api.EditProjectWorkflowOption{}), shared.EditProjectWorkflow)
				m.Delete("", shared.DeleteProjectWorkflow)
			})
		})
	}, writeChecks...)
}

// mustEnableRepoProjects mirrors repo.MustEnableRepoProjects: the Projects unit can be
// readable while repo-level boards are disallowed, and the web UI then hides them entirely.
func mustEnableRepoProjects(ctx *context.APIContext) {
	projectsUnit := ctx.Repo.Repository.MustGetUnit(ctx, unit.TypeProjects)
	if !projectsUnit.ProjectsConfig().IsProjectsAllowed(repo_model.ProjectsModeRepo) {
		ctx.APIErrorNotFound()
	}
}

// FIXME: for consistency, maybe most mustNotBeArchived checks should be replaced with mustEnableEditor
func mustNotBeArchived(ctx *context.APIContext) {
	switch ctx.Req.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return
	}
	if ctx.Repo.Repository.IsArchived {
		ctx.APIError(http.StatusLocked, "repo is archived")
		return
	}
}

func mustEnableEditor(ctx *context.APIContext) {
	if !ctx.Repo.Repository.CanContentChange() {
		ctx.APIError(http.StatusLocked, "repo is not allowed to edit")
		return
	}
}

func mustEnableAttachments(ctx *context.APIContext) {
	if !setting.Attachment.Enabled {
		ctx.APIErrorNotFound()
		return
	}
}

// bind binding an obj to a func(ctx *context.APIContext)
func bind[T any](tmpl T) any {
	return func(ctx *context.APIContext) {
		form, errs := middleware.BindFormAny(ctx.Req, validation.Binder(), tmpl)
		if len(errs) > 0 {
			ctx.APIError(http.StatusUnprocessableEntity, fmt.Sprintf("%s: %s", errs[0].FieldNames, errs[0].Error()))
			return
		}
		web.SetForm(ctx, form)
	}
}

func buildAuthGroup() *auth.Group {
	group := auth.NewGroup(
		&auth.OAuth2{},
		&auth.HTTPSign{},
		&auth.Basic{}, // FIXME: this should be removed once we don't allow basic auth in API
	)
	if setting.Service.EnableReverseProxyAuthAPI {
		group.Add(&auth.ReverseProxy{}) // TODO: does it still make sense to support reverse proxy auth in API?
	}
	// others: API doesn't support SSPI auth because the caller should use token
	return group
}

func apiAuth(authMethod auth.Method) func(*context.APIContext) {
	return func(ctx *context.APIContext) {
		ar, err := common.AuthShared(ctx.Base, nil, authMethod)
		if err != nil {
			msg, ok := auth.ErrAsUserAuthMessage(err)
			msg = util.Iif(ok, msg, "invalid username, password or token")
			ctx.APIError(http.StatusUnauthorized, msg)
			return
		}
		ctx.Doer = ar.Doer
		ctx.IsSigned = ar.Doer != nil
		ctx.IsBasicAuth = ar.IsBasicAuth
	}
}

// verifyAuthWithOptionsAPI checks authentication according to options
func verifyAuthWithOptionsAPI(options *common.VerifyOptions) func(ctx *context.APIContext) {
	return func(ctx *context.APIContext) {
		// Check prohibit login users.
		if ctx.IsSigned {
			check := common.CheckSignedInUser(ctx.Doer, nil)
			if check.NeedActivateAccount {
				ctx.JSON(http.StatusForbidden, map[string]string{"message": "This account is not activated."})
				return
			} else if check.LoginIsProhibited {
				log.Info("Failed authentication attempt for %s from %s (prohibited)", ctx.Doer.Name, ctx.RemoteAddr())
				ctx.JSON(http.StatusForbidden, map[string]string{"message": "This account is prohibited from signing in, please contact your site administrator."})
				return
			} else if check.NeedChangePassword {
				msg := "You must change your password. Change it at: " + httplib.MakeAbsoluteURL(ctx, setting.AppSubURL+"/user/settings/change_password")
				ctx.JSON(http.StatusForbidden, map[string]string{"message": msg})
				return
			}
		}

		// Redirect to dashboard if user tries to visit any non-login page.
		if options.SignOutRequired && ctx.IsSigned && ctx.Req.URL.RequestURI() != "/" {
			ctx.Redirect(setting.AppSubURL + "/")
			return
		}

		if options.SignInRequired && !ctx.IsSigned {
			// Restrict API calls with error message.
			ctx.JSON(http.StatusForbidden, map[string]string{
				"message": "Only signed in user is allowed to call APIs.",
			})
			return
		}

		if options.AdminRequired {
			if !ctx.Doer.IsAdmin {
				ctx.JSON(http.StatusForbidden, map[string]string{
					"message": "You have no permission to request for this.",
				})
				return
			}
		}
	}
}

func reqContextUserVisible(ctx *context.APIContext) {
	if !context.IsProfileVisibleToDoer(ctx, ctx.ContextUser, ctx.Doer) {
		ctx.APIErrorAuto(util.NewNotExistErrorf("user not found")) // the same response as for a user that doesn't exist
	}
}

// followedOrVisibleUser lets the doer still check and unfollow a followed user who became hidden
func followedOrVisibleUser(ctx *context.APIContext) {
	if !user_model.IsFollowing(ctx, ctx.Doer.ID, ctx.ContextUser.ID) {
		reqContextUserVisible(ctx)
	}
}

// Routes registers all v1 APIs routes to web application.
func Routes() *web.Router {
	m := web.NewRouter()

	// redirect HEAD requests to GET if no HEAD handler is defined (RFC 9110 §9.3.2)
	m.BeforeRouting(chi_middleware.GetHead)

	if setting.CORSConfig.Enabled {
		m.BeforeRouting(cors.Handler(cors.Options{
			AllowedOrigins:   setting.CORSConfig.AllowDomain,
			AllowedMethods:   setting.CORSConfig.Methods,
			AllowCredentials: setting.CORSConfig.AllowCredentials,
			AllowedHeaders:   append([]string{"Authorization", "X-Gitea-OTP"}, setting.CORSConfig.Headers...),
			MaxAge:           int(setting.CORSConfig.MaxAge.Seconds()),
		}))
	}

	m.AfterRouting(context.APIContexter())
	m.AfterRouting(common.AuditOrigin(audit_model.OriginAPI))
	// Get user from session if logged in.
	m.AfterRouting(apiAuth(buildAuthGroup()))

	m.AfterRouting(verifyAuthWithOptionsAPI(&common.VerifyOptions{
		SignInRequired: setting.Service.RequireSignInViewStrict,
	}))

	addRunnerGroupRoutes := func() {
		m.Combo("").Get(shared.ListRunnerGroups).
			Post(bind(api.CreateActionRunnerGroupOption{}), shared.CreateRunnerGroup)
		m.Combo("/{runner_group_id}").Get(shared.GetRunnerGroup).
			Patch(bind(api.EditActionRunnerGroupOption{}), shared.EditRunnerGroup).
			Delete(shared.DeleteRunnerGroup)
		m.Combo("/{runner_group_id}/repositories").Get(shared.ListRunnerGroupRepositories).
			Put(bind(api.SetActionRunnerGroupRepositoriesOption{}), shared.SetRunnerGroupRepositories)
		m.Combo("/{runner_group_id}/repositories/{repository_id}").Put(shared.AddRunnerGroupRepository).
			Delete(shared.RemoveRunnerGroupRepository)
		m.Combo("/{runner_group_id}/runners").Get(shared.ListRunnerGroupRunners).
			Put(bind(api.SetActionRunnerGroupRunnersOption{}), shared.SetRunnerGroupRunners)
		m.Combo("/{runner_group_id}/runners/{runner_id}").Put(shared.AddRunnerGroupRunner).
			Delete(shared.RemoveRunnerGroupRunner)
		m.Post("/{runner_group_id}/registration-token", shared.CreateRunnerGroupRegistrationToken)
	}

	addActionsRoutes := func(
		m *web.Router,
		reqReaderCheck func(ctx *context.APIContext),
		reqManagerCheck func(ctx *context.APIContext),
		act shared.ActionsAPI,
	) {
		m.Group("/actions", func() {
			m.Group("/secrets", func() {
				m.Get("", act.ListActionsSecrets)
				m.Combo("/{secretname}").
					Put(bind(api.CreateOrUpdateSecretOption{}), act.CreateOrUpdateSecret).
					Delete(act.DeleteSecret)
			}, reqManagerCheck)

			m.Group("/variables", func() {
				m.Get("", act.ListVariables)
				m.Combo("/{variablename}").
					Get(act.GetVariable).
					Delete(act.DeleteVariable).
					Post(bind(api.CreateVariableOption{}), act.CreateVariable).
					Put(bind(api.UpdateVariableOption{}), act.UpdateVariable)
			}, reqManagerCheck)

			m.Group("/runners", func() {
				m.Get("", act.ListRunners)
				m.Post("/registration-token", act.CreateRegistrationToken)
				m.Get("/{runner_id}", act.GetRunner)
				m.Delete("/{runner_id}", act.DeleteRunner)
				m.Patch("/{runner_id}", bind(api.EditActionRunnerOption{}), act.UpdateRunner)
			}, reqManagerCheck)

			m.Get("/runs", reqReaderCheck, act.ListWorkflowRuns)
			m.Get("/jobs", reqReaderCheck, act.ListWorkflowJobs)
		}, reqToken())
	}

	m.Group("", func() {
		// Miscellaneous (no scope required)
		if setting.API.EnableSwagger {
			m.Get("/swagger", func(ctx *context.APIContext) {
				ctx.Redirect(setting.AppSubURL + "/api/swagger")
			})
		}

		// Misc (public accessible)
		m.Group("", func() {
			m.Get("/version", misc.Version)
			m.Get("/signing-key.gpg", misc.SigningKeyGPG)
			m.Get("/signing-key.pub", misc.SigningKeySSH)
			m.Post("/markup", reqToken(), bind(api.MarkupOption{}), misc.Markup)
			m.Post("/markdown", reqToken(), bind(api.MarkdownOption{}), misc.Markdown)
			m.Post("/markdown/raw", reqToken(), misc.MarkdownRaw)
			m.Get("/gitignore/templates", misc.ListGitignoresTemplates)
			m.Get("/gitignore/templates/{name}", misc.GetGitignoreTemplateInfo)
			m.Get("/licenses", misc.ListLicenseTemplates)
			m.Get("/licenses/{name}", misc.GetLicenseTemplateInfo)
			m.Get("/label/templates", misc.ListLabelTemplates)
			m.Get("/label/templates/{name}", misc.GetLabelTemplate)

			m.Group("/settings", func() {
				m.Get("/ui", settings.GetGeneralUISettings)
				m.Get("/api", settings.GetGeneralAPISettings)
				m.Get("/attachment", settings.GetGeneralAttachmentSettings)
				m.Get("/repository", settings.GetGeneralRepoSettings)
			})
		})

		// Token introspection and deletion endpoint
		m.Combo("/token").
			Get(reqToken(), token.GetCurrentToken).
			Delete(reqToken(), token.DeleteCurrentToken)

		// Notifications (requires 'notifications' scope)
		// The notifications API is not available for public-only tokens because a user's notifications mix
		// public and private repository events in the same mailbox.
		m.Group("/notifications", func() {
			m.Combo("").
				Get(reqToken(), notify.ListNotifications).
				Put(reqToken(), notify.ReadNotifications)
			m.Get("/new", reqToken(), notify.NewAvailable)
			m.Combo("/threads/{id}").
				Get(reqToken(), notify.GetThread).
				Patch(reqToken(), notify.ReadThread)
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryNotification), rejectPublicOnly())

		// Users (requires user scope)
		m.Group("/users", func() {
			m.Get("/search", reqExploreSignIn(), reqUsersExploreEnabled(), user.Search)
			// not in the group below: collaborators can list the repositories of a hidden owner
			m.Get("/{username}/repos", tokenRequiresScopes(auth_model.AccessTokenScopeCategoryRepository), reqExploreSignIn(), context.UserAssignmentAPI(), user.ListUserRepos)

			m.Group("/{username}", func() {
				m.Get("", reqExploreSignIn(), user.GetInfo)

				if setting.Service.EnableUserHeatmap {
					m.Get("/heatmap", user.GetUserHeatmapData)
				}

				m.Get("/projects", tokenRequiresScopes(auth_model.AccessTokenScopeCategoryIssue), reqExploreSignIn(),
					reqProjectsUnitAccess(perm.AccessModeRead), shared.ListProjects)
				m.Group("/tokens", func() {
					m.Combo("").Get(user.ListAccessTokens).
						Post(bind(api.CreateAccessTokenOption{}), reqToken(), user.CreateAccessToken)
					m.Combo("/{id}").Delete(reqToken(), user.DeleteAccessToken)
				}, reqSelfOrAdmin(), reqBasicOrRevProxyAuth())

				m.Get("/activities/feeds", user.ListUserActivityFeeds)
			}, context.UserAssignmentAPI(), reqContextUserVisible)
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryUser))

		// Users (requires user scope)
		m.Group("/users", func() {
			m.Group("/{username}", func() {
				m.Get("/keys", user.ListPublicKeys)
				m.Get("/gpg_keys", user.ListGPGKeys)

				m.Get("/followers", user.ListFollowers)
				m.Group("/following", func() {
					m.Get("", user.ListFollowing)
					m.Get("/{target}", user.CheckFollowing)
				})

				m.Get("/starred", reqStarsEnabled(), user.GetStarredRepos)

				m.Get("/subscriptions", user.GetWatchedRepos)
			}, context.UserAssignmentAPI(), reqContextUserVisible)
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryUser), reqToken())

		// Users (requires user scope)
		contextRealDoerUser := authenticatedUserAsContextUser(false)
		contextRealOrSystemUser := authenticatedUserAsContextUser(true)
		m.Get("/user", tokenRequiresScopes(auth_model.AccessTokenScopeCategoryUser), reqToken(), contextRealOrSystemUser, user.GetAuthenticatedUser)
		m.Group("/user", func() {
			m.Get("/orgs", reqToken(), tokenRequiresScopes(auth_model.AccessTokenScopeCategoryOrganization), org.ListMyOrgs)
			m.Group("/settings", func() {
				m.Get("", user.GetUserSettings)
				m.Patch("", bind(api.UserSettingsOptions{}), user.UpdateUserSettings)
			}, rejectPublicOnly())
			m.Group("/projects", func() {
				addProjectRoutes(m, reqToken())
			}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryIssue))
			// Email addresses are always private account data.
			m.Combo("/emails", rejectPublicOnly()).
				Get(user.ListEmails).
				Post(bind(api.CreateEmailOption{}), user.AddEmail).
				Delete(bind(api.DeleteEmailOption{}), user.DeleteEmail)

			// manage user-level actions features
			m.Group("/actions", func() {
				m.Group("/secrets", func() {
					m.Combo("/{secretname}").
						Put(bind(api.CreateOrUpdateSecretOption{}), user.CreateOrUpdateSecret).
						Delete(user.DeleteSecret)
				})

				m.Group("/variables", func() {
					m.Get("", user.ListVariables)
					m.Combo("/{variablename}").
						Get(user.GetVariable).
						Delete(user.DeleteVariable).
						Post(bind(api.CreateVariableOption{}), user.CreateVariable).
						Put(bind(api.UpdateVariableOption{}), user.UpdateVariable)
				})

				m.Group("/runners", func() {
					m.Get("", reqToken(), user.ListRunners)
					m.Post("/registration-token", reqToken(), user.CreateRegistrationToken)
					m.Get("/{runner_id}", reqToken(), user.GetRunner)
					m.Delete("/{runner_id}", reqToken(), user.DeleteRunner)
					m.Patch("/{runner_id}", reqToken(), bind(api.EditActionRunnerOption{}), user.UpdateRunner)
				})

				m.Group("/scoped-workflows/sources", func() {
					m.Get("", user.ListScopedWorkflowSources)
					m.Combo("/{repo}").Put(user.AddScopedWorkflowSource).Delete(user.RemoveScopedWorkflowSource)
				})

				m.Get("/runs", reqToken(), user.ListWorkflowRuns)
				m.Get("/jobs", reqToken(), user.ListWorkflowJobs)
			}, rejectPublicOnly())

			m.Get("/followers", user.ListMyFollowers)
			m.Group("/following", func() {
				m.Get("", user.ListMyFollowing)
				m.Group("/{username}", func() {
					m.Get("", followedOrVisibleUser, user.CheckMyFollowing)
					m.Put("", reqContextUserVisible, user.Follow)
					m.Delete("", followedOrVisibleUser, user.Unfollow)
				}, context.UserAssignmentAPI())
			})

			// (admin:public_key scope)
			m.Group("/keys", func() {
				m.Combo("").Get(user.ListMyPublicKeys).
					Post(bind(api.CreateKeyOption{}), user.CreatePublicKey)
				m.Combo("/{id}").Get(user.GetPublicKey).
					Delete(user.DeletePublicKey)
			}, rejectPublicOnly())

			// (admin:application scope)
			m.Group("/applications", func() {
				m.Combo("/oauth2").
					Get(user.ListOauth2Applications).
					Post(bind(api.CreateOAuth2ApplicationOptions{}), user.CreateOauth2Application)
				m.Combo("/oauth2/{id}").
					Delete(user.DeleteOauth2Application).
					Patch(bind(api.CreateOAuth2ApplicationOptions{}), user.UpdateOauth2Application).
					Get(user.GetOauth2Application)
			}, rejectPublicOnly())

			// (admin:gpg_key scope)
			m.Group("/gpg_keys", func() {
				m.Combo("").Get(user.ListMyGPGKeys).
					Post(bind(api.CreateGPGKeyOption{}), user.CreateGPGKey)
				m.Combo("/{id}").Get(user.GetGPGKey).
					Delete(user.DeleteGPGKey)
			}, rejectPublicOnly())
			m.Get("/gpg_key_token", rejectPublicOnly(), user.GetVerificationToken)
			m.Post("/gpg_key_verify", rejectPublicOnly(), bind(api.VerifyGPGKeyOption{}), user.VerifyUserGPGKey)

			// (repo scope)
			m.Combo("/repos", tokenRequiresScopes(auth_model.AccessTokenScopeCategoryRepository)).Get(user.ListMyRepos).
				Post(rejectPublicOnly(), bind(api.CreateRepoOption{}), repo.Create)

			// (repo scope)
			m.Group("/starred", func() {
				m.Get("", user.GetMyStarredRepos)
				m.Group("/{username}/{reponame}", func() {
					m.Get("", user.IsStarring)
					m.Put("", user.Star)
					m.Delete("", user.Unstar)
				}, repoAssignment())
			}, reqStarsEnabled(), tokenRequiresScopes(auth_model.AccessTokenScopeCategoryRepository))
			m.Get("/times", rejectPublicOnly(), repo.ListMyTrackedTimes)
			m.Get("/stopwatches", rejectPublicOnly(), repo.GetStopwatches)
			m.Get("/subscriptions", user.GetMyWatchedRepos)
			m.Get("/teams", rejectPublicOnly(), org.ListUserTeams)
			m.Group("/hooks", func() {
				m.Combo("").Get(user.ListHooks).
					Post(bind(api.CreateHookOption{}), user.CreateHook)
				m.Group("/{id}", func() {
					m.Combo("").Get(user.GetHook).
						Patch(bind(api.EditHookOption{}), user.EditHook).
						Delete(user.DeleteHook)
					m.Group("/deliveries", func() {
						m.Get("", user.ListDeliveries)
						m.Get("/{uuid}", user.GetDelivery)
					})
				})
			}, reqWebhooksEnabled(), rejectPublicOnly())

			m.Group("/avatar", func() {
				m.Post("", bind(api.UpdateUserAvatarOption{}), user.UpdateAvatar)
				m.Delete("", user.DeleteAvatar)
			}, rejectPublicOnly())

			m.Group("/blocks", func() {
				m.Get("", user.ListBlocks)
				m.Group("/{username}", func() {
					m.Get("", user.CheckUserBlock)
					m.Put("", user.BlockUser)
					m.Delete("", user.UnblockUser)
				}, context.UserAssignmentAPI())
			}, rejectPublicOnly())

			m.Group("/managed-ssh-key", func() {
				m.Get("", shared.GetManagedSSHKey)
				m.Post("/regenerate", shared.RegenerateManagedSSHKey)
			}, rejectPublicOnly())
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryUser), reqToken(), contextRealDoerUser)

		// Repositories (requires repo scope, org scope)
		m.Post("/org/{org}/repos",
			// FIXME: we need org in context
			tokenRequiresScopes(auth_model.AccessTokenScopeCategoryOrganization, auth_model.AccessTokenScopeCategoryRepository),
			reqToken(),
			rejectPublicOnly(),
			bind(api.CreateRepoOption{}),
			repo.CreateOrgRepoDeprecated)

		// requires repo scope
		// FIXME: Don't expose repository id outside of the system
		m.Combo("/repositories/{id}", reqToken(), tokenRequiresScopes(auth_model.AccessTokenScopeCategoryRepository)).Get(repo.GetByID)

		// Repos (requires repo scope)
		m.Group("/repos", func() {
			m.Get("/search", repo.Search)

			// (repo scope)
			m.Post("/migrate", reqToken(), rejectPublicOnly(), bind(api.MigrateRepoOptions{}), repo.Migrate)

			m.Group("/{username}/{reponame}", func() {
				m.Get("/compare/*", reqRepoReader(unit.TypeCode), repo.CompareDiff)

				m.Combo("").Get(reqAnyRepoReader(), repo.Get).
					Delete(reqToken(), reqRepoDangerZone(), repo.Delete).
					Patch(reqToken(), reqAdmin(), bind(api.EditRepoOption{}), repo.Edit)
				m.Post("/generate", reqToken(), rejectPublicOnly(), reqRepoReader(unit.TypeCode), bind(api.GenerateRepoOption{}), repo.Generate)
				m.Group("/transfer", func() {
					m.Post("", reqRepoDangerZone(), bind(api.TransferRepoOption{}), repo.Transfer)
					m.Post("/accept", repo.AcceptTransfer)
					m.Post("/reject", repo.RejectTransfer)
				}, reqToken(), rejectPublicOnly())

				// Adds the routes for secrets/variables and runner management
				addActionsRoutes(m, reqRepoReader(unit.TypeActions), reqRepoAdmin(), repo.NewAction())

				m.Group("/actions/workflows", func() {
					m.Get("", repo.ActionsListRepositoryWorkflows)
					m.Get("/{workflow_id}", repo.ActionsGetWorkflow)
					m.Get("/{workflow_id}/runs", repo.ActionsListWorkflowRuns)
					m.Put("/{workflow_id}/disable", reqRepoWriter(unit.TypeActions), repo.ActionsDisableWorkflow)
					m.Put("/{workflow_id}/enable", reqRepoWriter(unit.TypeActions), repo.ActionsEnableWorkflow)
					m.Post("/{workflow_id}/dispatches", reqRepoWriter(unit.TypeActions), bind(api.CreateActionWorkflowDispatch{}), repo.ActionsDispatchWorkflow)
				}, context.ReferencesGitRepo(), reqToken(), reqRepoReader(unit.TypeActions))

				m.Group("/actions/jobs", func() {
					m.Get("/{job_id}", repo.GetWorkflowJob)
					m.Get("/{job_id}/logs", repo.DownloadActionsRunJobLogs)
				}, reqToken(), reqRepoReader(unit.TypeActions))

				m.Group("/hooks/git", func() {
					m.Combo("").Get(repo.ListGitHooks)
					m.Group("/{id}", func() {
						m.Combo("").Get(repo.GetGitHook).
							Patch(bind(api.EditGitHookOption{}), repo.EditGitHook).
							Delete(repo.DeleteGitHook)
					})
				}, reqToken(), reqAdmin(), reqGitHook(), context.ReferencesGitRepo(true))
				m.Group("/hooks", func() {
					m.Combo("").Get(repo.ListHooks).
						Post(bind(api.CreateHookOption{}), repo.CreateHook)
					m.Group("/{id}", func() {
						m.Combo("").Get(repo.GetHook).
							Patch(bind(api.EditHookOption{}), repo.EditHook).
							Delete(repo.DeleteHook)
						m.Post("/tests", context.ReferencesGitRepo(), context.RepoRefForAPI, repo.TestHook)
						m.Group("/deliveries", func() {
							m.Get("", repo.ListDeliveries)
							m.Get("/{uuid}", repo.GetDelivery)
						})
					})
				}, reqToken(), reqAdmin(), reqWebhooksEnabled())
				m.Group("/collaborators", func() {
					m.Get("", reqAnyRepoReader(), repo.ListCollaborators)
					m.Group("/{collaborator}", func() {
						m.Combo("").Get(reqAnyRepoReader(), repo.IsCollaborator).
							Put(reqAdmin(), bind(api.AddCollaboratorOption{}), repo.AddOrUpdateCollaborator).
							Delete(reqAdmin(), repo.DeleteCollaborator)
						m.Get("/permission", repo.GetRepoPermissions)
					})
				}, reqToken())
				m.Get("/assignees", reqToken(), reqAnyRepoReader(), repo.GetAssignees)
				m.Get("/assignees/{assignee}", reqToken(), reqAnyRepoReader(), repo.CheckRepoIssueAssignee)
				m.Get("/reviewers", reqToken(), reqAnyRepoReader(), repo.GetReviewers)
				m.Group("/teams", func() {
					m.Get("", reqAnyRepoReader(), repo.ListTeams)
					m.Combo("/{team}").Get(reqAnyRepoReader(), repo.IsTeam).
						Put(reqAdmin(), repo.AddTeam).
						Delete(reqAdmin(), repo.DeleteTeam)
				}, reqToken())
				m.Get("/raw/*", context.ReferencesGitRepo(), context.RepoRefForAPI, reqRepoReader(unit.TypeCode), repo.GetRawFile)
				m.Get("/code/search", reqRepoReader(unit.TypeCode), context.ReferencesGitRepo(true), repo.SearchRepoCode)
				m.Get("/media/*", context.ReferencesGitRepo(), context.RepoRefForAPI, reqRepoReader(unit.TypeCode), repo.GetRawFileOrLFS)
				m.Methods("HEAD,GET", "/archive/*", reqRepoReader(unit.TypeCode), context.ReferencesGitRepo(true), repo.GetArchive)
				m.Combo("/forks").Get(repo.ListForks).
					Post(reqToken(), reqRepoReader(unit.TypeCode), bind(api.CreateForkOption{}), repo.CreateFork)
				m.Post("/merge-upstream", reqToken(), mustNotBeArchived, reqRepoWriter(unit.TypeCode), bind(api.MergeUpstreamRequest{}), repo.MergeUpstream)
				m.Group("/branches", func() {
					m.Get("", repo.ListBranches)
					m.Get("/*", repo.GetBranch)
					m.Delete("/*", reqToken(), reqRepoWriter(unit.TypeCode), mustNotBeArchived, repo.DeleteBranch)
					m.Post("", reqToken(), reqRepoWriter(unit.TypeCode), mustNotBeArchived, bind(api.CreateBranchRepoOption{}), repo.CreateBranch)
					m.Put("/*", reqToken(), reqRepoWriter(unit.TypeCode), mustNotBeArchived, bind(api.UpdateBranchRepoOption{}), repo.UpdateBranch)
					m.Patch("/*", reqToken(), reqRepoWriter(unit.TypeCode), mustNotBeArchived, bind(api.RenameBranchRepoOption{}), repo.RenameBranch)
				}, context.ReferencesGitRepo(), reqRepoReader(unit.TypeCode))
				m.Group("/branch_protections", func() {
					m.Get("", repo.ListBranchProtections)
					m.Post("", bind(api.CreateBranchProtectionOption{}), mustNotBeArchived, repo.CreateBranchProtection)
					m.Group("/*", func() {
						m.Get("", repo.GetBranchProtection)
						m.Patch("", bind(api.EditBranchProtectionOption{}), mustNotBeArchived, repo.EditBranchProtection)
						m.Delete("", mustNotBeArchived, repo.DeleteBranchProtection)
					})
					m.Post("/priority", bind(api.UpdateBranchProtectionPriories{}), mustNotBeArchived, repo.UpdateBranchProtectionPriories)
				}, reqToken(), reqAdmin())
				m.Group("/tags", func() {
					m.Get("", repo.ListTags)
					m.Get("/*", repo.GetTag)
					m.Post("", reqToken(), reqRepoWriter(unit.TypeCode), mustNotBeArchived, bind(api.CreateTagOption{}), repo.CreateTag)
					m.Delete("/*", reqToken(), reqRepoWriter(unit.TypeCode), mustNotBeArchived, repo.DeleteTag)
				}, reqRepoReader(unit.TypeCode), context.ReferencesGitRepo(true))
				m.Group("/tag_protections", func() {
					m.Combo("").Get(repo.ListTagProtection).
						Post(bind(api.CreateTagProtectionOption{}), mustNotBeArchived, repo.CreateTagProtection)
					m.Group("/{id}", func() {
						m.Combo("").Get(repo.GetTagProtection).
							Patch(bind(api.EditTagProtectionOption{}), mustNotBeArchived, repo.EditTagProtection).
							Delete(repo.DeleteTagProtection)
					})
				}, reqToken(), reqAdmin())
				m.Group("/actions", func() {
					m.Get("/tasks", repo.ListActionTasks)
					m.Group("/runs", func() {
						m.Group("/{run}", func() {
							m.Get("", repo.GetWorkflowRun)
							m.Group("/attempts/{attempt}", func() {
								m.Get("", repo.GetWorkflowRunAttempt)
								m.Get("/jobs", repo.ListWorkflowRunAttemptJobs)
							})
							m.Delete("", reqToken(), reqRepoWriter(unit.TypeActions), repo.DeleteActionRun)
							m.Post("/rerun", reqToken(), reqRepoWriter(unit.TypeActions), repo.RerunWorkflowRun)
							m.Post("/rerun-failed-jobs", reqToken(), reqRepoWriter(unit.TypeActions), repo.RerunFailedWorkflowRun)
							m.Post("/cancel", reqToken(), reqRepoWriter(unit.TypeActions), repo.CancelWorkflowRun)
							m.Post("/force-cancel", reqToken(), reqRepoWriter(unit.TypeActions), repo.ForceCancelWorkflowRun)
							m.Post("/approve", reqToken(), reqRepoWriter(unit.TypeActions), repo.ApproveWorkflowRun)
							m.Group("/jobs", func() {
								m.Get("", repo.ListWorkflowRunJobs)
								m.Post("/{job_id}/rerun", reqToken(), reqRepoWriter(unit.TypeActions), repo.RerunWorkflowJob)
							})
							m.Get("/logs", reqToken(), repo.GetWorkflowRunLogs)
							m.Get("/artifacts", repo.GetArtifactsOfRun)
						})
					})
					m.Get("/artifacts", repo.GetArtifacts)
					m.Group("/artifacts/{artifact_id}", func() {
						m.Get("", repo.GetArtifact)
						m.Delete("", reqRepoWriter(unit.TypeActions), repo.DeleteArtifact)
					})
					m.Get("/artifacts/{artifact_id}/zip", repo.DownloadArtifact)
				}, reqRepoReader(unit.TypeActions))
				m.Group("/keys", func() {
					m.Combo("").Get(repo.ListDeployKeys).
						Post(bind(api.CreateDeployKeyOption{}), repo.CreateDeployKey)
					m.Post("/tokens", bind(api.CreateDeployKeyTokenOption{}), repo.CreateDeployToken)
					m.Combo("/{id}").Get(repo.GetDeployKey).
						Delete(repo.DeleteDeployKey)
				}, reqToken(), reqAdmin())
				m.Group("/times", func() {
					m.Combo("").Get(repo.ListTrackedTimesByRepository)
					m.Combo("/{timetrackingusername}").Get(repo.ListTrackedTimesByUser)
				}, mustEnableIssues, reqToken())
				m.Group("/wiki", func() {
					m.Combo("/page/*").
						Get(repo.GetWikiPage).
						Patch(mustNotBeArchived, reqToken(), reqRepoWriter(unit.TypeWiki), bind(api.EditWikiPageOptions{}), repo.EditWikiPage).
						Delete(mustNotBeArchived, reqToken(), reqRepoWriter(unit.TypeWiki), repo.DeleteWikiPage)
					m.Get("/revisions/*", repo.ListPageRevisions)
					m.Post("/new", reqToken(), mustNotBeArchived, reqRepoWriter(unit.TypeWiki), bind(api.CreateWikiPageOptions{}), repo.NewWikiPage)
					m.Get("/pages", repo.ListWikiPages)
				}, mustEnableUnit(unit.TypeWiki))
				m.Post("/markup", reqToken(), bind(api.MarkupOption{}), misc.Markup)
				m.Post("/markdown", reqToken(), bind(api.MarkdownOption{}), misc.Markdown)
				m.Post("/markdown/raw", reqToken(), misc.MarkdownRaw)
				m.Get("/stargazers", reqStarsEnabled(), repo.ListStargazers)
				m.Get("/subscribers", repo.ListSubscribers)
				m.Group("/subscription", func() {
					m.Get("", user.IsWatching)
					m.Put("", user.Watch)
					m.Delete("", user.Unwatch)
				}, reqToken())
				m.Group("/releases", func() {
					m.Combo("").Get(repo.ListReleases).
						Post(reqToken(), reqRepoWriter(unit.TypeReleases), context.ReferencesGitRepo(), bind(api.CreateReleaseOption{}), repo.CreateRelease)
					m.Combo("/latest").Get(repo.GetLatestRelease)
					m.Group("/{id}", func() {
						m.Combo("").Get(repo.GetRelease).
							Patch(reqToken(), reqRepoWriter(unit.TypeReleases), context.ReferencesGitRepo(), bind(api.EditReleaseOption{}), repo.EditRelease).
							Delete(reqToken(), reqRepoWriter(unit.TypeReleases), repo.DeleteRelease)
						m.Group("/assets", func() {
							m.Combo("").Get(repo.ListReleaseAttachments).
								Post(reqToken(), reqRepoWriter(unit.TypeReleases), repo.CreateReleaseAttachment)
							m.Combo("/{attachment_id}").Get(repo.GetReleaseAttachment).
								Patch(reqToken(), reqRepoWriter(unit.TypeReleases), bind(api.EditAttachmentOptions{}), repo.EditReleaseAttachment).
								Delete(reqToken(), reqRepoWriter(unit.TypeReleases), repo.DeleteReleaseAttachment)
						})
					})
					m.Group("/tags", func() {
						m.Combo("/{tag}").
							Get(repo.GetReleaseByTag).
							Delete(reqToken(), reqRepoWriter(unit.TypeReleases), repo.DeleteReleaseByTag)
					})
				}, mustEnableUnit(unit.TypeReleases), mustNotBeArchived)
				m.Post("/mirror-sync", reqToken(), reqRepoWriter(unit.TypeCode), mustNotBeArchived, repo.MirrorSync)
				m.Post("/push_mirrors-sync", reqAdmin(), reqToken(), mustNotBeArchived, repo.PushMirrorSync)
				m.Group("/push_mirrors", func() {
					m.Combo("").Get(repo.ListPushMirrors).
						Post(mustNotBeArchived, bind(api.CreatePushMirrorOption{}), repo.AddPushMirror)
					m.Combo("/{name}").
						Delete(mustNotBeArchived, repo.DeletePushMirrorByRemoteName).
						Get(repo.GetPushMirrorByName)
				}, reqAdmin(), reqToken())

				m.Get("/editorconfig/{filename}", context.ReferencesGitRepo(), context.RepoRefForAPI, reqRepoReader(unit.TypeCode), repo.GetEditorconfig)
				m.Group("/pulls", func() {
					m.Combo("").Get(repo.ListPullRequests).
						Post(reqToken(), mustNotBeArchived, bind(api.CreatePullRequestOption{}), repo.CreatePullRequest)
					m.Get("/pinned", repo.ListPinnedPullRequests)
					m.Post("/comments/{id}/resolve", reqToken(), mustNotBeArchived, repo.ResolvePullReviewComment)
					m.Post("/comments/{id}/unresolve", reqToken(), mustNotBeArchived, repo.UnresolvePullReviewComment)
					m.Group("/{index}", func() {
						m.Combo("").Get(repo.GetPullRequest).
							Patch(reqToken(), bind(api.EditPullRequestOption{}), repo.EditPullRequest)
						m.Get(".{diffType:diff|patch}", repo.DownloadPullDiffOrPatch)
						m.Post("/update", reqToken(), repo.UpdatePullRequest)
						m.Get("/commits", repo.GetPullRequestCommits)
						m.Get("/files", repo.GetPullRequestFiles)
						m.Combo("/merge").Get(repo.IsPullRequestMerged).
							Post(reqToken(), mustNotBeArchived, bind(forms.MergePullRequestForm{}), repo.MergePullRequest).
							Delete(reqToken(), mustNotBeArchived, repo.CancelScheduledAutoMerge)
						m.Get("/merge-queue", repo.GetPullRequestMergeQueueEntry)
						m.Combo("/merge-queue", reqToken(), mustNotBeArchived).
							Post(bind(api.AddToMergeQueueOption{}), repo.AddPullRequestToMergeQueue).
							Delete(repo.RemovePullRequestFromMergeQueue)
						m.Group("/reviews", func() {
							m.Combo("").
								Get(repo.ListPullReviews).
								Post(reqToken(), bind(api.CreatePullReviewOptions{}), repo.CreatePullReview)
							m.Group("/{id}", func() {
								m.Combo("").
									Get(repo.GetPullReview).
									Delete(reqToken(), repo.DeletePullReview).
									Post(reqToken(), bind(api.SubmitPullReviewOptions{}), repo.SubmitPullReview).
									Put(mustNotBeArchived, reqToken(), bind(api.UpdatePullReviewOptions{}), repo.UpdatePullReview)
								m.Combo("/comments").
									Get(repo.GetPullReviewComments)
								m.Post("/dismissals", reqToken(), bind(api.DismissPullReviewOptions{}), repo.DismissPullReview)
								m.Post("/undismissals", reqToken(), repo.UnDismissPullReview)
							})
						})
						m.Combo("/requested_reviewers", reqToken()).
							Delete(bind(api.PullReviewRequestOptions{}), repo.DeleteReviewRequests).
							Post(bind(api.PullReviewRequestOptions{}), repo.CreateReviewRequests)
						m.Get("/comments", repo.ListPullReviewComments)
						m.Post("/comments/{id}/replies", reqToken(), mustNotBeArchived, bind(api.CreatePullReviewCommentReplyOptions{}), repo.CreatePullReviewCommentReply)
					})
					m.Get("/{base}/*", repo.GetPullRequestByBaseHead)
				}, mustAllowPulls, reqActionsJobWriter(unit.TypePullRequests), reqRepoReader(unit.TypeCode), context.ReferencesGitRepo())
				m.Combo("/merge-queue/*", mustAllowPulls, reqRepoReader(unit.TypeCode)).Get(repo.ListMergeQueue).
					Delete(reqToken(), reqRepoAdmin(), mustNotBeArchived, repo.ClearMergeQueue)
				m.Group("/commits", func() {
					m.Group("", func() {
						m.Get("", repo.GetAllCommits)
						m.Get("/{sha}", repo.GetSingleCommit) // GitHub-compatible endpoint
						m.Get("/{sha}.{diffType:diff|patch}", repo.DownloadCommitDiffOrPatch)
					}, context.ReferencesGitRepo(true))
					m.Get("/{sha}/pull", mustEnableUnit(unit.TypePullRequests), repo.GetCommitPullRequest)
				}, reqRepoReader(unit.TypeCode))
				m.Group("/git", func() {
					m.Group("/commits", func() {
						m.Get("/{sha}", repo.GetSingleCommit)
						m.Get("/{sha}.{diffType:diff|patch}", repo.DownloadCommitDiffOrPatch)
					})
					m.Get("/refs", repo.GetGitAllRefs)
					m.Get("/refs/*", repo.GetGitRefs)
					m.Get("/trees/{sha}", repo.GetTree)
					m.Get("/blobs/{sha}", repo.GetBlob)
					m.Get("/tags/{sha}", repo.GetAnnotatedTag)
					m.Get("/notes/{sha}", repo.GetNote)
				}, context.ReferencesGitRepo(true), reqRepoReader(unit.TypeCode))
				m.Group("/commits/{sha}", func() {
					m.Post("/cherry-pick", repo.CherryPick)
					m.Post("/revert", repo.RevertCommit)
				}, mustEnableEditor, reqToken(), bind(api.CherryPickOptions{}), repo.ReqChangeRepoFileOptionsAndCheck)
				m.Post("/diffpatch", mustEnableEditor, reqToken(), bind(api.ApplyDiffPatchFileOptions{}), repo.ReqChangeRepoFileOptionsAndCheck, repo.ApplyDiffPatch)
				m.Group("/contents", func() {
					m.Get("", repo.GetContentsList)
					m.Get("/*", repo.GetContents)
					m.Group("", func() {
						// "change file" operations, need permission to write to the target branch provided by the form
						m.Post("", bind(api.ChangeFilesOptions{}), repo.ReqChangeRepoFileOptionsAndCheck, repo.ChangeFiles)
						m.Group("/*", func() {
							m.Post("", bind(api.CreateFileOptions{}), repo.ReqChangeRepoFileOptionsAndCheck, repo.CreateFile)
							m.Put("", bind(api.UpdateFileOptions{}), repo.ReqChangeRepoFileOptionsAndCheck, repo.UpdateFile)
							m.Delete("", bind(api.DeleteFileOptions{}), repo.ReqChangeRepoFileOptionsAndCheck, repo.DeleteFile)
						})
					}, mustEnableEditor, reqToken())
				}, reqRepoReader(unit.TypeCode), context.ReferencesGitRepo())
				m.Group("/contents-ext", func() {
					m.Get("", repo.GetContentsExt)
					m.Get("/*", repo.GetContentsExt)
				}, reqRepoReader(unit.TypeCode), context.ReferencesGitRepo())
				m.Combo("/file-contents", reqRepoReader(unit.TypeCode), context.ReferencesGitRepo()).
					Get(repo.GetFileContentsGet).
					Post(bind(api.GetFilesOptions{}), repo.GetFileContentsPost) // the POST method requires "write" permission, so we also support "GET" method above
				m.Get("/signing-key.gpg", misc.SigningKeyGPG)
				m.Get("/signing-key.pub", misc.SigningKeySSH)
				m.Group("/topics", func() {
					m.Combo("").Get(repo.ListTopics).
						Put(reqToken(), reqAdmin(), mustNotBeArchived, bind(api.RepoTopicOptions{}), repo.UpdateTopics)
					m.Group("/{topic}", func() {
						m.Combo("").Put(reqToken(), mustNotBeArchived, repo.AddTopic).
							Delete(reqToken(), mustNotBeArchived, repo.DeleteTopic)
					}, reqAdmin())
				}, reqAnyRepoReader())
				m.Get("/issue_templates", reqRepoReader(unit.TypeCode), context.ReferencesGitRepo(), repo.GetIssueTemplates)
				m.Get("/issue_config", reqRepoReader(unit.TypeCode), context.ReferencesGitRepo(), repo.GetIssueConfig)
				m.Get("/issue_config/validate", reqRepoReader(unit.TypeCode), context.ReferencesGitRepo(), repo.ValidateIssueConfig)
				m.Get("/languages", reqRepoReader(unit.TypeCode), repo.GetLanguages)
				m.Get("/licenses", reqRepoReader(unit.TypeCode), repo.GetLicenses)
				m.Get("/activities/feeds", repo.ListRepoActivityFeeds)
				m.Get("/new_pin_allowed", repo.AreNewIssuePinsAllowed)
				m.Group("/avatar", func() {
					m.Post("", bind(api.UpdateRepoAvatarOption{}), repo.UpdateAvatar)
					m.Delete("", repo.DeleteAvatar)
				}, reqAdmin(), reqToken())

				m.Methods("HEAD,GET", "/{ball_type:tarball|zipball|bundle}/*", reqRepoReader(unit.TypeCode), context.ReferencesGitRepo(true), repo.DownloadArchive)
			}, repoAssignment())
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryRepository))

		m.Group("/repos/{username}/{reponame}", func() { // outside "/repos" so tokens need only the commitstatus scope
			middlewares := []any{
				tokenRequiresScopes(auth_model.AccessTokenScopeCategoryCommitStatus),
				repoAssignment(), reqRepoReader(unit.TypeCode),
			}
			// "/.../statuses/{sha}" only accepts commit ID
			m.Combo("/statuses/{sha}", middlewares...).
				Get(repo.GetCommitStatuses).
				Post(reqToken(), reqRepoWriter(unit.TypeCode), bind(api.CreateStatusOption{}), repo.NewCommitStatus)

			// Mis-configured reverse proxy might decode the `%2F` to slash ahead, so we need to support both formats (escaped, unescaped) here.
			// It also matches GitHub's behavior
			m.PathGroup("/commits/*", func(g *web.RouterPathGroup) {
				g.MatchPath("GET", "/<ref:*>/status", repo.GetCombinedCommitStatusByRef)
				g.MatchPath("GET", "/<ref:*>/statuses", repo.GetCommitStatusesByRef)
			}, middlewares...)
		})

		// Artifacts direct download endpoint authenticates via signed url
		// it is protected by the "sig" parameter (to help to access private repo), so no need to use other middlewares
		m.Get("/repos/{username}/{reponame}/actions/artifacts/{artifact_id}/zip/raw", repo.DownloadArtifactRaw)

		// Notifications (requires notifications scope)
		m.Group("/repos", func() {
			m.Group("/{username}/{reponame}", func() {
				m.Combo("/notifications", reqToken()).
					Get(notify.ListRepoNotifications).
					Put(notify.ReadRepoNotifications)
			}, repoAssignment())
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryNotification))

		// Issue (requires issue scope)
		m.Group("/repos", func() {
			m.Get("/issues/search", repo.SearchIssues)

			m.Group("/{username}/{reponame}", func() {
				m.Group("/issues", func() {
					m.Combo("").Get(repo.ListIssues).
						Post(reqToken(), bind(api.CreateIssueOption{}), reqRepoReader(unit.TypeIssues), repo.CreateIssue)
					m.Get("/pinned", reqRepoReader(unit.TypeIssues), repo.ListPinnedIssues)
					m.Group("/comments", func() {
						m.Get("", repo.ListRepoIssueComments)
						m.Group("/{id}", func() {
							m.Combo("").
								Get(repo.GetIssueComment).
								Patch(reqToken(), bind(api.EditIssueCommentOption{}), repo.EditIssueComment).
								Delete(reqToken(), repo.DeleteIssueComment)
							m.Combo("/reactions").
								Get(repo.GetIssueCommentReactions).
								Post(reqToken(), bind(api.EditReactionOption{}), repo.PostIssueCommentReaction).
								Delete(reqToken(), bind(api.EditReactionOption{}), repo.DeleteIssueCommentReaction)
							m.Group("/assets", func() {
								m.Combo("").
									Get(repo.ListIssueCommentAttachments).
									Post(reqToken(), repo.CreateIssueCommentAttachment)
								m.Combo("/{attachment_id}").
									Get(repo.GetIssueCommentAttachment).
									Patch(reqToken(), bind(api.EditAttachmentOptions{}), repo.EditIssueCommentAttachment).
									Delete(reqToken(), repo.DeleteIssueCommentAttachment)
							}, mustEnableAttachments)
						})
					})
					m.Group("/{index}", func() {
						m.Combo("").Get(repo.GetIssue).
							Patch(reqToken(), bind(api.EditIssueOption{}), repo.EditIssue).
							Delete(reqToken(), reqAdmin(), context.ReferencesGitRepo(), repo.DeleteIssue)
						m.Combo("/assignees").
							Post(reqToken(), bind(api.IssueAssigneesOption{}), repo.AddIssueAssignees).
							Delete(reqToken(), bind(api.IssueAssigneesOption{}), repo.DeleteIssueAssignees)
						m.Get("/assignees/{assignee}", repo.CheckIssueAssignee)
						m.Group("/comments", func() {
							m.Combo("").Get(repo.ListIssueComments).
								Post(reqToken(), bind(api.CreateIssueCommentOption{}), repo.CreateIssueComment)
							m.Combo("/{id}", reqToken()).Patch(bind(api.EditIssueCommentOption{}), repo.EditIssueCommentDeprecated).
								Delete(repo.DeleteIssueCommentDeprecated)
						})
						m.Get("/timeline", repo.ListIssueCommentsAndTimeline)
						m.Group("/labels", func() {
							m.Combo("").Get(repo.ListIssueLabels).
								Post(reqToken(), bind(api.IssueLabelsOption{}), repo.AddIssueLabels).
								Put(reqToken(), bind(api.IssueLabelsOption{}), repo.ReplaceIssueLabels).
								Delete(reqToken(), repo.ClearIssueLabels)
							m.Delete("/{id}", reqToken(), repo.DeleteIssueLabel)
						})
						m.Group("/times", func() {
							m.Combo("").
								Get(repo.ListTrackedTimes).
								Post(bind(api.AddTimeOption{}), repo.AddTime).
								Delete(repo.ResetIssueTime)
							m.Delete("/{id}", repo.DeleteTime)
						}, reqToken())
						m.Combo("/deadline").Post(reqToken(), bind(api.EditDeadlineOption{}), repo.UpdateIssueDeadline)
						m.Group("/stopwatch", func() {
							m.Post("/start", repo.StartIssueStopwatch)
							m.Post("/stop", repo.StopIssueStopwatch)
							m.Delete("/delete", repo.DeleteIssueStopwatch)
						}, reqToken())
						m.Group("/subscriptions", func() {
							m.Get("", repo.GetIssueSubscribers)
							m.Get("/check", reqToken(), repo.CheckIssueSubscription)
							m.Put("/{user}", reqToken(), repo.AddIssueSubscription)
							m.Delete("/{user}", reqToken(), repo.DelIssueSubscription)
						})
						m.Combo("/reactions").
							Get(repo.GetIssueReactions).
							Post(reqToken(), bind(api.EditReactionOption{}), repo.PostIssueReaction).
							Delete(reqToken(), bind(api.EditReactionOption{}), repo.DeleteIssueReaction)
						m.Group("/assets", func() {
							m.Combo("").
								Get(repo.ListIssueAttachments).
								Post(reqToken(), repo.CreateIssueAttachment)
							m.Combo("/{attachment_id}").
								Get(repo.GetIssueAttachment).
								Patch(reqToken(), bind(api.EditAttachmentOptions{}), repo.EditIssueAttachment).
								Delete(reqToken(), repo.DeleteIssueAttachment)
						}, mustEnableAttachments)
						m.Combo("/dependencies").
							Get(repo.GetIssueDependencies).
							Post(reqToken(), bind(api.IssueMeta{}), repo.CreateIssueDependency).
							Delete(reqToken(), bind(api.IssueMeta{}), repo.RemoveIssueDependency)
						m.Combo("/blocks").
							Get(repo.GetIssueBlocks).
							Post(reqToken(), bind(api.IssueMeta{}), repo.CreateIssueBlocking).
							Delete(reqToken(), bind(api.IssueMeta{}), repo.RemoveIssueBlocking)
						m.Group("/pin", func() {
							m.Combo("").
								Post(reqToken(), reqAdmin(), repo.PinIssue).
								Delete(reqToken(), reqAdmin(), repo.UnpinIssue)
							m.Patch("/{position}", reqToken(), reqAdmin(), repo.MoveIssuePin)
						})
						m.Group("/lock", func() {
							m.Combo("").
								Put(bind(api.LockIssueOption{}), repo.LockIssue).
								Delete(repo.UnlockIssue)
						}, reqToken(), reqAdmin())
					})
				}, mustEnableIssuesOrPulls, reqActionsJobWriter(unit.TypeIssues, unit.TypePullRequests))
				m.Group("/labels", func() {
					m.Combo("").Get(repo.ListLabels).
						Post(reqToken(), reqRepoWriter(unit.TypeIssues, unit.TypePullRequests), bind(api.CreateLabelOption{}), repo.CreateLabel)
					m.Combo("/{id}").Get(repo.GetLabel).
						Patch(reqToken(), reqRepoWriter(unit.TypeIssues, unit.TypePullRequests), bind(api.EditLabelOption{}), repo.EditLabel).
						Delete(reqToken(), reqRepoWriter(unit.TypeIssues, unit.TypePullRequests), repo.DeleteLabel)
				}, mustEnableUnit(unit.TypeIssues, unit.TypePullRequests))
				m.Group("/milestones", func() {
					m.Combo("").Get(repo.ListMilestones).
						Post(reqToken(), reqRepoWriter(unit.TypeIssues, unit.TypePullRequests), bind(api.CreateMilestoneOption{}), repo.CreateMilestone)
					m.Combo("/{id}").Get(repo.GetMilestone).
						Patch(reqToken(), reqRepoWriter(unit.TypeIssues, unit.TypePullRequests), bind(api.EditMilestoneOption{}), repo.EditMilestone).
						Delete(reqToken(), reqRepoWriter(unit.TypeIssues, unit.TypePullRequests), repo.DeleteMilestone)
				}, mustEnableUnit(unit.TypeIssues, unit.TypePullRequests))
				m.Group("/projects", func() {
					addProjectRoutes(m, reqToken(), reqRepoWriter(unit.TypeProjects))
				}, reqRepoReader(unit.TypeProjects), mustEnableRepoProjects)
			}, repoAssignment(), mustNotBeArchived)
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryIssue))

		// NOTE: these are Gitea package management API - see packages.CommonRoutes and packages.DockerContainerRoutes for endpoints that implement package manager APIs
		m.Group("/packages/{username}", func() {
			m.Group("/{type}/{name}", func() {
				m.Get("/", packages.ListPackageVersions)
				m.Delete("", reqPackageAccess(perm.AccessModeWrite), packages.DeletePackage)

				m.Group("/{version}", func() {
					m.Get("", packages.GetPackage)
					m.Delete("", reqPackageAccess(perm.AccessModeWrite), packages.DeletePackageVersion)
					m.Get("/files", packages.ListPackageFiles)
				})

				m.Group("/-", func() {
					m.Get("/latest", packages.GetLatestPackageVersion)
					m.Post("/link/{repo_name}", reqPackageAccess(perm.AccessModeWrite), packages.LinkPackage)
					m.Post("/unlink", reqPackageAccess(perm.AccessModeWrite), packages.UnlinkPackage)
				})
			})

			m.Get("/", packages.ListPackages)
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryPackage), context.UserAssignmentAPI(), reqContextUserVisible, context.PackageAssignmentAPI(), reqPackageAccess(perm.AccessModeRead))

		// Organizations
		m.Group("/users/{username}/orgs", func() {
			m.Get("", reqToken(), org.ListUserOrgs)
			m.Get("/{org}/permissions", reqToken(), org.GetUserOrgsPermissions)
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryUser, auth_model.AccessTokenScopeCategoryOrganization), context.UserAssignmentAPI(), reqContextUserVisible)
		m.Post("/orgs", tokenRequiresScopes(auth_model.AccessTokenScopeCategoryOrganization), reqToken(), rejectPublicOnly(), bind(api.CreateOrgOption{}), org.Create)
		m.Get("/orgs", tokenRequiresScopes(auth_model.AccessTokenScopeCategoryOrganization), org.GetAll)
		// not in the group below: collaborators can list the repositories of a hidden organization
		m.Get("/orgs/{org}/repos", tokenRequiresScopes(auth_model.AccessTokenScopeCategoryOrganization), orgAssignment(true), user.ListOrgRepos)
		m.Group("/orgs/{org}", func() {
			m.Combo("").Get(org.Get).
				Patch(reqToken(), reqOrgOwnership(), bind(api.EditOrgOption{}), org.Edit).
				Delete(reqToken(), reqOrgOwnership(), org.Delete)
			m.Post("/rename", reqToken(), reqOrgOwnership(), bind(api.RenameOrgOption{}), org.Rename)
			m.Combo("/repos").
				Post(reqToken(), tokenRequiresScopes(auth_model.AccessTokenScopeCategoryRepository), rejectPublicOnly(), bind(api.CreateRepoOption{}), repo.CreateOrgRepo).
				Delete(reqToken(), reqOrgOwnership(), tokenRequiresScopes(auth_model.AccessTokenScopeCategoryRepository), org.DeleteOrgRepos)
			m.Group("/members", func() {
				m.Get("", reqToken(), org.ListMembers)
				m.Combo("/{username}").Get(reqToken(), org.IsMember).
					Delete(reqToken(), reqOrgOwnership(), org.DeleteMember)
			})
			addActionsRoutes(
				m,
				reqOrgMembership(),
				reqOrgOwnership(),
				org.NewAction(),
			)
			m.Group("/actions/runner-groups", addRunnerGroupRoutes, reqToken(), reqOrgOwnership())
			m.Group("/actions/scoped-workflows/sources", func() {
				m.Get("", org.ListScopedWorkflowSources)
				m.Combo("/{repo}").Put(org.AddScopedWorkflowSource).Delete(org.RemoveScopedWorkflowSource)
			}, reqToken(), reqOrgOwnership())
			m.Group("/public_members", func() {
				m.Get("", org.ListPublicMembers)
				m.Combo("/{username}").Get(org.IsPublicMember).
					Put(reqToken(), reqOrgMembership(), org.PublicizeMember).
					Delete(reqToken(), reqOrgMembership(), org.ConcealMember)
			})
			m.Group("/teams", func() {
				m.Get("", org.ListTeams)
				m.Post("", reqOrgOwnership(), bind(api.CreateTeamOption{}), org.CreateTeam)
				m.Get("/search", org.SearchTeam)
			}, reqToken(), reqOrgMembership())
			m.Group("/projects", func() {
				addProjectRoutes(m, reqToken(), reqProjectsUnitAccess(perm.AccessModeWrite))
			}, reqProjectsUnitAccess(perm.AccessModeRead), tokenRequiresScopes(auth_model.AccessTokenScopeCategoryIssue))
			m.Group("/labels", func() {
				m.Get("", org.ListLabels)
				m.Post("", reqToken(), reqOrgOwnership(), bind(api.CreateLabelOption{}), org.CreateLabel)
				m.Combo("/{id}").Get(reqToken(), org.GetLabel).
					Patch(reqToken(), reqOrgOwnership(), bind(api.EditLabelOption{}), org.EditLabel).
					Delete(reqToken(), reqOrgOwnership(), org.DeleteLabel)
			})
			m.Group("/hooks", func() {
				m.Combo("").Get(org.ListHooks).
					Post(bind(api.CreateHookOption{}), org.CreateHook)
				m.Group("/{id}", func() {
					m.Combo("").Get(org.GetHook).
						Patch(bind(api.EditHookOption{}), org.EditHook).
						Delete(org.DeleteHook)
					m.Group("/deliveries", func() {
						m.Get("", org.ListDeliveries)
						m.Get("/{uuid}", org.GetDelivery)
					})
				})
			}, reqToken(), reqOrgOwnership(), reqWebhooksEnabled())
			m.Group("/applications/oauth2", func() {
				m.Combo("").Get(org.ListOAuth2Applications).
					Post(bind(api.CreateOAuth2ApplicationOptions{}), org.CreateOAuth2Application)
				m.Combo("/{id}").Get(org.GetOAuth2Application).
					Patch(bind(api.CreateOAuth2ApplicationOptions{}), org.UpdateOAuth2Application).
					Delete(org.DeleteOAuth2Application)
			}, reqToken(), reqOrgOwnership(), reqOAuth2Enabled())
			m.Group("/avatar", func() {
				m.Post("", bind(api.UpdateUserAvatarOption{}), org.UpdateAvatar)
				m.Delete("", org.DeleteAvatar)
			}, reqToken(), reqOrgOwnership())
			m.Get("/activities/feeds", org.ListOrgActivityFeeds)

			m.Group("/blocks", func() {
				m.Get("", org.ListBlocks)
				m.Group("/{username}", func() {
					m.Get("", org.CheckUserBlock)
					m.Put("", org.BlockUser)
					m.Delete("", org.UnblockUser)
				})
			}, reqToken(), reqOrgOwnership())

			m.Group("/managed-ssh-key", func() {
				m.Get("", shared.GetManagedSSHKey)
				m.Post("/regenerate", shared.RegenerateManagedSSHKey)
			}, reqToken(), reqOrgOwnership())
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryOrganization), orgAssignment(true), reqOrgVisible())
		m.Group("/teams/{teamid}", func() {
			m.Combo("").Patch(reqToken(), reqOrgOwnership(), bind(api.EditTeamOption{}), org.EditTeam).
				Delete(reqToken(), reqOrgOwnership(), org.DeleteTeam)
			m.Group("", func() {
				m.Get("", org.GetTeam)
				m.Group("/members", func() {
					m.Get("", reqOrgMembership(), org.GetTeamMembers)
					m.Combo("/{username}").Get(reqOrgMembership(), org.GetTeamMember)
				})
				m.Group("/repos", func() {
					m.Get("", org.GetTeamRepos)
					m.Combo("/{org}/{reponame}").Get(org.GetTeamRepo)
				})
				m.Get("/activities/feeds", org.ListTeamActivityFeeds)
			}, reqTeamReadAccess())
			m.Group("/members", func() {
				m.Combo("/{username}").
					Put(reqToken(), reqOrgOwnership(), org.AddTeamMember).
					Delete(reqToken(), reqOrgOwnership(), org.RemoveTeamMember)
			})
			m.Group("/repos", func() {
				m.Combo("/{org}/{reponame}").
					Put(reqToken(), reqTeamMembership(), org.AddTeamRepository).
					Delete(reqToken(), reqTeamMembership(), org.RemoveTeamRepository)
			})
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryOrganization), orgAssignment(false, true), reqOrgVisible(), reqToken())

		m.Group("/admin", func() {
			m.Group("/cron", func() {
				m.Get("", admin.ListCronTasks)
				m.Post("/{task}", admin.PostCronTask)
			})
			m.Get("/orgs", admin.GetAllOrgs)
			m.Get("/packages", admin.ListPackages)
			m.Group("/users", func() {
				m.Get("", admin.SearchUsers)
				m.Post("", bind(api.CreateUserOption{}), admin.CreateUser)
				m.Group("/{username}", func() {
					m.Combo("").Patch(bind(api.EditUserOption{}), admin.EditUser).
						Delete(admin.DeleteUser)
					m.Group("/keys", func() {
						m.Post("", bind(api.CreateKeyOption{}), admin.CreatePublicKey)
						m.Delete("/{id}", admin.DeleteUserPublicKey)
					})
					m.Get("/orgs", org.ListUserOrgs)
					m.Post("/orgs", bind(api.CreateOrgOption{}), admin.CreateOrg)
					m.Post("/repos", bind(api.CreateRepoOption{}), admin.CreateRepo)
					m.Post("/rename", bind(api.RenameUserOption{}), admin.RenameUser)
					m.Get("/badges", admin.ListUserBadges)
					m.Post("/badges", bind(api.UserBadgeOption{}), admin.AddUserBadges)
					m.Delete("/badges", bind(api.UserBadgeOption{}), admin.DeleteUserBadges)
				}, context.UserAssignmentAPI())
			})
			m.Group("/emails", func() {
				m.Get("", admin.GetAllEmails)
				m.Get("/search", admin.SearchEmail)
			})
			m.Group("/applications/oauth2", func() {
				m.Combo("").Get(admin.ListOAuth2Applications).
					Post(bind(api.CreateOAuth2ApplicationOptions{}), admin.CreateOAuth2Application)
				m.Combo("/{id}").Get(admin.GetOAuth2Application).
					Patch(bind(api.CreateOAuth2ApplicationOptions{}), admin.UpdateOAuth2Application).
					Delete(admin.DeleteOAuth2Application)
			}, reqOAuth2Enabled())
			m.Group("/hooks", func() {
				m.Combo("").Get(admin.ListHooks).
					Post(bind(api.CreateHookOption{}), admin.CreateHook)
				m.Group("/{id}", func() {
					m.Combo("").Get(admin.GetHook).
						Patch(bind(api.EditHookOption{}), admin.EditHook).
						Delete(admin.DeleteHook)
					m.Group("/deliveries", func() {
						m.Get("", admin.ListDeliveries)
						m.Get("/{uuid}", admin.GetDelivery)
					})
				})
			})
			m.Group("/actions", func() {
				m.Group("/runners", func() {
					m.Get("", admin.ListRunners)
					m.Post("/registration-token", admin.CreateRegistrationToken)
					m.Get("/{runner_id}", admin.GetRunner)
					m.Delete("/{runner_id}", admin.DeleteRunner)
					m.Patch("/{runner_id}", bind(api.EditActionRunnerOption{}), admin.UpdateRunner)
				})
				m.Group("/runner-groups", addRunnerGroupRoutes)
				m.Group("/scoped-workflows/sources", func() {
					m.Get("", admin.ListScopedWorkflowSources)
					m.Combo("/{owner}/{repo}").Put(admin.AddScopedWorkflowSource).Delete(admin.RemoveScopedWorkflowSource)
				})
				m.Get("/runs", admin.ListWorkflowRuns)
				m.Get("/jobs", admin.ListWorkflowJobs)
				m.Group("/variables", func() {
					m.Get("", admin.ListVariables)
					m.Combo("/{variablename}").
						Get(admin.GetVariable).
						Delete(admin.DeleteVariable).
						Post(bind(api.CreateVariableOption{}), admin.CreateVariable).
						Put(bind(api.UpdateVariableOption{}), admin.UpdateVariable)
				})
			})
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryAdmin), reqToken(), reqSiteAdmin(), rejectPublicOnly())

		m.Group("/topics", func() {
			m.Get("/search", repo.TopicSearch)
		}, tokenRequiresScopes(auth_model.AccessTokenScopeCategoryRepository))

		m.Get("/search/code", tokenRequiresScopes(auth_model.AccessTokenScopeCategoryRepository), reqToken(), reqCodeSearchEnabled(), repo.SearchCode)
	}, sudo())

	return m
}
