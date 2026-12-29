// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package access

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	deploykey_model "gitea.dev/models/deploykey"
	"gitea.dev/models/organization"
	perm_model "gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

// Permission contains all the permissions related variables to a repository for a user
type Permission struct {
	AccessMode perm_model.AccessMode

	units     []*repo_model.RepoUnit
	unitsMode map[unit.Type]perm_model.AccessMode

	everyoneAccessMode  map[unit.Type]perm_model.AccessMode // the unit's minimal access mode for every signed-in user
	anonymousAccessMode map[unit.Type]perm_model.AccessMode // the unit's minimal access mode for anonymous (non-signed-in) user

	isCollaborator bool
	orgRepoTeams   []*organization.Team
}

// IsOwner returns true if current user is the owner of repository.
func (p *Permission) IsOwner() bool {
	return p.AccessMode >= perm_model.AccessModeOwner
}

// IsAdmin returns true if current user has admin or higher access of repository.
func (p *Permission) IsAdmin() bool {
	return p.AccessMode >= perm_model.AccessModeAdmin
}

func (p *Permission) IsMemberOrCollaborator() bool {
	return p.IsAdmin() || p.isCollaborator || len(p.orgRepoTeams) > 0
}

// HasAnyUnitAccess returns true if the user might have at least one access mode to any unit of this repository.
// It doesn't count the "public(anonymous/everyone) access mode".
// TODO: most calls to this function should be replaced with `HasAnyUnitAccessOrPublicAccess`
func (p *Permission) HasAnyUnitAccess() bool {
	for _, v := range p.unitsMode {
		if v >= perm_model.AccessModeRead {
			return true
		}
	}
	return p.AccessMode >= perm_model.AccessModeRead
}

func (p *Permission) HasAnyUnitPublicAccess() bool {
	for _, v := range p.anonymousAccessMode {
		if v >= perm_model.AccessModeRead {
			return true
		}
	}
	for _, v := range p.everyoneAccessMode {
		if v >= perm_model.AccessModeRead {
			return true
		}
	}
	return false
}

func (p *Permission) HasAnyUnitAccessOrPublicAccess() bool {
	return p.HasAnyUnitPublicAccess() || p.HasAnyUnitAccess()
}

// HasUnits returns true if the permission contains attached units
func (p *Permission) HasUnits() bool {
	return len(p.units) > 0
}

// GetFirstUnitRepoID returns the repo ID of the first unit, it is a fragile design and should NOT be used anymore
// deprecated
func (p *Permission) GetFirstUnitRepoID() int64 {
	if len(p.units) > 0 {
		return p.units[0].RepoID
	}
	return 0
}

// UnitAccessMode returns current user access mode to the specify unit of the repository
// It also considers "public (anonymous/everyone) access mode"
func (p *Permission) UnitAccessMode(unitType unit.Type) perm_model.AccessMode {
	// if the units map contains the access mode, use it, but admin/owner mode could override it
	if m, ok := p.unitsMode[unitType]; ok {
		return util.Iif(p.AccessMode >= perm_model.AccessModeAdmin, p.AccessMode, m)
	}
	// if the units map does not contain the access mode, return the default access mode if the unit exists
	unitDefaultAccessMode := p.AccessMode
	unitDefaultAccessMode = max(unitDefaultAccessMode, p.anonymousAccessMode[unitType])
	unitDefaultAccessMode = max(unitDefaultAccessMode, p.everyoneAccessMode[unitType])
	hasUnit := slices.ContainsFunc(p.units, func(u *repo_model.RepoUnit) bool { return u.Type == unitType })
	return util.Iif(hasUnit, unitDefaultAccessMode, perm_model.AccessModeNone)
}

func (p *Permission) SetUnitsWithDefaultAccessMode(units []*repo_model.RepoUnit, mode perm_model.AccessMode) {
	p.units = units
	p.unitsMode = make(map[unit.Type]perm_model.AccessMode)
	for _, u := range p.units {
		p.unitsMode[u.Type] = mode
	}
}

