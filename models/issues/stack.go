// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"gitea.dev/models/db"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

var (
	ErrStackNotExist = fmt.Errorf("stack does not exist: %w", util.ErrNotExist)
	ErrStackRevision = errors.New("stack revision changed or operation in progress")
	ErrInvalidStack  = errors.New("invalid pull request stack")
)

// LockStackMembership must precede transaction reads so membership and auto-merge
// eligibility use a snapshot taken after competing reservations have committed.
func LockStackMembership(ctx context.Context, pullIDs ...int64) error {
	if !db.InTransaction(ctx) {
		return errors.New("stack membership reservation requires a transaction")
	}
	pullIDs = slices.Clone(pullIDs)
	slices.Sort(pullIDs)
	for _, id := range slices.Compact(pullIDs) {
		if _, err := db.GetEngine(ctx).ID(id).NoAutoTime().SetExpr("issue_id", "issue_id").Update(new(PullRequest)); err != nil {
			return err
		}
	}
	return nil
}

type PullRequestStack struct {
	ID                int64  `xorm:"pk autoincr"`
	RepoID            int64  `xorm:"INDEX NOT NULL"`
	TrunkBranch       string `xorm:"NOT NULL"`
	Mode              string `xorm:"VARCHAR(20) NOT NULL DEFAULT 'rebase'"`
	State             string `xorm:"VARCHAR(20) NOT NULL"`
	Revision          int64  `xorm:"NOT NULL"`
	ActiveOperationID int64  `xorm:"NOT NULL DEFAULT 0"`
	CreatedByID       int64
	CreatedUnix       timeutil.TimeStamp `xorm:"created"`
	UpdatedUnix       timeutil.TimeStamp `xorm:"updated"`
}

const (
	StackModeRebase = "rebase"
	StackModeMerge  = "merge" // layers take parent updates as merge commits and never force-push
)

const (
	StackStateOpen      = "open"
	StackStateComplete  = "complete"
	StackStateUnstacked = "unstacked"
)

type StackEntry struct {
	ID                  int64 `xorm:"pk autoincr"`
	StackID             int64 `xorm:"UNIQUE(stack_position) INDEX NOT NULL"`
	PullRequestID       int64 `xorm:"INDEX NOT NULL"`
	Position            int   `xorm:"UNIQUE(stack_position) NOT NULL"`
	ParentPullRequestID int64
	OldParentSHA        string `xorm:"VARCHAR(64)"`
	HeadSHA             string `xorm:"VARCHAR(64)"`
	LandedCommitSHA     string `xorm:"VARCHAR(64)"`
	MirrorBranch        string // stack repository branch tracking a fork head so the layer above can target it
	MirrorSHA           string `xorm:"VARCHAR(64)"` // the stack's last write to MirrorBranch; any other tip belongs to someone else
	MirrorNextSHA       string `xorm:"VARCHAR(64)"` // a write to MirrorBranch in progress, so an interrupted one stays recoverable
}

// StackBranchClaim separates current ownership from immutable membership history.
type StackBranchClaim struct {
	ID            int64  `xorm:"pk autoincr"`
	StackID       int64  `xorm:"INDEX NOT NULL"`
	PullRequestID int64  `xorm:"UNIQUE NOT NULL"`
	BranchKey     string `xorm:"VARCHAR(64) UNIQUE NOT NULL"`
}

func init() {
	db.RegisterModel(new(PullRequestStack))
	db.RegisterModel(new(StackEntry))
	db.RegisterModel(new(StackBranchClaim))
}

func StackBranchKey(repoID int64, branch string) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%d:%s", repoID, branch)))
}

func GetStackByID(ctx context.Context, id int64) (*PullRequestStack, error) {
	stack := new(PullRequestStack)
	has, err := db.GetEngine(ctx).ID(id).Get(stack)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, ErrStackNotExist
	}
	return stack, nil
}

func GetStackEntries(ctx context.Context, stackID int64) ([]*StackEntry, error) {
	entries := make([]*StackEntry, 0)
	err := db.GetEngine(ctx).Where("stack_id = ?", stackID).Asc("position").Find(&entries)
	return entries, err
}

func GetPullRequestStack(ctx context.Context, pullID int64) (*PullRequestStack, error) {
	claim := new(StackBranchClaim)
	has, err := db.GetEngine(ctx).Where("pull_request_id = ?", pullID).Get(claim)
	if err != nil || !has {
		return nil, err
	}
	return GetStackByID(ctx, claim.StackID)
}

type PullRequestPolicyTarget struct {
	RepoID int64
	Branch string
}

func ResolvePullRequestPolicyTarget(ctx context.Context, pr *PullRequest) (int64, string, error) {
	targets, err := ResolvePullRequestPolicyTargets(ctx, PullRequestList{pr})
	if err != nil {
		return 0, "", err
	}
	target := targets[pr.ID]
	return target.RepoID, target.Branch, nil
}

func ResolvePullRequestPolicyBranch(ctx context.Context, pr *PullRequest) (string, error) {
	_, branch, err := ResolvePullRequestPolicyTarget(ctx, pr)
	return branch, err
}

