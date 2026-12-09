// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/glob"
	"gitea.dev/modules/log"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

var ErrBranchIsProtected = util.ErrorWrap(util.ErrPermissionDenied, "branch is protected")

// ProtectedBranch struct
type ProtectedBranch struct {
	ID                    int64                  `xorm:"pk autoincr"`
	RepoID                int64                  `xorm:"UNIQUE(s)"`
	Repo                  *repo_model.Repository `xorm:"-"`
	RuleName              string                 `xorm:"'branch_name' UNIQUE(s)"` // a branch name or a glob match to branch name
	Priority              int64                  `xorm:"NOT NULL DEFAULT 0"`
	globRule              glob.Glob              `xorm:"-"`
	isPlainName           bool                   `xorm:"-"`
	ProtectedBranchConfig `xorm:"'config' JSON LONGTEXT"`

	CreatedUnix timeutil.TimeStamp `xorm:"created"`
	UpdatedUnix timeutil.TimeStamp `xorm:"updated"`
}

// ProtectedBranchConfig stores protection settings in a single JSON column.
type ProtectedBranchConfig struct {
	CanPush                       bool     `json:"can_push,omitzero"`
	EnableWhitelist               bool     `json:"enable_whitelist,omitzero"`
	WhitelistUserIDs              []int64  `json:"whitelist_user_ids,omitzero"`
	WhitelistTeamIDs              []int64  `json:"whitelist_team_ids,omitzero"`
	EnableMergeWhitelist          bool     `json:"enable_merge_whitelist,omitzero"`
	MergeWhitelistUserIDs         []int64  `json:"merge_whitelist_user_ids,omitzero"`
	MergeWhitelistTeamIDs         []int64  `json:"merge_whitelist_team_ids,omitzero"`
	EnableBypassAllowlist         bool     `json:"enable_bypass_allowlist,omitzero"`
	BypassAllowlistUserIDs        []int64  `json:"bypass_allowlist_user_ids,omitzero"`
	BypassAllowlistTeamIDs        []int64  `json:"bypass_allowlist_team_ids,omitzero"`
	CanForcePush                  bool     `json:"can_force_push,omitzero"`
	EnableForcePushAllowlist      bool     `json:"enable_force_push_allowlist,omitzero"`
	ForcePushAllowlistUserIDs     []int64  `json:"force_push_allowlist_user_ids,omitzero"`
	ForcePushAllowlistTeamIDs     []int64  `json:"force_push_allowlist_team_ids,omitzero"`
	CanDelete                     bool     `json:"can_delete,omitzero"`
	EnableDeletionAllowlist       bool     `json:"enable_deletion_allowlist,omitzero"`
	DeletionAllowlistUserIDs      []int64  `json:"deletion_allowlist_user_ids,omitzero"`
	DeletionAllowlistTeamIDs      []int64  `json:"deletion_allowlist_team_ids,omitzero"`
	EnableStatusCheck             bool     `json:"enable_status_check,omitzero"`
	StatusCheckContexts           []string `json:"status_check_contexts,omitzero"`
	EnableApprovalsWhitelist      bool     `json:"enable_approvals_whitelist,omitzero"`
	ApprovalsWhitelistUserIDs     []int64  `json:"approvals_whitelist_user_ids,omitzero"`
	ApprovalsWhitelistTeamIDs     []int64  `json:"approvals_whitelist_team_ids,omitzero"`
	RequiredApprovals             int64    `json:"required_approvals,omitzero"`
	BlockOnRejectedReviews        bool     `json:"block_on_rejected_reviews,omitzero"`
	BlockOnOfficialReviewRequests bool     `json:"block_on_official_review_requests,omitzero"`
	BlockOnCodeownerReviews       bool     `json:"block_on_codeowner_reviews,omitzero"`
	BlockOnOutdatedBranch         bool     `json:"block_on_outdated_branch,omitzero"`
	DismissStaleApprovals         bool     `json:"dismiss_stale_approvals,omitzero"`
	IgnoreStaleApprovals          bool     `json:"ignore_stale_approvals,omitzero"`
	RequireSignedCommits          bool     `json:"require_signed_commits,omitzero"`
	ProtectedFilePatterns         string   `json:"protected_file_patterns,omitzero"`
	UnprotectedFilePatterns       string   `json:"unprotected_file_patterns,omitzero"`
	BlockAdminMergeOverride       bool     `json:"block_admin_merge_override,omitzero"`

	RequireMergeQueue bool             `json:"require_merge_queue,omitzero"`
	MergeQueue        MergeQueueConfig `json:"merge_queue,omitzero"`
}

type MergeQueueGroupingStrategy string

const (
	MergeQueueGroupingAllGreen  MergeQueueGroupingStrategy = "ALLGREEN"
	MergeQueueGroupingHeadGreen MergeQueueGroupingStrategy = "HEADGREEN"
)

