// Copyright 2017 Gitea. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	asymkey_model "gitea.dev/models/asymkey"
	"gitea.dev/models/db"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/cachegroup"
	"gitea.dev/modules/commitstatus"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/translation"
	"gitea.dev/modules/util"
	"gitea.dev/modules/validation"

	"xorm.io/builder"
)

// CommitStatusStateMaxLength must match the size of the CommitStatus.State column
const CommitStatusStateMaxLength = 7

// CommitStatus holds a single Status of a single Commit
type CommitStatus struct {
	ID     int64                          `xorm:"pk autoincr"`
	RepoID int64                          `xorm:"UNIQUE(repo_sha_index) INDEX(repo_updated)"`
	SHA    string                         `xorm:"VARCHAR(64) NOT NULL INDEX UNIQUE(repo_sha_index)"`
	Index  int64                          `xorm:"INDEX UNIQUE(repo_sha_index)"`
	Repo   *repo_model.Repository         `xorm:"-" json:"-"`
	State  commitstatus.CommitStatusState `xorm:"VARCHAR(7) NOT NULL"`

	// TargetURL points to the commit status page reported by a CI system
	// If Gitea Actions is used, it is a relative link like "{RepoLink}/actions/runs/{RunID}/jobs{JobID}"
	TargetURL string `xorm:"TEXT"`

	Description string           `xorm:"TEXT"`
	ContextHash string           `xorm:"VARCHAR(64) index"`
	Context     string           `xorm:"TEXT"`
	Creator     *user_model.User `xorm:"-" json:"-"`
	CreatorID   int64

	CreatedUnix timeutil.TimeStamp `xorm:"INDEX created"`
	UpdatedUnix timeutil.TimeStamp `xorm:"INDEX(repo_updated) updated"`
}

func init() {
	db.RegisterModel(new(CommitStatus))
	db.RegisterModel(new(CommitStatusIndex))
}

func postgresGetCommitStatusIndex(ctx context.Context, repoID int64, sha string) (int64, error) {
	res, err := db.GetEngine(ctx).Query("INSERT INTO `commit_status_index` (repo_id, sha, max_index) "+
		"VALUES (?,?,1) ON CONFLICT (repo_id, sha) DO UPDATE SET max_index = `commit_status_index`.max_index+1 RETURNING max_index",
		repoID, sha)
	if err != nil {
		return 0, err
	}
	if len(res) == 0 {
		return 0, db.ErrGetResourceIndexFailed
	}
	return strconv.ParseInt(string(res[0]["max_index"]), 10, 64)
}

func mysqlGetCommitStatusIndex(ctx context.Context, repoID int64, sha string) (int64, error) {
	if _, err := db.GetEngine(ctx).Exec("INSERT INTO `commit_status_index` (repo_id, sha, max_index) "+
		"VALUES (?,?,1) ON DUPLICATE KEY UPDATE max_index = max_index+1",
		repoID, sha); err != nil {
		return 0, err
	}

	var idx int64
	_, err := db.GetEngine(ctx).SQL("SELECT max_index FROM `commit_status_index` WHERE repo_id = ? AND sha = ?",
		repoID, sha).Get(&idx)
	if err != nil {
		return 0, err
	}
	if idx == 0 {
		return 0, errors.New("cannot get the correct index")
	}
	return idx, nil
}

func mssqlGetCommitStatusIndex(ctx context.Context, repoID int64, sha string) (int64, error) {
	if _, err := db.GetEngine(ctx).Exec(`
MERGE INTO commit_status_index WITH (HOLDLOCK) AS target
USING (SELECT ? AS repo_id, ? AS sha) AS source
(repo_id, sha)
ON target.repo_id = source.repo_id AND target.sha = source.sha
WHEN MATCHED
	THEN UPDATE
			SET max_index = max_index + 1
WHEN NOT MATCHED
	THEN INSERT (repo_id, sha, max_index)
			VALUES (?, ?, 1);
`, repoID, sha, repoID, sha); err != nil {
		return 0, err
	}

	var idx int64
	_, err := db.GetEngine(ctx).SQL("SELECT max_index FROM `commit_status_index` WHERE repo_id = ? AND sha = ?",
		repoID, sha).Get(&idx)
	if err != nil {
		return 0, err
	}
	if idx == 0 {
		return 0, errors.New("cannot get the correct index")
	}
	return idx, nil
}