// CanAccess returns true if user has mode access to the unit of the repository
func (p *Permission) CanAccess(mode perm_model.AccessMode, unitType unit.Type) bool {
	return p.UnitAccessMode(unitType) >= mode
}

// CanAccessAny returns true if user has mode access to any of the units of the repository
func (p *Permission) CanAccessAny(mode perm_model.AccessMode, unitTypes ...unit.Type) bool {
	for _, u := range unitTypes {
		if p.CanAccess(mode, u) {
			return true
		}
	}
	return false
}

// CanRead returns true if user could read to this unit
func (p *Permission) CanRead(unitType unit.Type) bool {
	return p.CanAccess(perm_model.AccessModeRead, unitType)
}

// CanReadAny returns true if user has read access to any of the units of the repository
func (p *Permission) CanReadAny(unitTypes ...unit.Type) bool {
	return p.CanAccessAny(perm_model.AccessModeRead, unitTypes...)
}

// CanReadIssuesOrPulls returns true if isPull is true and user could read pull requests and
// returns true if isPull is false and user could read to issues
func (p *Permission) CanReadIssuesOrPulls(isPull bool) bool {
	if isPull {
		return p.CanRead(unit.TypePullRequests)
	}
	return p.CanRead(unit.TypeIssues)
}

// CanWrite returns true if user could write to this unit
func (p *Permission) CanWrite(unitType unit.Type) bool {
	return p.CanAccess(perm_model.AccessModeWrite, unitType)
}

// CanWriteIssuesOrPulls returns true if isPull is true and user could write to pull requests and
// returns true if isPull is false and user could write to issues
func (p *Permission) CanWriteIssuesOrPulls(isPull bool) bool {
	if isPull {
		return p.CanWrite(unit.TypePullRequests)
	}
	return p.CanWrite(unit.TypeIssues)
}

// CanActAsAuthorOf returns true if the doer is the author and may use the author's rights on an issue, a pull request or its content.
// System users are shared, every Actions job is the same user, so their ID proves no authorship and they need write access.
func (p *Permission) CanActAsAuthorOf(doer *user_model.User, authorID int64, isPull bool) bool {
	return doer.ID == authorID && (doer.ID > 0 || p.CanWriteIssuesOrPulls(isPull))
}

func (p *Permission) ReadableUnitTypes() []unit.Type {
	types := make([]unit.Type, 0, len(p.units))
	for _, u := range p.units {
		if p.CanRead(u.Type) {
			types = append(types, u.Type)
		}
	}
	return types
}

func (p *Permission) LogString() string {
	var format strings.Builder
	format.WriteString("<Permission AccessMode=%s, %d Units, %d UnitsMode(s): [")
	args := []any{p.AccessMode.ToString(), len(p.units), len(p.unitsMode)}

	for i, u := range p.units {
		config := ""
		if u.Config != nil {
			configBytes, err := u.Config.ToDB()
			config = string(configBytes)
			if err != nil {
				config = err.Error()
			}
		}
		format.WriteString("\n\tunits[%d]: ID=%d RepoID=%d Type=%s Config=%s")
		args = append(args, i, u.ID, u.RepoID, u.Type.LogString(), config)
	}
	for key, value := range p.unitsMode {
		format.WriteString("\n\tunitsMode[%-v]: %-v")
		args = append(args, key.LogString(), value.LogString())
	}
	format.WriteString("\n\tanonymousAccessMode: %-v")
	args = append(args, p.anonymousAccessMode)
	format.WriteString("\n\teveryoneAccessMode: %-v")
	args = append(args, p.everyoneAccessMode)
	format.WriteString("\n\t]>")
	return fmt.Sprintf(format.String(), args...)
}