type MergeQueueConfig struct {
	MergeMethod                  repo_model.MergeStyle      `json:"merge_method,omitzero"`
	MaxEntriesToBuild            int                        `json:"max_entries_to_build,omitzero"`
	MinEntriesToMerge            int                        `json:"min_entries_to_merge,omitzero"`
	MaxEntriesToMerge            int                        `json:"max_entries_to_merge,omitzero"`
	MinEntriesToMergeWaitMinutes int                        `json:"min_entries_to_merge_wait_minutes,omitzero"`
	GroupingStrategy             MergeQueueGroupingStrategy `json:"grouping_strategy,omitzero"`
	CheckResponseTimeoutMinutes  int                        `json:"check_response_timeout_minutes,omitzero"`
	FailedCheckRetries           int                        `json:"failed_check_retries,omitzero"`
	TestNeutralFilePatterns      string                     `json:"test_neutral_file_patterns,omitzero"`
	LandingWorkflow              string                     `json:"landing_workflow,omitzero"`
	LandingTagPatterns           string                     `json:"landing_tag_patterns,omitzero"`
	LandingTimeoutMinutes        int                        `json:"landing_timeout_minutes,omitzero"`
	BackMergeBranchPatterns      string                     `json:"back_merge_branch_patterns,omitzero"`
}

const DefaultMergeQueueLandingTimeoutMinutes = 15

// LandingTimeout returns how long the queue waits for the landing workflow's result.
func (c MergeQueueConfig) LandingTimeout() time.Duration {
	return time.Duration(cmp.Or(c.LandingTimeoutMinutes, DefaultMergeQueueLandingTimeoutMinutes)) * time.Minute
}

// LandingTagGlobs parses the semicolon separated patterns of tag names a landing may create.
func (c MergeQueueConfig) LandingTagGlobs() ([]glob.Glob, error) {
	var globs []glob.Glob
	for expr := range strings.SplitSeq(c.LandingTagPatterns, ";") {
		if expr = strings.TrimSpace(expr); expr == "" {
			continue
		}
		g, err := glob.Compile(expr)
		if err != nil {
			return nil, util.NewInvalidArgumentErrorf("invalid landing tag pattern %q: %v", expr, err)
		}
		globs = append(globs, g)
	}
	return globs, nil
}

// TestNeutralFileGlobs parses the semicolon separated patterns of files whose changes need no testing, such as version
// bumps. Unlike protected file patterns they match case-sensitively, since a match skips the merge queue's checks.
func (c MergeQueueConfig) TestNeutralFileGlobs() ([]glob.Glob, error) {
	var globs []glob.Glob
	for expr := range strings.SplitSeq(c.TestNeutralFilePatterns, ";") {
		if expr = strings.TrimSpace(expr); expr == "" {
			continue
		}
		if strings.Contains(expr, "[") { // a class like [!0-9] would also match "/"
			return nil, util.NewInvalidArgumentErrorf("test-neutral file pattern %q: character classes are not supported", expr)
		}
		g, err := glob.Compile(expr, '/')
		if err != nil {
			return nil, util.NewInvalidArgumentErrorf("invalid test-neutral file pattern %q: %v", expr, err)
		}
		globs = append(globs, g)
	}
	return globs, nil
}

// BackMergeBranchGlobs parses the semicolon separated patterns of head branches whose pull requests land as back-merges.
func (c MergeQueueConfig) BackMergeBranchGlobs() ([]glob.Glob, error) {
	var globs []glob.Glob
	for expr := range strings.SplitSeq(c.BackMergeBranchPatterns, ";") {
		if expr = strings.TrimSpace(expr); expr == "" {
			continue
		}
		g, err := glob.Compile(expr, '/')
		if err != nil {
			return nil, util.NewInvalidArgumentErrorf("invalid back-merge branch pattern %q: %v", expr, err)
		}
		globs = append(globs, g)
	}
	return globs, nil
}

// IsBackMergeBranch reports whether pull requests from the branch, in the base repository, land as back-merges.
func (c MergeQueueConfig) IsBackMergeBranch(branch string) bool {
	globs, _ := c.BackMergeBranchGlobs() // validated when saved
	return slices.ContainsFunc(globs, func(g glob.Glob) bool { return g.Match(branch) })
}

func DefaultMergeQueueConfig() MergeQueueConfig {
	return MergeQueueConfig{
		MergeMethod:                  repo_model.MergeStyleMerge,
		MaxEntriesToBuild:            5,
		MinEntriesToMerge:            1,
		MaxEntriesToMerge:            5,
		MinEntriesToMergeWaitMinutes: 5,
		GroupingStrategy:             MergeQueueGroupingAllGreen,
		CheckResponseTimeoutMinutes:  60,
	}
}

func (c MergeQueueConfig) WithDefaults() MergeQueueConfig {
	return util.IfZero(c, DefaultMergeQueueConfig())
}

var (
	ErrMergeQueueMethodNotAllowed    = util.NewInvalidArgumentErrorf("the merge queue merge method is not allowed in the pull request settings")
	ErrMergeQueueBackMergeNotAllowed = util.NewInvalidArgumentErrorf("back-merges land with merge commits, which the pull request settings do not allow")
)