// GetNextCommitStatusIndex retried 3 times to generate a resource index
func GetNextCommitStatusIndex(ctx context.Context, repoID int64, sha string) (int64, error) {
	_, err := git.NewIDFromString(sha)
	if err != nil {
		return 0, util.NewInvalidArgumentErrorf("invalid sha: %v", err)
	}

	switch {
	case setting.Database.Type.IsPostgreSQL():
		return postgresGetCommitStatusIndex(ctx, repoID, sha)
	case setting.Database.Type.IsMySQL():
		return mysqlGetCommitStatusIndex(ctx, repoID, sha)
	case setting.Database.Type.IsMSSQL():
		return mssqlGetCommitStatusIndex(ctx, repoID, sha)
	}

	e := db.GetEngine(ctx)

	// try to update the max_index to next value, and acquire the write-lock for the record
	res, err := e.Exec("UPDATE `commit_status_index` SET max_index=max_index+1 WHERE repo_id=? AND sha=?", repoID, sha)
	if err != nil {
		return 0, fmt.Errorf("update failed: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if affected == 0 {
		// this slow path is only for the first time of creating a resource index
		_, errIns := e.Exec("INSERT INTO `commit_status_index` (repo_id, sha, max_index) VALUES (?, ?, 0)", repoID, sha)
		res, err = e.Exec("UPDATE `commit_status_index` SET max_index=max_index+1 WHERE repo_id=? AND sha=?", repoID, sha)
		if err != nil {
			return 0, fmt.Errorf("update2 failed: %w", err)
		}
		affected, err = res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("RowsAffected failed: %w", err)
		}
		// if the update still can not update any records, the record must not exist and there must be some errors (insert error)
		if affected == 0 {
			if errIns == nil {
				return 0, errors.New("impossible error when GetNextCommitStatusIndex, insert and update both succeeded but no record is updated")
			}
			return 0, fmt.Errorf("insert failed: %w", errIns)
		}
	}

	// now, the new index is in database (protected by the transaction and write-lock)
	var newIdx int64
	has, err := e.SQL("SELECT max_index FROM `commit_status_index` WHERE repo_id=? AND sha=?", repoID, sha).Get(&newIdx)
	if err != nil {
		return 0, fmt.Errorf("select failed: %w", err)
	}
	if !has {
		return 0, errors.New("impossible error when GetNextCommitStatusIndex, upsert succeeded but no record can be selected")
	}
	return newIdx, nil
}

func (status *CommitStatus) loadRepository(ctx context.Context) (err error) {
	if status.Repo == nil {
		status.Repo, err = cache.GetWithContextCache(ctx, cachegroup.Repository, status.RepoID, repo_model.GetRepositoryByID)
		if err != nil {
			return fmt.Errorf("getRepositoryByID [%d]: %w", status.RepoID, err)
		}
	}
	return nil
}

func (status *CommitStatus) loadCreator(ctx context.Context) (err error) {
	if status.Creator == nil && status.CreatorID > 0 {
		status.Creator, err = user_model.GetUserByID(ctx, status.CreatorID)
		if err != nil {
			return fmt.Errorf("getUserByID [%d]: %w", status.CreatorID, err)
		}
	}
	return nil
}

func (status *CommitStatus) loadAttributes(ctx context.Context) (err error) {
	if err := status.loadRepository(ctx); err != nil {
		return err
	}
	return status.loadCreator(ctx)
}