func applyPublicAccessPermission(unitType unit.Type, accessMode perm_model.AccessMode, modeMap *map[unit.Type]perm_model.AccessMode) {
	if setting.Repository.ForcePrivate {
		return
	}
	if accessMode >= perm_model.AccessModeRead && accessMode > (*modeMap)[unitType] {
		if *modeMap == nil {
			*modeMap = make(map[unit.Type]perm_model.AccessMode)
		}
		(*modeMap)[unitType] = accessMode
	}
}

func finalProcessRepoUnitPermission(user *user_model.User, perm *Permission) {
	// apply public (anonymous) access permissions
	for _, u := range perm.units {
		applyPublicAccessPermission(u.Type, u.AnonymousAccessMode, &perm.anonymousAccessMode)
	}

	if user == nil || user.ID <= 0 {
		// for anonymous access, it could be:
		// AccessMode is None or Read, units has repo units, unitModes is nil
		return
	}

	// apply public (everyone) access permissions
	for _, u := range perm.units {
		applyPublicAccessPermission(u.Type, u.EveryoneAccessMode, &perm.everyoneAccessMode)
	}

	if perm.unitsMode == nil {
		// if unitsMode is not set, then it means that the default p.AccessMode applies to all units
		return
	}

	// remove no permission units
	origPermUnits := perm.units
	perm.units = make([]*repo_model.RepoUnit, 0, len(perm.units))
	for _, u := range origPermUnits {
		_, hasUnitMode := perm.unitsMode[u.Type]
		_, hasAnonymousMode := perm.anonymousAccessMode[u.Type]
		_, hasEveryoneMode := perm.everyoneAccessMode[u.Type]
		if hasUnitMode || hasAnonymousMode || hasEveryoneMode {
			perm.units = append(perm.units, u)
		}
	}
}

func checkSameOwnerCrossRepoAccess(ctx context.Context, taskRepo, targetRepo *repo_model.Repository, isForkPR bool) bool {
	if isForkPR {
		// Fork PRs are never allowed cross-repo access to other private repositories of the owner.
		return false
	}
	if taskRepo.OwnerID != targetRepo.OwnerID {
		return false
	}
	ownerCfg, err := actions_model.GetOwnerActionsConfig(ctx, targetRepo.OwnerID)
	if err != nil {
		log.Error("GetOwnerActionsConfig: %v", err)
		return false
	}

	return slices.Contains(ownerCfg.AllowedCrossRepoIDs, targetRepo.ID)
}