func (protectBranch *ProtectedBranch) SetMergeQueue(require bool, cfg MergeQueueConfig, prConfig *repo_model.PullRequestsConfig) error {
	outOfRange := func(value, low, high int) bool { return value < low || value > high }
	switch {
	case require && !prConfig.IsMergeStyleAllowed(cfg.MergeMethod):
		return ErrMergeQueueMethodNotAllowed
	case !slices.Contains([]repo_model.MergeStyle{repo_model.MergeStyleMerge, repo_model.MergeStyleRebase, repo_model.MergeStyleRebaseMerge, repo_model.MergeStyleSquash}, cfg.MergeMethod):
		return util.NewInvalidArgumentErrorf("merge queue merge method %q is not supported", cfg.MergeMethod)
	case outOfRange(cfg.MaxEntriesToBuild, 0, 100):
		return util.NewInvalidArgumentErrorf("merge queue build concurrency must be between 0 and 100")
	case outOfRange(cfg.MinEntriesToMerge, 1, 100), outOfRange(cfg.MaxEntriesToMerge, 1, 100):
		return util.NewInvalidArgumentErrorf("merge queue group sizes must be between 1 and 100")
	case cfg.MinEntriesToMerge > cfg.MaxEntriesToMerge:
		return util.NewInvalidArgumentErrorf("merge queue minimum group size must not exceed the maximum")
	case outOfRange(cfg.MinEntriesToMergeWaitMinutes, 0, 360):
		return util.NewInvalidArgumentErrorf("merge queue wait time must be between 0 and 360 minutes")
	case outOfRange(cfg.CheckResponseTimeoutMinutes, 1, 360):
		return util.NewInvalidArgumentErrorf("merge queue check timeout must be between 1 and 360 minutes")
	case outOfRange(cfg.FailedCheckRetries, 0, 5):
		return util.NewInvalidArgumentErrorf("merge queue retries of failed checks must be between 0 and 5")
	case cfg.GroupingStrategy != MergeQueueGroupingAllGreen && cfg.GroupingStrategy != MergeQueueGroupingHeadGreen:
		return util.NewInvalidArgumentErrorf("merge queue grouping strategy %q is not supported", cfg.GroupingStrategy)
	}
	neutral, err := cfg.TestNeutralFileGlobs()
	if err != nil {
		return err
	}
	if _, err := cfg.LandingTagGlobs(); err != nil {
		return err
	}
	if backMerge, err := cfg.BackMergeBranchGlobs(); err != nil {
		return err
	} else if require && len(backMerge) > 0 && !prConfig.IsMergeStyleAllowed(repo_model.MergeStyleMerge) {
		return ErrMergeQueueBackMergeNotAllowed
	}
	switch {
	case cfg.LandingWorkflow != "" && len(neutral) == 0:
		return util.NewInvalidArgumentErrorf("a landing workflow requires test-neutral file patterns, the only files a landing commit may change")
	case cfg.LandingWorkflow != "" && (strings.ContainsAny(cfg.LandingWorkflow, "/\\") || !(strings.HasSuffix(cfg.LandingWorkflow, ".yml") || strings.HasSuffix(cfg.LandingWorkflow, ".yaml"))):
		return util.NewInvalidArgumentErrorf("the landing workflow must be a workflow file name like version.yml")
	case outOfRange(cfg.LandingTimeoutMinutes, 0, 360):
		return util.NewInvalidArgumentErrorf("merge queue landing timeout must be between 0 and 360 minutes, where 0 uses the default")
	}
	protectBranch.RequireMergeQueue, protectBranch.MergeQueue = require, cfg
	return nil
}

func init() {
	db.RegisterModel(new(ProtectedBranch))
}

// IsRuleNameSpecial return true if it contains special character
func IsRuleNameSpecial(ruleName string) bool {
	for i := 0; i < len(ruleName); i++ {
		if glob.IsSpecialByte(ruleName[i]) {
			return true
		}
	}
	return false
}

func (protectBranch *ProtectedBranch) loadGlob() {
	if protectBranch.isPlainName || protectBranch.globRule != nil {
		return
	}
	// detect if it is not glob
	if !IsRuleNameSpecial(protectBranch.RuleName) {
		protectBranch.isPlainName = true
		return
	}
	// now we load the glob
	var err error
	protectBranch.globRule, err = glob.Compile(protectBranch.RuleName, '/')
	if err != nil {
		log.Debug("Invalid glob rule for ProtectedBranch[%d]: %s %v", protectBranch.ID, protectBranch.RuleName, err)
		protectBranch.globRule, _ = glob.Compile(glob.QuoteMeta(protectBranch.RuleName), '/')
	}
}

// Match tests if branchName matches the rule
func (protectBranch *ProtectedBranch) Match(branchName string) bool {
	protectBranch.loadGlob()
	if protectBranch.isPlainName {
		return strings.EqualFold(protectBranch.RuleName, branchName)
	}
	if protectBranch.globRule == nil {
		return false // in case of invalid glob rule, we don't match anything
	}
	return protectBranch.globRule.Match(branchName)
}

