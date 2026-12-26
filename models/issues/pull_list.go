// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues

import (
	"context"
	"fmt"
	"strings"

	"gitea.dev/models/db"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// PullRequestsOptions holds the options for PRs
type PullRequestsOptions struct {
	db.ListOptions
	IsClosed    optional.Option[bool]
	SortType    string
	Labels      []int64
	MilestoneID int64
	PosterID    int64
	BaseBranch  string
	HeadRepoIDs []int64
	HeadBranch  string
}

func listPullRequestStatement(ctx context.Context, baseRepoID int64, opts *PullRequestsOptions) db.Session {
	sess := db.GetEngine(ctx).Where("pull_request.base_repo_id=?", baseRepoID)

	if opts.BaseBranch != "" {
		sess.And("pull_request.base_branch=?", opts.BaseBranch)
	}
	if len(opts.HeadRepoIDs) > 0 {
		sess.In("pull_request.head_repo_id", opts.HeadRepoIDs).And("pull_request.head_branch=?", opts.HeadBranch)
	}

	sess.Join("INNER", "issue", "pull_request.issue_id = issue.id")
	if opts.IsClosed.Has() {
		sess.And("issue.is_closed=?", opts.IsClosed.Value())
	}

	if len(opts.Labels) > 0 {
		// no join, it repeats a PR per matching label
		sess.And(builder.Exists(builder.Select("1").From("issue_label").Where(builder.Expr("issue_label.issue_id = issue.id").And(builder.In("issue_label.label_id", opts.Labels)))))
	}

	if opts.MilestoneID > 0 {
		sess.And("issue.milestone_id=?", opts.MilestoneID)
	}

	if opts.PosterID > 0 {
		sess.And("issue.poster_id=?", opts.PosterID)
	}

	return sess
}

// FindPullRequestHeadRepos returns the owner's repositories, optionally only the named one, with pull requests from the branch
func FindPullRequestHeadRepos(ctx context.Context, baseRepoID int64, ownerName, repoName, branch string) (repos []*repo_model.Repository, err error) {
	sess := db.GetEngine(ctx).Table("repository").Select("repository.*").
		Join("INNER", "`user`", "`user`.id = repository.owner_id").
		Where("`user`.lower_name = ?", strings.ToLower(ownerName)).
		And("EXISTS (SELECT 1 FROM pull_request WHERE head_repo_id = repository.id AND base_repo_id = ? AND head_branch = ?)", baseRepoID, branch)
	if repoName != "" {
		sess.And("repository.lower_name = ?", strings.ToLower(repoName))
	}
	return repos, sess.Find(&repos)
}

func unmergedPullRequestsByHead(ctx context.Context, repoID int64, branch string) db.Session {
	return db.GetEngine(ctx).Table(new(PullRequest)).
		Join("INNER", "issue", "issue.id = pull_request.issue_id").
		Where("head_repo_id = ? AND head_branch = ? AND has_merged = ? AND issue.is_closed = ? AND flow = ?", repoID, branch, false, false, PullRequestFlowGithub)
}

// GetUnmergedPullRequestsByHeadInfo returns all pull requests that are open and has not been merged
func GetUnmergedPullRequestsByHeadInfo(ctx context.Context, repoID int64, branch string) (PullRequestList, error) {
	prs := make([]*PullRequest, 0, 2)
	return prs, unmergedPullRequestsByHead(ctx, repoID, branch).OrderBy("pull_request.id").Find(&prs) // a stable order, AddTestPullRequestTask locks them in it
}

// CanMaintainerWriteToBranch check whether user is a maintainer and could write to the branch
func CanMaintainerWriteToBranch(ctx context.Context, headPerm access_model.Permission, headBranch string, doer *user_model.User) bool {
	can, err := canMaintainerWriteToBranch(ctx, headPerm, headBranch, doer)
	if err != nil {
		log.Error("CanMaintainerWriteToBranch: %v", err)
		return false
	}
	return can
}

func canMaintainerWriteToBranch(ctx context.Context, headPerm access_model.Permission, headBranch string, doer *user_model.User) (bool, error) {
	if headPerm.CanWrite(unit.TypeCode) {
		return true, nil
	}

	// the code below depends on units to get the repository ID, not ideal but just keep it for now
	firstUnitRepoID := headPerm.GetFirstUnitRepoID()
	if firstUnitRepoID == 0 {
		return false, nil
	}

	prs, err := GetUnmergedPullRequestsByHeadInfo(ctx, firstUnitRepoID, headBranch)
	if err != nil {
		return false, err
	}
	if _, err := prs.LoadIssues(ctx); err != nil {
		return false, err
	}
	for _, pr := range prs {
		if !pr.AllowMaintainerEdit {
			continue
		}

		// check the PR's poster's permissions
		// If a "reader" poster created the PR in base repo from head repo, even if it is allowed to be edited by maintainers,
		// the maintainers should not be allowed to write, because they don't really have "write" permission in the head repo
		if err := pr.Issue.LoadPoster(ctx); err != nil {
			return false, err
		}
		if err := pr.LoadHeadRepo(ctx); err != nil {
			return false, err
		}
		posterHeadPerm, err := access_model.GetIndividualUserRepoPermission(ctx, pr.HeadRepo, pr.Issue.Poster)
		if err != nil {
			return false, err
		}
		if !posterHeadPerm.CanWrite(unit.TypeCode) {
			continue
		}

		// check the doer's permission
		// Only allow the doer to edit the PR if they have write access to the base repository
		if err := pr.LoadBaseRepo(ctx); err != nil {
			return false, err
		}
		doerBasePerm, err := access_model.GetIndividualUserRepoPermission(ctx, pr.BaseRepo, doer)
		if err != nil {
			return false, err
		}
		if doerBasePerm.CanWrite(unit.TypeCode) {
			return true, nil
		}
	}
	return false, nil
}

// HasUnmergedPullRequestsByHeadInfo checks if there are open and not merged pull request
// by given head information (repo and branch)
func HasUnmergedPullRequestsByHeadInfo(ctx context.Context, repoID int64, branch string) (bool, error) {
	return unmergedPullRequestsByHead(ctx, repoID, branch).Exist()
}

var ErrQueuedPullHead = util.ErrorWrapTranslatable(util.ErrPermissionDenied, "repo.pulls.merge_queue.cannot_update_head")

func CheckBranchNotQueuedForMerge(ctx context.Context, repoID int64, branch string) error {
	queued, err := unmergedPullRequestsByHead(ctx, repoID, branch).
		Join("INNER", "pull_merge_queue_entry", "pull_merge_queue_entry.pull_id = pull_request.id").
		Exist()
	return util.Iif(queued, ErrQueuedPullHead, err)
}

// GetUnmergedPullRequestsByBaseInfo returns all pull requests that are open and has not been merged
// by given base information (repo and branch).
func GetUnmergedPullRequestsByBaseInfo(ctx context.Context, repoID int64, branch string) (PullRequestList, error) {
	prs := make([]*PullRequest, 0, 2)
	return prs, db.GetEngine(ctx).
		Where("base_repo_id=? AND base_branch=? AND has_merged=? AND issue.is_closed=?",
			repoID, branch, false, false).
		OrderBy("issue.updated_unix DESC").
		Join("INNER", "issue", "issue.id=pull_request.issue_id").
		Find(&prs)
}

// GetPullRequestIDsByCheckStatus returns all pull requests according the special checking status.
func GetPullRequestIDsByCheckStatus(ctx context.Context, status PullRequestStatus) ([]int64, error) {
	prs := make([]int64, 0, 10)
	return prs, db.GetEngine(ctx).Table("pull_request").
		Where("status=?", status).
		Cols("pull_request.id").
		Find(&prs)
}

func GetInterruptedPullRequestIDs(ctx context.Context) ([]int64, error) {
	prs := make([]int64, 0, 10)
	return prs, db.GetEngine(ctx).Table("pull_request").
		Where("merged_commit_id <> '' AND has_merged = ? AND merged_unix >= ?", false, timeutil.TimeStampNow()-24*3600).
		Cols("pull_request.id").
		Find(&prs)
}

// PullRequests returns all pull requests for a base Repo by the given conditions
func PullRequests(ctx context.Context, baseRepoID int64, opts *PullRequestsOptions) (PullRequestList, int64, error) {
	if opts.Page <= 0 {
		opts.Page = 1
	}

	countSession := listPullRequestStatement(ctx, baseRepoID, opts)
	maxResults, err := countSession.Count(new(PullRequest))
	if err != nil {
		log.Error("Count PRs: %v", err)
		return nil, maxResults, err
	}

	findSession := listPullRequestStatement(ctx, baseRepoID, opts)
	applySorts(findSession, opts.SortType, 0)
	db.SetSessionPagination(findSession, opts)
	prs := make([]*PullRequest, 0, opts.PageSize)
	found := findSession.Find(&prs)
	return prs, maxResults, found
}

// PullRequestList defines a list of pull requests
type PullRequestList []*PullRequest

func (prs PullRequestList) getRepositoryIDs() []int64 {
	repoIDs := make(container.Set[int64])
	for _, pr := range prs {
		if pr.BaseRepo == nil && pr.BaseRepoID > 0 {
			repoIDs.Add(pr.BaseRepoID)
		}
		if pr.HeadRepo == nil && pr.HeadRepoID > 0 {
			repoIDs.Add(pr.HeadRepoID)
		}
	}
	return repoIDs.Values()
}

func (prs PullRequestList) SetBaseRepo(baseRepo *repo_model.Repository) {
	for _, pr := range prs {
		if pr.BaseRepo == nil {
			pr.BaseRepo = baseRepo
		}
	}
}

func (prs PullRequestList) SetHeadRepo(headRepo *repo_model.Repository) {
	for _, pr := range prs {
		if pr.HeadRepo == nil {
			pr.HeadRepo = headRepo
			pr.isHeadRepoLoaded = true
		}
	}
}

func (prs PullRequestList) LoadRepositories(ctx context.Context) error {
	repoIDs := prs.getRepositoryIDs()
	reposMap := make(map[int64]*repo_model.Repository, len(repoIDs))
	if err := db.GetEngine(ctx).
		In("id", repoIDs).
		Find(&reposMap); err != nil {
		return fmt.Errorf("find repos: %w", err)
	}
	for _, pr := range prs {
		if pr.BaseRepo == nil {
			pr.BaseRepo = reposMap[pr.BaseRepoID]
		}
		if pr.HeadRepo == nil {
			pr.HeadRepo = reposMap[pr.HeadRepoID]
			pr.isHeadRepoLoaded = true
		}
	}
	return nil
}

func (prs PullRequestList) LoadAttributes(ctx context.Context) error {
	if _, err := prs.LoadIssues(ctx); err != nil {
		return err
	}
	return nil
}

func (prs PullRequestList) LoadIssues(ctx context.Context) (IssueList, error) {
	if len(prs) == 0 {
		return nil, nil
	}

	// Load issues which are not loaded
	issueIDs := container.FilterSlice(prs, func(pr *PullRequest) (int64, bool) {
		return pr.IssueID, pr.Issue == nil && pr.IssueID > 0
	})
	issues := make(map[int64]*Issue, len(issueIDs))
	if err := db.GetEngine(ctx).
		In("id", issueIDs).
		Find(&issues); err != nil {
		return nil, fmt.Errorf("find issues: %w", err)
	}

	issueList := make(IssueList, 0, len(prs))
	for _, pr := range prs {
		if pr.Issue == nil {
			pr.Issue = issues[pr.IssueID]
			/*
				Old code:
				pr.Issue.PullRequest = pr // panic here means issueIDs and prs are not in sync

				It's worth panic because it's almost impossible to happen under normal use.
				But in integration testing, an asynchronous task could read a database that has been reset.
				So returning an error would make more sense, let the caller has a choice to ignore it.
			*/
			if pr.Issue == nil {
				return nil, fmt.Errorf("issues and prs may be not in sync: cannot find issue %v for pr %v: %w", pr.IssueID, pr.ID, util.ErrNotExist)
			}
		}
		pr.Issue.PullRequest = pr
		if pr.Issue.Repo == nil {
			pr.Issue.Repo = pr.BaseRepo
		}
		issueList = append(issueList, pr.Issue)
	}
	return issueList, nil
}

// GetIssueIDs returns all issue ids
func (prs PullRequestList) GetIssueIDs() []int64 {
	return container.FilterSlice(prs, func(pr *PullRequest) (int64, bool) {
		return pr.IssueID, pr.IssueID > 0
	})
}

func (prs PullRequestList) LoadReviewCommentsCounts(ctx context.Context) (map[int64]int, error) {
	issueIDs := prs.GetIssueIDs()
	countsMap := make(map[int64]int, len(issueIDs))
	counts := make([]struct {
		IssueID int64
		Count   int
	}, 0, len(issueIDs))
	if err := db.GetEngine(ctx).Select("issue_id, count(*) as count").
		Table("comment").In("issue_id", issueIDs).And("type = ?", CommentTypeReview).
		GroupBy("issue_id").Find(&counts); err != nil {
		return nil, err
	}
	for _, c := range counts {
		countsMap[c.IssueID] = c.Count
	}
	return countsMap, nil
}

func (prs PullRequestList) LoadReviews(ctx context.Context) (ReviewList, error) {
	issueIDs := prs.GetIssueIDs()
	reviews := make([]*Review, 0, len(issueIDs))

	subQuery := builder.Select("max(id) as id").
		From("review").
		Where(builder.In("issue_id", issueIDs)).
		And(builder.In("`type`", ReviewTypeApprove, ReviewTypeReject, ReviewTypeRequest)).
		And(builder.Eq{
			"dismissed":          false,
			"original_author_id": 0,
			"reviewer_team_id":   0,
		}).
		GroupBy("issue_id, reviewer_id")
	// Get latest review of each reviewer, sorted in order they were made. Joined because MySQL scans all reviews for "id IN (subquery)", xorm aliases the subquery "review".
	if err := db.GetEngine(ctx).Table("review").Alias("latest").Join("INNER", subQuery, "latest.id = review.id").OrderBy("latest.updated_unix ASC").Find(&reviews); err != nil {
		return nil, err
	}

	teamReviewRequests := make([]*Review, 0, 5)
	subQueryTeam := builder.Select("max(id) as id").
		From("review").
		Where(builder.In("issue_id", issueIDs)).
		And(builder.Eq{
			"original_author_id": 0,
		}).And(builder.Neq{
		"reviewer_team_id": 0,
	}).
		GroupBy("issue_id, reviewer_team_id")
	if err := db.GetEngine(ctx).Table("review").Alias("latest").Join("INNER", subQueryTeam, "latest.id = review.id").OrderBy("latest.updated_unix ASC").Find(&teamReviewRequests); err != nil {
		return nil, err
	}

	if len(teamReviewRequests) > 0 {
		reviews = append(reviews, teamReviewRequests...)
	}

	return reviews, nil
}

// HasMergedPullRequestInRepo returns whether the user(poster) has merged pull-request in the repo
func HasMergedPullRequestInRepo(ctx context.Context, repoID, posterID int64) (bool, error) {
	return HasMergedPullRequestInRepoBefore(ctx, repoID, posterID, 0, 0)
}

// HasMergedPullRequestInRepoBefore returns whether the user has a merged PR before a timestamp (0 = no limit)
func HasMergedPullRequestInRepoBefore(ctx context.Context, repoID, posterID int64, beforeUnix timeutil.TimeStamp, excludePullID int64) (bool, error) {
	sess := db.GetEngine(ctx).
		Join("INNER", "pull_request", "pull_request.issue_id = issue.id").
		Where("repo_id=?", repoID).
		And("poster_id=?", posterID).
		And("is_pull=?", true).
		And("pull_request.has_merged=?", true)

	if beforeUnix > 0 {
		sess.And("pull_request.merged_unix < ?", beforeUnix)
	}
	if excludePullID > 0 {
		sess.And("pull_request.id != ?", excludePullID)
	}

	return sess.
		Select("issue.id").
		Limit(1).
		Get(new(Issue))
}

// GetPullRequestByIssueIDs returns all pull requests by issue ids
func GetPullRequestByIssueIDs(ctx context.Context, issueIDs []int64) (PullRequestList, error) {
	prs := make([]*PullRequest, 0, len(issueIDs))
	return prs, db.GetEngine(ctx).
		Where("issue_id > 0").
		In("issue_id", issueIDs).
		Find(&prs)
}

type MergeQueueMerge struct {
	MergedUnix timeutil.TimeStamp
	QueuedUnix timeutil.TimeStamp
}

func FindMergeQueueMerges(ctx context.Context, repoID int64, branch string, since timeutil.TimeStamp) ([]MergeQueueMerge, error) {
	var merges []MergeQueueMerge
	return merges, db.GetEngine(ctx).Table("pull_request").
		Select("pull_request.merged_unix, MAX(comment.created_unix) AS queued_unix").
		Join("INNER", "comment", "comment.issue_id = pull_request.issue_id AND comment.type = ? AND comment.created_unix <= pull_request.merged_unix", CommentTypePRAddedToMergeQueue).
		Where(builder.Eq{"pull_request.base_repo_id": repoID, "pull_request.base_branch": branch, "pull_request.has_merged": true}.And(builder.Gte{"pull_request.merged_unix": since})).
		And("NOT EXISTS (SELECT 1 FROM comment removed WHERE removed.issue_id = pull_request.issue_id AND removed.type = ? AND removed.created_unix >= comment.created_unix AND removed.created_unix <= pull_request.merged_unix)", CommentTypePRRemovedFromMergeQueue).
		GroupBy("pull_request.id, pull_request.merged_unix").
		OrderBy("pull_request.merged_unix DESC").
		Find(&merges)
}