// GetActionsUserRepoPermission returns the actions user permissions to the repository
func GetActionsUserRepoPermission(ctx context.Context, repo *repo_model.Repository, actionsUser *user_model.User, taskID int64) (perm Permission, err error) {
	if actionsUser.ID != user_model.ActionsUserID {
		return perm, errors.New("api GetActionsUserRepoPermission can only be called by the actions user")
	}
	if repo.OwnerID <= 0 {
		return perm, nil // a repository owned by a system user would be open to every job
	}
	task, err := actions_model.GetTaskByID(ctx, taskID)
	if err != nil {
		return perm, err
	}

	if err := task.LoadJob(ctx); err != nil {
		return perm, err
	}

	var taskRepo *repo_model.Repository
	if task.RepoID != repo.ID {
		if err := task.Job.LoadRepo(ctx); err != nil {
			return perm, err
		}
		taskRepo = task.Job.Repo
	} else {
		taskRepo = repo
	}

	// Compute effective permissions for this task against the target repo
	effectivePerms, err := actions_model.ComputeTaskTokenPermissions(ctx, task, repo)
	if err != nil {
		return perm, err
	}
	if task.RepoID != repo.ID {
		// Cross-repo access must also respect the target repo's permission ceiling.
		targetRepoActionsCfg := repo.MustGetUnit(ctx, unit.TypeActions).ActionsConfig()
		if targetRepoActionsCfg.OverrideOwnerConfig {
			effectivePerms = targetRepoActionsCfg.ClampPermissions(effectivePerms)
		} else {
			targetRepoOwnerActionsCfg, err := actions_model.GetOwnerActionsConfig(ctx, repo.OwnerID)
			if err != nil {
				return perm, err
			}
			effectivePerms = targetRepoOwnerActionsCfg.ClampPermissions(effectivePerms)
		}
	}

	if err := repo.LoadUnits(ctx); err != nil {
		return perm, err
	}

	var maxPerm Permission

	// Set up per-unit access modes based on configured permissions
	maxPerm.units = repo.Units
	maxPerm.unitsMode = make(map[unit.Type]perm_model.AccessMode, len(effectivePerms.UnitAccessModes))
	for _, u := range repo.Units {
		if mode, ok := effectivePerms.UnitAccessModes[u.Type]; ok {
			maxPerm.unitsMode[u.Type] = mode
		}
	}
	if mode, ok := effectivePerms.UnitAccessModes[unit.TypePackages]; ok {
		maxPerm.unitsMode[unit.TypePackages] = mode // packages belong to the owner, not the repo
	}

	// Check permission like simple user but limit to read-only (PR #36095)
	// Enhanced to also grant read-only access if isSameRepo is true and target repository is public
	botPerm, err := GetIndividualUserRepoPermission(ctx, repo, user_model.NewActionsUser())
	if err != nil {
		return perm, err
	}
	if botPerm.AccessMode >= perm_model.AccessModeRead {
		// Public repo allows read access, increase permissions to at least read
		// Otherwise you cannot access your own repository if your permissions are set to none but the repository is public
		for _, u := range repo.Units {
			if task.RepoID != repo.ID && (u.Type == unit.TypeIssues || u.Type == unit.TypePullRequests) {
				continue // jobs could post as the shared Actions user in other repos
			}
			if botPerm.CanRead(u.Type) {
				maxPerm.unitsMode[u.Type] = max(maxPerm.unitsMode[u.Type], perm_model.AccessModeRead)
			}
		}
	}

	if task.RepoID == repo.ID {
		return maxPerm, nil
	}

	if checkSameOwnerCrossRepoAccess(ctx, taskRepo, repo, task.IsForkPullRequest) {
		// Access allowed by owner policy (grants access to private repos).
		// Note: maxPerm has already been restricted to Read-Only in ComputeTaskTokenPermissions
		// because isSameRepo is false.
		return maxPerm, nil
	}

	// Fall through to allow public repository read access via botPerm check below

	// Check if the repo is public or the Bot has explicit access
	if botPerm.AccessMode >= perm_model.AccessModeRead {
		return maxPerm, nil
	}

	// Check Collaborative Owner and explicit Bot permissions
	// We allow access if:
	// 1. It's a collaborative owner relationship
	// 2. The Actions Bot user has been explicitly granted access and repository is private
	// 3. The repository is public (handled by botPerm above)

	// Fork PRs are never allowed cross-repo access to other private repositories,
	// matching the discriminator enforced by checkSameOwnerCrossRepoAccess above.
	if taskRepo.IsPrivate && !task.IsForkPullRequest {
		actionsUnit := repo.MustGetUnit(ctx, unit.TypeActions)
		if actionsUnit.ActionsConfig().IsCollaborativeOwner(taskRepo.OwnerID) {
			return maxPerm, nil
		}
	}

	return perm, nil
}

// getDeployKeyRepoPermission returns the permissions that a deploy key grants on a repository.
// A key only ever reaches the git data of the one repository it was added to, at its own access mode.
func getDeployKeyRepoPermission(ctx context.Context, repo *repo_model.Repository, keyID int64) (perm Permission, err error) {
	key, err := deploykey_model.GetDeployKeyByID(ctx, repo.ID, keyID)
	if err != nil {
		if deploykey_model.IsErrDeployKeyNotExist(err) {
			return perm, nil // the key belongs to another repository, so it grants nothing here
		}
		return perm, err
	}
	if key.ExpiresUnix.IsExpired() {
		return perm, nil // an LFS token can outlive the key
	}
	if err = repo.LoadUnits(ctx); err != nil {
		return perm, err
	}

	perm.units = repo.Units
	perm.unitsMode = make(map[unit.Type]perm_model.AccessMode)
	for _, u := range repo.Units {
		if u.Type == unit.TypeCode || u.Type == unit.TypeWiki { // a deploy-key only ever reaches git data
			perm.unitsMode[u.Type] = key.Mode
		}
	}
	return perm, nil
}