func (protectBranch *ProtectedBranch) LoadRepo(ctx context.Context) (err error) {
	if protectBranch.Repo != nil {
		return nil
	}
	protectBranch.Repo, err = repo_model.GetRepositoryByID(ctx, protectBranch.RepoID)
	return err
}

// CanUserPush returns if some user could push to this protected branch
func (protectBranch *ProtectedBranch) CanUserPush(ctx context.Context, user *user_model.User, permissionInRepo access_model.Permission) bool {
	if !protectBranch.CanPush {
		return false
	}

	if !protectBranch.EnableWhitelist {
		return permissionInRepo.CanWrite(unit.TypeCode)
	}

	if slices.Contains(protectBranch.WhitelistUserIDs, user.ID) {
		return true
	}

	if len(protectBranch.WhitelistTeamIDs) == 0 {
		return false
	}

	in, err := organization.IsUserInTeams(ctx, user.ID, protectBranch.WhitelistTeamIDs)
	if err != nil {
		log.Error("IsUserInTeams: %v", err)
		return false
	}
	return in
}

// CanUserForcePush returns if some user could force push to this protected branch
// Since force-push extends normal push, we also check if user has regular push access
func (protectBranch *ProtectedBranch) CanUserForcePush(ctx context.Context, user *user_model.User, permissionInRepo access_model.Permission) bool {
	if !protectBranch.CanForcePush {
		return false
	}

	if !protectBranch.EnableForcePushAllowlist {
		return protectBranch.CanUserPush(ctx, user, permissionInRepo)
	}

	if slices.Contains(protectBranch.ForcePushAllowlistUserIDs, user.ID) {
		return protectBranch.CanUserPush(ctx, user, permissionInRepo)
	}

	if len(protectBranch.ForcePushAllowlistTeamIDs) == 0 {
		return false
	}

	in, err := organization.IsUserInTeams(ctx, user.ID, protectBranch.ForcePushAllowlistTeamIDs)
	if err != nil {
		log.Error("IsUserInTeams: %v", err)
		return false
	}
	return in && protectBranch.CanUserPush(ctx, user, permissionInRepo)
}

// CanUserDelete returns if some user could delete this protected branch.
// Since deletion can be used to reset a branch, it also requires regular push access.
func (protectBranch *ProtectedBranch) CanUserDelete(ctx context.Context, user *user_model.User, permissionInRepo access_model.Permission) bool {
	if user == nil || !permissionInRepo.CanWrite(unit.TypeCode) {
		return false
	}
	if !protectBranch.CanDelete || !protectBranch.CanUserPush(ctx, user, permissionInRepo) {
		return false
	}

	if !protectBranch.EnableDeletionAllowlist {
		return true
	}

	if slices.Contains(protectBranch.DeletionAllowlistUserIDs, user.ID) {
		return true
	}

	if len(protectBranch.DeletionAllowlistTeamIDs) == 0 {
		return false
	}

	in, err := organization.IsUserInTeams(ctx, user.ID, protectBranch.DeletionAllowlistTeamIDs)
	if err != nil {
		log.Error("IsUserInTeams: %v", err)
		return false
	}
	return in
}

// IsUserMergeWhitelisted checks if some user is whitelisted to merge to this branch
func IsUserMergeWhitelisted(ctx context.Context, protectBranch *ProtectedBranch, userID int64, permissionInRepo access_model.Permission) bool {
	if !protectBranch.EnableMergeWhitelist {
		// Then we need to fall back on whether the user has write permission
		return permissionInRepo.CanWrite(unit.TypeCode)
	}

	if slices.Contains(protectBranch.MergeWhitelistUserIDs, userID) {
		return true
	}

	if len(protectBranch.MergeWhitelistTeamIDs) == 0 {
		return false
	}

	in, err := organization.IsUserInTeams(ctx, userID, protectBranch.MergeWhitelistTeamIDs)
	if err != nil {
		log.Error("IsUserInTeams: %v", err)
		return false
	}
	return in
}

// CanBypassBranchProtection reports whether the user can bypass branch protection checks (status checks, approvals, protected files)
// Either a repo admin (when not blocked) or a user/team on the bypass allowlist can bypass.
func CanBypassBranchProtection(ctx context.Context, protectBranch *ProtectedBranch, user *user_model.User, isRepoAdmin bool) bool {
	if isRepoAdmin && !protectBranch.BlockAdminMergeOverride {
		return true
	}
	if !protectBranch.EnableBypassAllowlist {
		return false
	}
	if slices.Contains(protectBranch.BypassAllowlistUserIDs, user.ID) {
		return true
	}
	if len(protectBranch.BypassAllowlistTeamIDs) == 0 {
		return false
	}
	in, err := organization.IsUserInTeams(ctx, user.ID, protectBranch.BypassAllowlistTeamIDs)
	if err != nil {
		log.Error("IsUserInTeams failed: userID=%d, repoID=%d, allowlistTeamIDs=%v, err=%v", user.ID, protectBranch.RepoID, protectBranch.BypassAllowlistTeamIDs, err)
		return false
	}
	return in
}