func ResolvePullRequestPolicyBranches(ctx context.Context, prs PullRequestList) (map[int64]string, error) {
	targets, err := ResolvePullRequestPolicyTargets(ctx, prs)
	if err != nil {
		return nil, err
	}
	branches := make(map[int64]string, len(targets))
	for id, target := range targets {
		branches[id] = target.Branch
	}
	return branches, nil
}

func ResolvePullRequestPolicyTargets(ctx context.Context, prs PullRequestList) (map[int64]PullRequestPolicyTarget, error) {
	targets := make(map[int64]PullRequestPolicyTarget, len(prs))
	if len(prs) == 0 {
		return targets, nil
	}
	pullIDs := make([]int64, 0, len(prs))
	for _, pr := range prs {
		pullIDs = append(pullIDs, pr.ID)
		target := PullRequestPolicyTarget{RepoID: pr.BaseRepoID, Branch: pr.BaseBranch}
		if pr.HasMerged && pr.MergedRepoID != 0 && pr.MergedBranch != "" {
			target = PullRequestPolicyTarget{RepoID: pr.MergedRepoID, Branch: pr.MergedBranch}
		}
		targets[pr.ID] = target
	}
	var memberships []struct {
		PullRequestID int64
		StackID       int64
		RepoID        int64
		TrunkBranch   string
	}
	if err := db.GetEngine(ctx).Table("stack_branch_claim").
		Join("LEFT", "pull_request_stack", "pull_request_stack.id = stack_branch_claim.stack_id").
		In("stack_branch_claim.pull_request_id", pullIDs).
		And("pull_request_stack.state = ? OR pull_request_stack.id IS NULL", StackStateOpen).
		Select("stack_branch_claim.pull_request_id, pull_request_stack.id AS stack_id, pull_request_stack.repo_id, pull_request_stack.trunk_branch").
		Find(&memberships); err != nil {
		return nil, err
	}
	for _, membership := range memberships {
		if membership.StackID == 0 {
			return nil, ErrStackNotExist
		}
		if membership.RepoID <= 0 || membership.TrunkBranch == "" {
			return nil, ErrInvalidStack
		}
		targets[membership.PullRequestID] = PullRequestPolicyTarget{RepoID: membership.RepoID, Branch: membership.TrunkBranch}
	}
	return targets, nil
}

func ListStacks(ctx context.Context, repoID int64, opts db.ListOptions) ([]*PullRequestStack, int64, error) {
	stacks := make([]*PullRequestStack, 0)
	count, err := db.GetEngine(ctx).Where("repo_id = ?", repoID).Count(new(PullRequestStack))
	if err != nil {
		return nil, 0, err
	}
	sess := db.GetEngine(ctx).Where("repo_id = ?", repoID).Desc("id")
	if !opts.IsListAll() {
		db.SetSessionPagination(sess, &opts)
	}
	err = sess.Find(&stacks)
	return stacks, count, err
}

// FindStackCandidatePulls lists open same-repository pull requests that no stack claims.
func FindStackCandidatePulls(ctx context.Context, repoID int64) (PullRequestList, error) {
	return findStackCandidatePulls(ctx, repoID, builder.NewCond(), 0)
}

// FindStackInsertCandidatePulls lists up to limit stack candidates from headRepoID whose base matches baseCond.
func FindStackInsertCandidatePulls(ctx context.Context, repoID, headRepoID int64, baseCond builder.Cond, limit int) (PullRequestList, error) {
	return findStackCandidatePulls(ctx, repoID, builder.Eq{"pull_request.head_repo_id": headRepoID}.And(baseCond), limit)
}

func findStackCandidatePulls(ctx context.Context, repoID int64, cond builder.Cond, limit int) (PullRequestList, error) {
	prs := make(PullRequestList, 0)
	sess := db.GetEngine(ctx).Table("pull_request").Join("INNER", "issue", "issue.id = pull_request.issue_id").
		Where("((pull_request.base_repo_id = ? AND pull_request.head_repo_id = ?) OR (pull_request.base_repo_id = ? AND pull_request.head_repo_id IN (SELECT id FROM repository WHERE fork_id = ? AND is_fork = ?)) OR (pull_request.base_repo_id = pull_request.head_repo_id AND pull_request.base_repo_id IN (SELECT id FROM repository WHERE fork_id = ? AND is_fork = ?))) AND pull_request.flow = ? AND pull_request.has_merged = ? AND issue.is_closed = ?", repoID, repoID, repoID, repoID, true, repoID, true, PullRequestFlowGithub, false, false).
		And(builder.NotIn("pull_request.id", builder.Select("pull_request_id").From("stack_branch_claim"))).And(cond).
		Desc("pull_request.index", "pull_request.id")
	if limit > 0 {
		sess.Limit(limit)
	}
	if err := sess.Find(&prs); err != nil {
		return nil, err
	}
	_, err := prs.LoadIssues(ctx)
	return prs, err
}

// AdvanceStackRevision reserves a structural edit inside the caller's transaction.
func AdvanceStackRevision(ctx context.Context, id, revision int64) error {
	affected, err := db.GetEngine(ctx).Where("id = ? AND revision = ? AND active_operation_id = 0 AND state = ?", id, revision, StackStateOpen).Cols("revision").Update(&PullRequestStack{Revision: revision + 1})
	if err != nil {
		return err
	}
	if affected != 1 {
		return ErrStackRevision
	}
	return nil
}