// GetDoerRepoPermission returns the repository permission for the current actor,
// dispatching to the credential-scoped permissions when the actor is a token or key user.
func GetDoerRepoPermission(ctx context.Context, repo *repo_model.Repository, user *user_model.User) (Permission, error) {
	if taskID, ok := user_model.GetActionsUserTaskID(user); ok {
		return GetActionsUserRepoPermission(ctx, repo, user, taskID)
	}
	if keyID, ok := user_model.GetDeployKeyUserDeployKeyID(user); ok {
		return getDeployKeyRepoPermission(ctx, repo, keyID)
	}
	return GetIndividualUserRepoPermission(ctx, repo, user)
}

// GetIndividualUserRepoPermission returns the permissions for an explicit user identity.
// In most request paths, callers should use GetDoerRepoPermission instead.
// Unlike GetDoerRepoPermission, this helper does not resolve Actions task users.
func GetIndividualUserRepoPermission(ctx context.Context, repo *repo_model.Repository, user *user_model.User) (perm Permission, err error) {
	if !repo_model.DoerTokenAllowsRepo(ctx, user, repo) {
		return PermissionNoAccess(), nil
	}
	defer func() {
		if err == nil {
			finalProcessRepoUnitPermission(user, &perm)
		}
		log.Trace("Permission Loaded for user %-v in repo %-v, permissions: %-+v", user, repo, perm)
	}()

	if err = repo.LoadUnits(ctx); err != nil {
		return perm, err
	}
	perm.units = repo.Units

	// anonymous user visit private repo.
	if user == nil && repo.IsPrivate {
		perm.AccessMode = perm_model.AccessModeNone
		return perm, nil
	}

	if user != nil {
		perm.isCollaborator, err = repo_model.IsCollaborator(ctx, repo.ID, user.ID)
		if err != nil {
			return perm, err
		}
	}

	if err = repo.LoadOwner(ctx); err != nil {
		return perm, err
	}

	canAcceptTransfer := canAcceptOrgTransfer(ctx, repo, user)

	// Prevent strangers from checking out public repo of private organization/users
	// Allow user if they are a collaborator of a repo within a private user or a private organization but not a member of the organization itself
	// TODO: rename it to "IsOwnerVisibleToDoer"
	if !organization.HasOrgOrUserVisible(ctx, repo.Owner, user) && !perm.isCollaborator && !canAcceptTransfer {
		perm.AccessMode = perm_model.AccessModeNone
		return perm, nil
	}

	// anonymous visit public repo
	if user == nil {
		perm.AccessMode = perm_model.AccessModeRead
		return perm, nil
	}

	// Admin or the owner has super access to the repository
	if user.IsAdmin || user.ID == repo.OwnerID {
		perm.AccessMode = perm_model.AccessModeOwner
		return perm, nil
	}

	// plain user TODO: this check should be replaced, only need to check collaborator access mode
	perm.AccessMode, err = modeByOwnerAndAccess(ctx, user, repo)
	if err != nil {
		return perm, err
	}
	if canAcceptTransfer {
		perm.AccessMode = max(perm.AccessMode, perm_model.AccessModeRead)
	}

	if !repo.Owner.IsOrganization() {
		return perm, nil
	}

	// now: the owner is visible to doer, if the repo is public, then the min access mode is read
	minAccessMode := util.Iif(!repo.IsPrivate && !user.IsRestricted, perm_model.AccessModeRead, perm_model.AccessModeNone)
	perm.AccessMode = max(perm.AccessMode, minAccessMode)

	// get units mode from teams
	perm.orgRepoTeams, err = organization.GetUserRepoTeams(ctx, repo.OwnerID, user.ID, repo.ID)
	if err != nil {
		return perm, err
	}
	if len(perm.orgRepoTeams) == 0 {
		return perm, nil
	}

	perm.unitsMode = make(map[unit.Type]perm_model.AccessMode)

	// Collaborators on organization
	if perm.isCollaborator {
		for _, u := range repo.Units {
			perm.unitsMode[u.Type] = perm.AccessMode
		}
	}

	// Apply repository-level access from teams.
	for _, team := range perm.orgRepoTeams {
		if team.IsOwnerTeam() || team.AccessMode == perm_model.AccessModeOwner {
			perm.AccessMode = perm_model.AccessModeOwner
			perm.unitsMode = nil
			return perm, nil
		}
		if team.AccessMode == perm_model.AccessModeAdmin {
			perm.AccessMode = max(perm.AccessMode, perm_model.AccessModeAdmin)
		}
	}

	for _, u := range repo.Units {
		for _, team := range perm.orgRepoTeams {
			teamMode, _ := team.UnitAccessModeEx(ctx, u.Type)
			unitAccessMode := max(perm.unitsMode[u.Type], minAccessMode, teamMode)
			perm.unitsMode[u.Type] = unitAccessMode
		}
	}

	return perm, err
}