// IsUserOfficialReviewer check if user is official reviewer for the branch (counts towards required approvals)
func IsUserOfficialReviewer(ctx context.Context, protectBranch *ProtectedBranch, user *user_model.User) (bool, error) {
	repo, err := repo_model.GetRepositoryByID(ctx, protectBranch.RepoID)
	if err != nil {
		return false, err
	}

	if !protectBranch.EnableApprovalsWhitelist {
		// Anyone with write access is considered official reviewer
		writeAccess, err := access_model.HasAccessUnit(ctx, user, repo, unit.TypeCode, perm.AccessModeWrite)
		if err != nil {
			return false, err
		}
		return writeAccess, nil
	}

	if slices.Contains(protectBranch.ApprovalsWhitelistUserIDs, user.ID) {
		return true, nil
	}

	inTeam, err := organization.IsUserInTeams(ctx, user.ID, protectBranch.ApprovalsWhitelistTeamIDs)
	if err != nil {
		return false, err
	}

	return inTeam, nil
}

// GetProtectedFilePatterns parses a semicolon separated list of protected file patterns and returns a glob.Glob slice
func (protectBranch *ProtectedBranch) GetProtectedFilePatterns() []glob.Glob {
	return getFilePatterns(protectBranch.ProtectedFilePatterns)
}

// GetUnprotectedFilePatterns parses a semicolon separated list of unprotected file patterns and returns a glob.Glob slice
func (protectBranch *ProtectedBranch) GetUnprotectedFilePatterns() []glob.Glob {
	return getFilePatterns(protectBranch.UnprotectedFilePatterns)
}

func getFilePatterns(filePatterns string) []glob.Glob {
	extarr := make([]glob.Glob, 0, 10)
	for expr := range strings.SplitSeq(strings.ToLower(filePatterns), ";") {
		expr = strings.TrimSpace(expr)
		if expr != "" {
			if g, err := glob.Compile(expr, '.', '/'); err != nil {
				log.Info("Invalid glob expression '%s' (skipped): %v", expr, err)
			} else {
				extarr = append(extarr, g)
			}
		}
	}
	return extarr
}

// MergeBlockedByProtectedFiles returns true if merge is blocked by protected files change
func (protectBranch *ProtectedBranch) MergeBlockedByProtectedFiles(changedProtectedFiles []string) bool {
	glob := protectBranch.GetProtectedFilePatterns()
	if len(glob) == 0 {
		return false
	}

	return len(changedProtectedFiles) > 0
}

// IsProtectedFile return if path is protected
func (protectBranch *ProtectedBranch) IsProtectedFile(patterns []glob.Glob, path string) bool {
	if len(patterns) == 0 {
		patterns = protectBranch.GetProtectedFilePatterns()
		if len(patterns) == 0 {
			return false
		}
	}

	lpath := strings.ToLower(strings.TrimSpace(path))

	r := false
	for _, pat := range patterns {
		if pat.Match(lpath) {
			r = true
			break
		}
	}

	return r
}

// IsUnprotectedFile return if path is unprotected
func (protectBranch *ProtectedBranch) IsUnprotectedFile(patterns []glob.Glob, path string) bool {
	if len(patterns) == 0 {
		patterns = protectBranch.GetUnprotectedFilePatterns()
		if len(patterns) == 0 {
			return false
		}
	}

	lpath := strings.ToLower(strings.TrimSpace(path))

	r := false
	for _, pat := range patterns {
		if pat.Match(lpath) {
			r = true
			break
		}
	}

	return r
}

// GetProtectedBranchRuleByName getting protected branch rule by name
func GetProtectedBranchRuleByName(ctx context.Context, repoID int64, ruleName string) (*ProtectedBranch, error) {
	// branch_name is legacy name, it actually is rule name
	rel, exist, err := db.Get[ProtectedBranch](ctx, builder.Eq{"repo_id": repoID, "branch_name": ruleName})
	if err != nil {
		return nil, err
	} else if !exist {
		return nil, nil //nolint:nilnil // return nil to indicate that the object does not exist
	}
	return rel, nil
}

// GetProtectedBranchRuleByID getting protected branch rule by rule ID
func GetProtectedBranchRuleByID(ctx context.Context, repoID, ruleID int64) (*ProtectedBranch, error) {
	rel, exist, err := db.Get[ProtectedBranch](ctx, builder.Eq{"repo_id": repoID, "id": ruleID})
	if err != nil {
		return nil, err
	} else if !exist {
		return nil, nil //nolint:nilnil // return nil to indicate that the object does not exist
	}
	return rel, nil
}