// APIURL returns the absolute APIURL to this commit-status.
func (status *CommitStatus) APIURL(ctx context.Context) string {
	_ = status.loadAttributes(ctx)
	return status.Repo.APIURL() + "/statuses/" + url.PathEscape(status.SHA)
}

// LocaleString returns the locale string name of the Status
func (status *CommitStatus) LocaleString(lang translation.Locale) string {
	return lang.TrString("repo.commitstatus." + status.State.String())
}

// hideActionsURL set `TargetURL` to an empty string if the status comes from Gitea Actions
func (status *CommitStatus) hideActionsURL(ctx context.Context) {
	if _, ok := status.cutTargetURLGiteaActionsPrefix(ctx); ok {
		status.TargetURL = ""
	}
}

func (status *CommitStatus) cutTargetURLGiteaActionsPrefix(ctx context.Context) (string, bool) {
	if status.RepoID == 0 {
		return "", false
	}

	if err := status.loadRepository(ctx); err != nil {
		log.Error("loadRepository: %v", err)
		return "", false
	}

	prefix := status.Repo.Link() + "/actions"
	return strings.CutPrefix(status.TargetURL, prefix)
}

// ParseGiteaActionsTargetURL parses the commit status target URL as Gitea Actions link
func (status *CommitStatus) ParseGiteaActionsTargetURL(ctx context.Context) (runID, jobID int64, ok bool) {
	s, ok := status.cutTargetURLGiteaActionsPrefix(ctx)
	if !ok {
		return 0, 0, false
	}

	parts := strings.Split(s, "/") // expect: /runs/{runID}/jobs/{jobID}
	if len(parts) < 5 || parts[1] != "runs" || parts[3] != "jobs" {
		return 0, 0, false
	}

	runID, err1 := strconv.ParseInt(parts[2], 10, 64)
	jobID, err2 := strconv.ParseInt(parts[4], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return runID, jobID, true
}

// IsWorkflowDispatchStatus reports a status of a workflow_dispatch run, which doesn't count for pull requests
func IsWorkflowDispatchStatus(status *CommitStatus) bool {
	return status.CreatorID == user_model.ActionsUserID && strings.HasSuffix(status.Context, " (workflow_dispatch)")
}

func sanitizeTargetURL(targetURL *string) {
	if !validation.IsValidLinkURL(*targetURL) {
		*targetURL = "" // stored values may predate the validation
	}
}

func (status *CommitStatus) AfterLoad() {
	sanitizeTargetURL(&status.TargetURL)
}

// CalcCommitStatus combines the statuses and links to one with the same result
func CalcCommitStatus(statuses []*CommitStatus) *CommitStatus {
	if len(statuses) == 0 {
		return nil
	}

	states := make(commitstatus.CommitStatusStates, 0, len(statuses))
	for _, status := range statuses {
		states = append(states, status.State)
	}

	state := states.Combine()
	targetURL := ""
	for _, status := range slices.Backward(statuses) {
		if status.TargetURL == "" {
			continue
		}
		if status.State == state {
			targetURL = status.TargetURL
			break
		}
		// fall back to e.g. "warning" for "failure" or "skipped" for "success"
		if targetURL == "" && (commitstatus.CommitStatusStates{status.State}).Combine() == state {
			targetURL = status.TargetURL
		}
	}

	return &CommitStatus{
		RepoID:    statuses[0].RepoID,
		SHA:       statuses[0].SHA,
		State:     state,
		TargetURL: targetURL,
	}
}

// CommitStatusOptions holds the options for query commit statuses
type CommitStatusOptions struct {
	db.ListOptions
	RepoID   int64
	SHA      string
	State    string
	SortType string
}

func (opts *CommitStatusOptions) ToConds() builder.Cond {
	var cond builder.Cond = builder.Eq{
		"repo_id": opts.RepoID,
		"sha":     opts.SHA,
	}

	switch opts.State {
	case "pending", "success", "error", "failure", "warning":
		cond = cond.And(builder.Eq{
			"state": opts.State,
		})
	}

	return cond
}

func (opts *CommitStatusOptions) ToOrders() string {
	switch opts.SortType {
	case "oldest":
		return "created_unix ASC, `index` ASC"
	case "recentupdate":
		return "updated_unix DESC, `index` DESC"
	case "leastupdate":
		return "updated_unix ASC, `index` ASC"
	case "leastindex":
		return "`index` DESC"
	case "highestindex":
		return "`index` ASC"
	default:
		return "created_unix DESC, `index` DESC" // timestamps have 1s resolution, `index` keeps paging stable
	}
}

// CommitStatusIndex represents a table for commit status index
type CommitStatusIndex struct {
	ID       int64
	RepoID   int64  `xorm:"unique(repo_sha)"`
	SHA      string `xorm:"unique(repo_sha)"`
	MaxIndex int64  `xorm:"index"`
}

func makeRepoCommitQuery(ctx context.Context, repoID int64, sha string) db.Session {
	return db.GetEngine(ctx).Table(&CommitStatus{}).
		Where("repo_id = ?", repoID).And("sha = ?", sha)
}

// GetLatestCommitStatus returns all statuses with a unique context for a given commit.
func GetLatestCommitStatus(ctx context.Context, repoID int64, sha string, listOptions db.ListOptions) ([]*CommitStatus, error) {
	indices := make([]int64, 0, 10)
	sess := makeRepoCommitQuery(ctx, repoID, sha)
	sess.Select("max( `index` ) as `index`").GroupBy("context_hash").OrderBy("max( `index` ) desc")
	if !listOptions.IsListAll() {
		db.SetSessionPagination(sess, &listOptions)
	}
	if err := sess.Find(&indices); err != nil {
		return nil, err
	}
	statuses := make([]*CommitStatus, 0, len(indices))
	if len(indices) == 0 {
		return statuses, nil
	}
	err := makeRepoCommitQuery(ctx, repoID, sha).And(builder.In("`index`", indices)).Find(&statuses)
	return statuses, err
}

func CountLatestCommitStatus(ctx context.Context, repoID int64, sha string) (int64, error) {
	return makeRepoCommitQuery(ctx, repoID, sha).
		Select("count(context_hash)").
		GroupBy("context_hash").
		Count()
}

// GetLatestCommitStatusForPairs returns all statuses with a unique context for a given list of repo-sha pairs
func GetLatestCommitStatusForPairs(ctx context.Context, repoSHAs []RepoSHA) (map[int64][]*CommitStatus, error) {
	type result struct {
		Index  int64
		RepoID int64
		SHA    string
	}

	results := make([]result, 0, len(repoSHAs))

	getBase := func() db.Session {
		return db.GetEngine(ctx).Table(&CommitStatus{})
	}

	// Create a disjunction of conditions for each repoID and SHA pair
	conds := make([]builder.Cond, 0, len(repoSHAs))
	for _, repoSHA := range repoSHAs {
		conds = append(conds, builder.Eq{"repo_id": repoSHA.RepoID, "sha": repoSHA.SHA})
	}
	sess := getBase().Where(builder.Or(conds...)).
		Select("max( `index` ) as `index`, repo_id, sha").
		GroupBy("context_hash, repo_id, sha").OrderBy("max( `index` ) desc")

	err := sess.Find(&results)
	if err != nil {
		return nil, err
	}

	repoStatuses := make(map[int64][]*CommitStatus)

	if len(results) > 0 {
		statuses := make([]*CommitStatus, 0, len(results))

		conds = make([]builder.Cond, 0, len(results))
		for _, result := range results {
			cond := builder.Eq{
				"`index`": result.Index,
				"repo_id": result.RepoID,
				"sha":     result.SHA,
			}
			conds = append(conds, cond)
		}
		err = getBase().Where(builder.Or(conds...)).Find(&statuses)
		if err != nil {
			return nil, err
		}

		// Group the statuses by repo ID
		for _, status := range statuses {
			repoStatuses[status.RepoID] = append(repoStatuses[status.RepoID], status)
		}
	}

	return repoStatuses, nil
}

// GetLatestCommitStatusForRepoCommitIDs returns the commit statuses with a unique context for a given list of repo-sha pairs
// If the provided commit IDs are too many, only the first part and the last part of the commit IDs will be queried.
func GetLatestCommitStatusForRepoCommitIDs(ctx context.Context, repoID int64, allCommitIDs []string) (map[string][]*CommitStatus, error) {
	const maxCommitIDs = 500
	const maxBatchSize = 200
	queryCommitIDs := allCommitIDs
	if len(allCommitIDs) > maxCommitIDs {
		// The commit IDs are usually from "commits list" or "compare" page (create a PR or compare commits), nobody can read so many commits at once.
		// The commit IDs are usually sorted by time, so we can take the first half and the last half of the commit IDs to get the latest statuses.
		log.Warn("GetLatestCommitStatusForRepoCommitIDs: too many commit IDs (%d) for repo %d, truncating to %d", len(allCommitIDs), repoID, maxCommitIDs)
		queryCommitIDs = allCommitIDs[:maxCommitIDs/2]
		queryCommitIDs = append(queryCommitIDs, allCommitIDs[len(allCommitIDs)-maxCommitIDs/2:]...)
	}

	baseSql := func() db.Session {
		return db.GetEngine(ctx).Table(&CommitStatus{}).Where("repo_id = ?", repoID)
	}

	type shaMaxIndexResult struct {
		Index int64
		SHA   string
	}
	shaMaxIndexResults := make([]*shaMaxIndexResult, 0, len(allCommitIDs))
	err := baseSql().And(builder.In("sha", queryCommitIDs)).
		Select("max(`index`) as `index`, sha").
		GroupBy("context_hash, sha").
		Find(&shaMaxIndexResults)
	if err != nil {
		return nil, err
	}

	repoStatuses := make(map[string][]*CommitStatus)
	for chunk := range slices.Chunk(shaMaxIndexResults, maxBatchSize) {
		statuses := make([]*CommitStatus, 0, len(chunk))
		condIndexSha := make([]builder.Cond, 0, len(chunk))
		for _, res := range chunk {
			condIndexSha = append(condIndexSha, builder.Eq{"`index`": res.Index, "sha": res.SHA})
		}
		err = baseSql().And(builder.Or(condIndexSha...)).Find(&statuses)
		if err != nil {
			return nil, err
		}
		for _, status := range statuses {
			repoStatuses[status.SHA] = append(repoStatuses[status.SHA], status)
		}
	}

	return repoStatuses, nil
}

// FindRepoRecentCommitStatusContexts returns repository's recent commit status contexts
func FindRepoRecentCommitStatusContexts(ctx context.Context, repoID int64, before time.Duration) ([]string, error) {
	start := timeutil.TimeStampNow().AddDuration(-before)

	var contexts []string
	if err := db.GetEngine(ctx).Table("commit_status").
		Where("repo_id = ?", repoID).And("updated_unix >= ?", start).
		Cols("context").Distinct().Find(&contexts); err != nil {
		return nil, err
	}

	return contexts, nil
}

// NewCommitStatusOptions holds options for creating a CommitStatus
type NewCommitStatusOptions struct {
	Repo         *repo_model.Repository
	Creator      *user_model.User
	SHA          git.ObjectID
	CommitStatus *CommitStatus
}

// NewCommitStatus save commit statuses into database
func NewCommitStatus(ctx context.Context, opts NewCommitStatusOptions) error {
	if opts.Repo == nil {
		return fmt.Errorf("NewCommitStatus[nil, %s]: no repository specified", opts.SHA)
	}

	if opts.Creator == nil {
		return fmt.Errorf("NewCommitStatus[%s, %s]: no user specified", opts.Repo.FullName(), opts.SHA)
	}

	return db.WithTx(ctx, func(ctx context.Context) error {
		// Get the next Status Index
		idx, err := GetNextCommitStatusIndex(ctx, opts.Repo.ID, opts.SHA.String())
		if err != nil {
			return fmt.Errorf("generate commit status index failed: %w", err)
		}

		opts.CommitStatus.Description = strings.TrimSpace(opts.CommitStatus.Description)
		opts.CommitStatus.Context = strings.TrimSpace(opts.CommitStatus.Context)
		opts.CommitStatus.TargetURL = strings.TrimSpace(opts.CommitStatus.TargetURL)
		opts.CommitStatus.ContextHash = strings.TrimSpace(opts.CommitStatus.ContextHash)
		opts.CommitStatus.SHA = opts.SHA.String()
		opts.CommitStatus.CreatorID = opts.Creator.ID
		opts.CommitStatus.RepoID = opts.Repo.ID
		opts.CommitStatus.Index = idx
		log.Debug("NewCommitStatus[%s, %s]: %d", opts.Repo.FullName(), opts.SHA, opts.CommitStatus.Index)

		// Callers may pre-compute a ContextHash to keep entries that share a
		// human-readable Context separated (e.g. two workflow files with the
		// same `name:` — issue #35699). Only derive from Context when unset.
		if opts.CommitStatus.ContextHash == "" {
			opts.CommitStatus.ContextHash = HashCommitStatusContext(opts.CommitStatus.Context)
		}

		// Insert new CommitStatus
		if err = db.Insert(ctx, opts.CommitStatus); err != nil {
			return fmt.Errorf("insert CommitStatus[%s, %s]: %w", opts.Repo.FullName(), opts.SHA, err)
		}

		return nil
	})
}

// SignCommitWithStatuses represents a commit with validation of signature and status state.
type SignCommitWithStatuses struct {
	Status   *CommitStatus
	Statuses []*CommitStatus
	*asymkey_model.SignCommit
}

// HashCommitStatusContext returns the sha1 hash used to dedupe commit statuses
// by Context. Callers that need to keep statuses with the same display Context
// separated (e.g. distinct workflow files sharing a `name:`) can mix extra
// disambiguating data into the input.
func HashCommitStatusContext(context string) string {
	return fmt.Sprintf("%x", sha1.Sum([]byte(context)))
}

// CommitStatusesApplyDoerPermission hides the Gitea Actions url of every status whose repository
// the doer cannot read the Actions unit of, so the "Details" link does not lead to a 404.
func CommitStatusesApplyDoerPermission(ctx context.Context, doer *user_model.User, statuses []*CommitStatus) {
	for _, status := range statuses {
		if status != nil && !statusRepoCanReadActions(ctx, doer, status) {
			status.hideActionsURL(ctx)
		}
	}
}

// SignCommitsApplyDoerPermission is CommitStatusesApplyDoerPermission for a list of commits.
func SignCommitsApplyDoerPermission(ctx context.Context, doer *user_model.User, commits []*SignCommitWithStatuses) {
	var statuses []*CommitStatus
	for _, commit := range commits {
		statuses = append(statuses, commit.Status)
		statuses = append(statuses, commit.Statuses...)
	}
	CommitStatusesApplyDoerPermission(ctx, doer, statuses)
}

func statusRepoCanReadActions(ctx context.Context, doer *user_model.User, status *CommitStatus) bool {
	if err := status.loadRepository(ctx); err != nil {
		log.Error("loadRepository: %v", err)
		return false
	}
	perm, err := cache.GetWithContextCache(ctx, cachegroup.RepoUserPermission, access_model.RepoUserPermissionCacheKey(status.RepoID, doer),
		func(ctx context.Context, _key string) (access_model.Permission, error) {
			return access_model.GetDoerRepoPermission(ctx, status.Repo, doer)
		},
	)
	if err != nil {
		log.Error("GetDoerRepoPermission[%d]: %v", status.RepoID, err)
		return false
	}
	return perm.CanRead(unit.TypeActions)
}