func IsUserRepoAdmin(ctx context.Context, repo *repo_model.Repository, user *user_model.User) bool {
	return (user != nil && user.IsAdmin) || IsUserRealRepoAdmin(ctx, repo, user)
}

// IsUserRealRepoAdmin check if this user is real repo admin (but not a site admin who also has repo admin access)
func IsUserRealRepoAdmin(ctx context.Context, repo *repo_model.Repository, user *user_model.User) bool {
	if user == nil || repo == nil {
		return false
	}

	mode, err := modeByOwnerAndAccess(ctx, user, repo)
	if err != nil {
		return false
	}
	if mode >= perm_model.AccessModeAdmin {
		return true
	}

	teams, err := organization.GetUserRepoTeams(ctx, repo.OwnerID, user.ID, repo.ID)
	if err != nil {
		return false
	}

	for _, team := range teams {
		if team.AccessMode >= perm_model.AccessModeAdmin {
			return true
		}
	}
	return false
}

// AccessLevel returns the Access a user has to a repository. Will return NoneAccess if the
// user does not have access.
func AccessLevel(ctx context.Context, user *user_model.User, repo *repo_model.Repository) (perm_model.AccessMode, error) { //nolint:revive // export stutter
	return AccessLevelUnit(ctx, user, repo, unit.TypeCode)
}

// AccessLevelUnit returns the Access a user has to a repository's. Will return NoneAccess if the
// user does not have access.
// This helper only supports explicit user identities and does not resolve Actions task users.
func AccessLevelUnit(ctx context.Context, user *user_model.User, repo *repo_model.Repository, unitType unit.Type) (perm_model.AccessMode, error) { //nolint:revive // export stutter
	perm, err := GetIndividualUserRepoPermission(ctx, repo, user)
	if err != nil {
		return perm_model.AccessModeNone, err
	}
	return perm.UnitAccessMode(unitType), nil
}

// HasAccessUnit returns true if user has testMode to the unit of the repository
func HasAccessUnit(ctx context.Context, user *user_model.User, repo *repo_model.Repository, unitType unit.Type, testMode perm_model.AccessMode) (bool, error) {
	mode, err := AccessLevelUnit(ctx, user, repo, unitType)
	return testMode <= mode, err
}