// WhitelistOptions represent all sorts of whitelists used for protected branches
type WhitelistOptions struct {
	UserIDs []int64
	TeamIDs []int64

	ForcePushUserIDs []int64
	ForcePushTeamIDs []int64

	DeletionUserIDs []int64
	DeletionTeamIDs []int64

	MergeUserIDs []int64
	MergeTeamIDs []int64

	ApprovalsUserIDs []int64
	ApprovalsTeamIDs []int64

	BypassUserIDs []int64
	BypassTeamIDs []int64
}

// UpdateProtectBranch saves branch protection options of repository.
// If ID is 0, it creates a new record. Otherwise, updates existing record.
// This function also performs check if whitelist user and team's IDs have been changed
// to avoid unnecessary whitelist delete and regenerate.
func UpdateProtectBranch(ctx context.Context, repo *repo_model.Repository, protectBranch *ProtectedBranch, opts WhitelistOptions) (err error) {
	err = repo.MustNotBeArchived()
	if err != nil {
		return err
	}

	if err = repo.LoadOwner(ctx); err != nil {
		return fmt.Errorf("LoadOwner: %v", err)
	}

	whitelist, err := updateUserWhitelist(ctx, repo, protectBranch.WhitelistUserIDs, opts.UserIDs, true)
	if err != nil {
		return err
	}
	protectBranch.WhitelistUserIDs = whitelist

	whitelist, err = updateUserWhitelist(ctx, repo, protectBranch.ForcePushAllowlistUserIDs, opts.ForcePushUserIDs, true)
	if err != nil {
		return err
	}
	protectBranch.ForcePushAllowlistUserIDs = whitelist

	whitelist, err = updateUserWhitelist(ctx, repo, protectBranch.DeletionAllowlistUserIDs, opts.DeletionUserIDs, true)
	if err != nil {
		return err
	}
	protectBranch.DeletionAllowlistUserIDs = whitelist

	whitelist, err = updateUserWhitelist(ctx, repo, protectBranch.MergeWhitelistUserIDs, opts.MergeUserIDs, true)
	if err != nil {
		return err
	}
	protectBranch.MergeWhitelistUserIDs = whitelist

	whitelist, err = updateApprovalWhitelist(ctx, repo, protectBranch.ApprovalsWhitelistUserIDs, opts.ApprovalsUserIDs)
	if err != nil {
		return err
	}
	protectBranch.ApprovalsWhitelistUserIDs = whitelist

	whitelist, err = updateUserWhitelist(ctx, repo, protectBranch.BypassAllowlistUserIDs, opts.BypassUserIDs, false)
	if err != nil {
		return err
	}
	protectBranch.BypassAllowlistUserIDs = whitelist

	// if the repo is in an organization
	whitelist, err = updateTeamWhitelist(ctx, repo, protectBranch.WhitelistTeamIDs, opts.TeamIDs)
	if err != nil {
		return err
	}
	protectBranch.WhitelistTeamIDs = whitelist

	whitelist, err = updateTeamWhitelist(ctx, repo, protectBranch.ForcePushAllowlistTeamIDs, opts.ForcePushTeamIDs)
	if err != nil {
		return err
	}
	protectBranch.ForcePushAllowlistTeamIDs = whitelist

	whitelist, err = updateTeamWhitelist(ctx, repo, protectBranch.DeletionAllowlistTeamIDs, opts.DeletionTeamIDs)
	if err != nil {
		return err
	}
	protectBranch.DeletionAllowlistTeamIDs = whitelist

	whitelist, err = updateTeamWhitelist(ctx, repo, protectBranch.MergeWhitelistTeamIDs, opts.MergeTeamIDs)
	if err != nil {
		return err
	}
	protectBranch.MergeWhitelistTeamIDs = whitelist

	whitelist, err = updateTeamWhitelist(ctx, repo, protectBranch.ApprovalsWhitelistTeamIDs, opts.ApprovalsTeamIDs)
	if err != nil {
		return err
	}
	protectBranch.ApprovalsWhitelistTeamIDs = whitelist

	whitelist, err = updateTeamWhitelist(ctx, repo, protectBranch.BypassAllowlistTeamIDs, opts.BypassTeamIDs)
	if err != nil {
		return err
	}
	protectBranch.BypassAllowlistTeamIDs = whitelist

	// Looks like it's a new rule
	if protectBranch.ID == 0 {
		// as it's a new rule and if priority was not set, we need to calc it.
		if protectBranch.Priority == 0 {
			var lowestPrio int64
			// because of mssql we can not use builder or save xorm syntax, so raw sql it is
			if _, err := db.GetEngine(ctx).SQL(`SELECT MAX(priority) FROM protected_branch WHERE repo_id = ?`, protectBranch.RepoID).
				Get(&lowestPrio); err != nil {
				return err
			}
			log.Trace("Create new ProtectedBranch at repo[%d] and detect current lowest priority '%d'", protectBranch.RepoID, lowestPrio)
			protectBranch.Priority = lowestPrio + 1
		}

		if _, err = db.GetEngine(ctx).Insert(protectBranch); err != nil {
			return fmt.Errorf("Insert: %v", err)
		}
		return nil
	}

	// update the rule
	if _, err = db.GetEngine(ctx).ID(protectBranch.ID).AllCols().Update(protectBranch); err != nil {
		return fmt.Errorf("Update: %v", err)
	}

	return nil
}