// CanBeAssigned returns whether the user can write any unit or read pull requests or unitType.
// It accepts more users than repo_model.GetRepoAssignees lists, e.g. any signed-in user on a public repository.
func CanBeAssigned(ctx context.Context, user *user_model.User, repo *repo_model.Repository, unitType unit.Type) (bool, error) {
	if user.IsOrganization() {
		return false, util.NewInvalidArgumentErrorf("organization can't be added as assignee [user_id: %d, repo_id: %d]", user.ID, repo.ID)
	}
	perm, err := GetIndividualUserRepoPermission(ctx, repo, user)
	if err != nil {
		return false, err
	}
	return perm.CanAccessAny(perm_model.AccessModeWrite, unit.AllRepoUnitTypes...) ||
		perm.CanReadAny(unit.TypePullRequests, unitType), nil
}

// HasAnyUnitAccess see the comment of "perm.HasAnyUnitAccess"
// This helper only supports explicit user identities and does not resolve Actions task users.
func HasAnyUnitAccess(ctx context.Context, userID int64, repo *repo_model.Repository) (bool, error) {
	var user *user_model.User
	var err error
	if userID > 0 {
		user, err = user_model.GetUserByID(ctx, userID)
		if err != nil {
			return false, err
		}
	}
	perm, err := GetIndividualUserRepoPermission(ctx, repo, user)
	if err != nil {
		return false, err
	}
	return perm.HasAnyUnitAccess(), nil
}

func GetUsersWithAnyUnitAccess(ctx context.Context, repo *repo_model.Repository, mode perm_model.AccessMode, unitType unit.Type, moreUnitTypes ...unit.Type) (users []*user_model.User, err error) {
	userIDs, err := GetUserIDsWithAnyUnitAccess(ctx, repo, mode, unitType, moreUnitTypes...)
	if err != nil {
		return nil, err
	}
	if len(userIDs) == 0 {
		return users, nil
	}
	if err = db.GetEngine(ctx).In("id", userIDs.Values()).OrderBy("`name`").Find(&users); err != nil {
		return nil, err
	}
	return users, nil
}

func GetUserIDsWithAnyUnitAccess(ctx context.Context, repo *repo_model.Repository, mode perm_model.AccessMode, unitType unit.Type, moreUnitTypes ...unit.Type) (container.Set[int64], error) {
	userIDs := container.Set[int64]{}
	e := db.GetEngine(ctx)
	accesses := make([]*Access, 0, 10)
	if err := e.Where("repo_id = ? AND mode >= ?", repo.ID, mode).Find(&accesses); err != nil {
		return nil, err
	}
	for _, a := range accesses {
		userIDs.Add(a.UserID)
	}

	if err := repo.LoadOwner(ctx); err != nil {
		return nil, err
	}
	if !repo.Owner.IsOrganization() {
		userIDs.Add(repo.Owner.ID)
	} else {
		teamUserIDs, err := organization.GetTeamUserIDsWithAccessToAnyRepoUnit(ctx, repo.OwnerID, repo.ID, mode, unitType, moreUnitTypes...)
		if err != nil {
			return nil, err
		}
		userIDs.AddMultiple(teamUserIDs...)
	}
	return userIDs, nil
}

// CheckRepoUnitUser check whether user could visit the unit of this repository
// This helper only supports explicit user identities and does not resolve Actions task users.
func CheckRepoUnitUser(ctx context.Context, repo *repo_model.Repository, user *user_model.User, unitType unit.Type) bool {
	if user != nil && user.IsAdmin {
		return true
	}
	perm, err := GetIndividualUserRepoPermission(ctx, repo, user)
	if err != nil {
		log.Error("GetIndividualUserRepoPermission: %w", err)
		return false
	}

	return perm.CanRead(unitType)
}

func canAcceptOrgTransfer(ctx context.Context, repo *repo_model.Repository, user *user_model.User) bool {
	if user == nil || repo.Status != repo_model.RepositoryPendingTransfer {
		return false
	}
	transfer, err := repo_model.GetPendingRepositoryTransfer(ctx, repo)
	return err == nil && transfer.CanUserAcceptOrRejectTransfer(ctx, user) && transfer.Recipient.IsOrganization()
}

func PermissionNoAccess() Permission {
	return Permission{AccessMode: perm_model.AccessModeNone}
}