func UpdateProtectBranchPriorities(ctx context.Context, repo *repo_model.Repository, ids []int64) error {
	prio := int64(1)
	return db.WithTx(ctx, func(ctx context.Context) error {
		for _, id := range ids {
			if _, err := db.GetEngine(ctx).
				ID(id).Where("repo_id = ?", repo.ID).
				Cols("priority").
				Update(&ProtectedBranch{
					Priority: prio,
				}); err != nil {
				return err
			}
			prio++
		}
		return nil
	})
}

// updateApprovalWhitelist checks whether the user whitelist changed and returns a whitelist with
// the users from newWhitelist which have explicit read or write access to the repo.
func updateApprovalWhitelist(ctx context.Context, repo *repo_model.Repository, currentWhitelist, newWhitelist []int64) (whitelist []int64, err error) {
	hasUsersChanged := !util.SliceSortedEqual(currentWhitelist, newWhitelist)
	if !hasUsersChanged {
		return currentWhitelist, nil
	}

	prUserIDs, err := access_model.GetUserIDsWithAnyUnitAccess(ctx, repo, perm.AccessModeRead, unit.TypePullRequests)
	if err != nil {
		return nil, err
	}
	whitelist = make([]int64, 0, len(newWhitelist))
	for _, userID := range newWhitelist {
		if !prUserIDs.Contains(userID) {
			continue
		}
		whitelist = append(whitelist, userID)
	}

	return whitelist, err
}

// updateUserWhitelist checks whether the user whitelist changed and returns a whitelist with
// the users from newWhitelist which have write access to the repo.
func updateUserWhitelist(ctx context.Context, repo *repo_model.Repository, currentWhitelist, newWhitelist []int64, allowSystemUsers bool) (whitelist []int64, err error) {
	if !allowSystemUsers {
		newWhitelist = slices.DeleteFunc(slices.Clone(newWhitelist), func(userID int64) bool {
			return userID == user_model.ActionsUserID || userID == user_model.DeployKeyUserID
		})
	}
	hasUsersChanged := !util.SliceSortedEqual(currentWhitelist, newWhitelist)
	if !hasUsersChanged {
		return currentWhitelist, nil
	}

	whitelist = make([]int64, 0, len(newWhitelist))
	for _, userID := range newWhitelist {
		if allowSystemUsers && (userID == user_model.ActionsUserID || userID == user_model.DeployKeyUserID) {
			whitelist = append(whitelist, userID)
			continue
		}
		user, err := user_model.GetUserByID(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("updateUserWhitelist: GetUserByID [user_id: %d, repo_id: %d]: %w", userID, repo.ID, err)
		}
		perm, err := access_model.GetIndividualUserRepoPermission(ctx, repo, user)
		if err != nil {
			return nil, fmt.Errorf("updateUserWhitelist: GetIndividualUserRepoPermission [user_id: %d, repo_id: %d]: %w", userID, repo.ID, err)
		}

		if !perm.CanWrite(unit.TypeCode) {
			continue // Drop invalid user ID
		}

		whitelist = append(whitelist, userID)
	}

	return whitelist, err
}

// updateTeamWhitelist checks whether the team whitelist changed and returns a whitelist with
// the teams from newWhitelist which have write access to the repo.
func updateTeamWhitelist(ctx context.Context, repo *repo_model.Repository, currentWhitelist, newWhitelist []int64) (whitelist []int64, err error) {
	hasTeamsChanged := !util.SliceSortedEqual(currentWhitelist, newWhitelist)
	if !hasTeamsChanged {
		return currentWhitelist, nil
	}

	teams, err := organization.GetTeamsWithAccessToAnyRepoUnit(ctx, repo.OwnerID, repo.ID, perm.AccessModeRead, unit.TypeCode, unit.TypePullRequests)
	if err != nil {
		return nil, fmt.Errorf("GetTeamsWithAccessToRepo [org_id: %d, repo_id: %d]: %v", repo.OwnerID, repo.ID, err)
	}

	whitelist = make([]int64, 0, len(teams))
	for i := range teams {
		if slices.Contains(newWhitelist, teams[i].ID) {
			whitelist = append(whitelist, teams[i].ID)
		}
	}

	return whitelist, err
}

// DeleteProtectedBranch removes ProtectedBranch relation between the user and repository.
func DeleteProtectedBranch(ctx context.Context, repo *repo_model.Repository, id int64) (err error) {
	err = repo.MustNotBeArchived()
	if err != nil {
		return err
	}

	protectedBranch := &ProtectedBranch{
		RepoID: repo.ID,
		ID:     id,
	}

	if affected, err := db.GetEngine(ctx).Delete(protectedBranch); err != nil {
		return err
	} else if affected != 1 {
		return fmt.Errorf("delete protected branch ID(%v) failed", id)
	}

	return nil
}