// RepoUserPermissionCacheKey is the cachegroup.RepoUserPermission key of a doer's
// permission on a repository. Producers and consumers must agree on it, so it lives here.
func RepoUserPermissionCacheKey(repoID int64, doer *user_model.User) string {
	var doerID int64
	var doerExtData string
	if doer != nil {
		doerID = doer.ID
		if doer.ExtDoerData != nil {
			doerExtData = doer.ExtDoerData.EncodeToString()
		}
	}
	return fmt.Sprintf("%d-%d-%s", repoID, doerID, doerExtData)
}

// CanReadWorkflowCrossRepo checks whether the run can read workflow files from targetRepo.
func CanReadWorkflowCrossRepo(ctx context.Context, targetRepo *repo_model.Repository, run *actions_model.ActionRun) (bool, error) {
	if err := run.LoadRepo(ctx); err != nil {
		return false, err
	}
	if targetRepo.IsPrivate && !run.Repo.IsPrivate {
		return false, nil
	}
	if !targetRepo.UnitEnabled(ctx, unit.TypeCode) {
		return false, nil
	}

	// (1) Same owner: allowed by owner policy (fork-PR scrubbing handled inside).
	if checkSameOwnerCrossRepoAccess(ctx, run.Repo, targetRepo, run.IsForkPullRequest) {
		return true, nil
	}

	// (2) Cross-owner access requires a private caller and the target's collaborative-owner grant.
	if run.Repo.IsPrivate && !run.IsForkPullRequest {
		if actionsUnit, err := targetRepo.GetUnit(ctx, unit.TypeActions); err == nil {
			if actionsUnit.ActionsConfig().IsCollaborativeOwner(run.Repo.OwnerID) {
				return true, nil
			}
		}
	}

	// (3) Public target: the Actions user's individual permission gives read on any public repo, so `uses:` to a public reusable-workflow library is permitted by default.
	// Matches GitHub's behavior: public reusable workflows are universally readable.
	botPerm, err := GetIndividualUserRepoPermission(ctx, targetRepo, user_model.NewActionsUser())
	if err != nil {
		return false, err
	}
	return botPerm.AccessMode >= perm_model.AccessModeRead, nil
}

func CanDoerManageRepoDangerZone(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, perm *Permission) bool {
	if perm.IsOwner() {
		return true
	}

	// FIXME: ORG-REPO-ADMIN-DANGER-ZONE: this is the legacy logic, "org repo admin" can delete a repo
	// Ideally we need a new field in like "AdminManageDangerZone" to control this permission, but for now we keep the legacy logic
	for _, team := range perm.orgRepoTeams {
		if team.AccessMode >= perm_model.AccessModeAdmin {
			return true
		}
	}

	// A special case: if the team allows to create repo, then the doer will be added as a collaborator with admin access.
	// For this case, we also allow the doer to manage the danger zone as well, because the doer is effectively a repo admin.
	// Since the admin permission from team is already allowed above (legacy logic), here nothing worse.
	// Keep in mind: the newly created repo isn't in any org team, it only has the doer as a collaborator with admin access.
	// So we need to get all the teams of the doer to check.
	allowCreateRepo := false
	doerOrgTeams, _ := organization.GetUserOrgTeams(ctx, repo.OwnerID, doer.ID)
	for _, team := range doerOrgTeams {
		if allowCreateRepo = team.CanCreateOrgRepo; allowCreateRepo {
			break
		}
	}
	return allowCreateRepo && perm.IsAdmin()
}

func CanDoerManageOrgRepoCollaboratorTeam(ctx context.Context, repo *repo_model.Repository, perm *Permission) bool {
	_ = repo.LoadOwner(ctx)
	if repo.Owner == nil || !repo.Owner.IsOrganization() {
		return false
	}
	return perm.IsOwner() || perm.IsAdmin() && repo.Owner.RepoAdminChangeTeamAccess
}