// removeIDsFromProtectedBranch is a helper function to remove IDs from protected branch options
func removeIDsFromProtectedBranch(ctx context.Context, p *ProtectedBranch, userID, teamID int64) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		// Lock the rule before loading JSON so cleanup preserves concurrent edits.
		if _, err := db.Exec(ctx, "UPDATE protected_branch SET priority = priority WHERE id = ?", p.ID); err != nil {
			return fmt.Errorf("removeIDsFromProtectedBranch: lock rule %d: %w", p.ID, err)
		}
		current, exists, err := db.GetByID[ProtectedBranch](ctx, p.ID)
		if err != nil {
			return fmt.Errorf("removeIDsFromProtectedBranch: load rule %d: %w", p.ID, err)
		}
		if !exists {
			return nil
		}
		p.ProtectedBranchConfig = current.ProtectedBranchConfig
		lenUserIDs, lenForcePushIDs, lenDeletionIDs, lenApprovalIDs, lenMergeIDs := len(p.WhitelistUserIDs), len(p.ForcePushAllowlistUserIDs), len(p.DeletionAllowlistUserIDs), len(p.ApprovalsWhitelistUserIDs), len(p.MergeWhitelistUserIDs)
		lenTeamIDs, lenForcePushTeamIDs, lenDeletionTeamIDs, lenApprovalTeamIDs, lenMergeTeamIDs := len(p.WhitelistTeamIDs), len(p.ForcePushAllowlistTeamIDs), len(p.DeletionAllowlistTeamIDs), len(p.ApprovalsWhitelistTeamIDs), len(p.MergeWhitelistTeamIDs)

		if userID > 0 {
			p.WhitelistUserIDs = util.SliceRemoveAll(p.WhitelistUserIDs, userID)
			p.ForcePushAllowlistUserIDs = util.SliceRemoveAll(p.ForcePushAllowlistUserIDs, userID)
			p.DeletionAllowlistUserIDs = util.SliceRemoveAll(p.DeletionAllowlistUserIDs, userID)
			p.ApprovalsWhitelistUserIDs = util.SliceRemoveAll(p.ApprovalsWhitelistUserIDs, userID)
			p.MergeWhitelistUserIDs = util.SliceRemoveAll(p.MergeWhitelistUserIDs, userID)
		}

		if teamID > 0 {
			p.WhitelistTeamIDs = util.SliceRemoveAll(p.WhitelistTeamIDs, teamID)
			p.ForcePushAllowlistTeamIDs = util.SliceRemoveAll(p.ForcePushAllowlistTeamIDs, teamID)
			p.DeletionAllowlistTeamIDs = util.SliceRemoveAll(p.DeletionAllowlistTeamIDs, teamID)
			p.ApprovalsWhitelistTeamIDs = util.SliceRemoveAll(p.ApprovalsWhitelistTeamIDs, teamID)
			p.MergeWhitelistTeamIDs = util.SliceRemoveAll(p.MergeWhitelistTeamIDs, teamID)
		}

		if (lenUserIDs != len(p.WhitelistUserIDs) ||
			lenForcePushIDs != len(p.ForcePushAllowlistUserIDs) ||
			lenDeletionIDs != len(p.DeletionAllowlistUserIDs) ||
			lenApprovalIDs != len(p.ApprovalsWhitelistUserIDs) ||
			lenMergeIDs != len(p.MergeWhitelistUserIDs)) ||
			(lenTeamIDs != len(p.WhitelistTeamIDs) ||
				lenForcePushTeamIDs != len(p.ForcePushAllowlistTeamIDs) ||
				lenDeletionTeamIDs != len(p.DeletionAllowlistTeamIDs) ||
				lenApprovalTeamIDs != len(p.ApprovalsWhitelistTeamIDs) ||
				lenMergeTeamIDs != len(p.MergeWhitelistTeamIDs)) {
			if _, err := db.GetEngine(ctx).ID(p.ID).Cols("config").Update(p); err != nil {
				return fmt.Errorf("removeIDsFromProtectedBranch: update rule %d: %w", p.ID, err)
			}
		}
		return nil
	})
}

// RemoveUserIDFromProtectedBranch removes all user ids from protected branch options
func RemoveUserIDFromProtectedBranch(ctx context.Context, p *ProtectedBranch, userID int64) error {
	return removeIDsFromProtectedBranch(ctx, p, userID, 0)
}

// RemoveTeamIDFromProtectedBranch removes all team ids from protected branch options
func RemoveTeamIDFromProtectedBranch(ctx context.Context, p *ProtectedBranch, teamID int64) error {
	return removeIDsFromProtectedBranch(ctx, p, 0, teamID)
}

func (protectBranch *ProtectedBranch) HasDeployKeyPush() bool {
	return slices.Contains(protectBranch.WhitelistUserIDs, user_model.DeployKeyUserID)
}

func (protectBranch *ProtectedBranch) HasDeployKeyForcePush() bool {
	return slices.Contains(protectBranch.ForcePushAllowlistUserIDs, user_model.DeployKeyUserID)
}
