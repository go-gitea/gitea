// Copyright 2019 The Gitea Authors. All rights reserved.
// Copyright 2018 Jonas Franz. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	system_model "gitea.dev/models/system"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/egress"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	base "gitea.dev/modules/migration"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
)

// MigrateOptions is equal to base.MigrateOptions
type MigrateOptions = base.MigrateOptions

var factories []base.DownloaderFactory

// RegisterDownloaderFactory registers a downloader factory
func RegisterDownloaderFactory(factory base.DownloaderFactory) {
	factories = append(factories, factory)
}

// IsMigrateURLAllowedForService checks the URL like IsMigrateURLAllowed, and additionally rejects local paths
// unless it is a plain git migration, because other services are accessed by their remote API.
func IsMigrateURLAllowedForService(remoteURL string, serviceType structs.GitServiceType, doer *user_model.User) error {
	if serviceType != structs.PlainGitService {
		if u, err := url.Parse(remoteURL); err == nil && (u.Scheme == "file" || u.Scheme == "") {
			return &git.ErrInvalidCloneAddr{Host: remoteURL, IsProtocolInvalid: true}
		}
	}
	return IsMigrateURLAllowed(remoteURL, doer)
}

// IsMigrateURLAllowed checks if an URL is allowed to be migrated from
func IsMigrateURLAllowed(remoteURL string, doer *user_model.User) error {
	// Remote address can be HTTP/HTTPS/Git URL or local path.
	u, err := url.Parse(remoteURL)
	if err != nil {
		return &git.ErrInvalidCloneAddr{IsURLError: true, Host: remoteURL}
	}

	if u.Scheme == "file" || u.Scheme == "" {
		if !doer.CanImportLocal() {
			return &git.ErrInvalidCloneAddr{Host: "<LOCAL_FILESYSTEM>", IsPermissionDenied: true, LocalPath: true}
		}
		isAbs := filepath.IsAbs(u.Host + u.Path)
		if !isAbs {
			return &git.ErrInvalidCloneAddr{Host: "<LOCAL_FILESYSTEM>", IsInvalidPath: true, LocalPath: true}
		}
		isDir, err := util.IsDir(u.Host + u.Path)
		if err != nil {
			log.Error("Unable to check if %s is a directory: %v", u.Host+u.Path, err)
			return err
		}
		if !isDir {
			return &git.ErrInvalidCloneAddr{Host: "<LOCAL_FILESYSTEM>", IsInvalidPath: true, LocalPath: true}
		}

		return nil
	}

	if u.Scheme == "git" && u.Port() != "" && (strings.Contains(remoteURL, "%0d") || strings.Contains(remoteURL, "%0a")) {
		return &git.ErrInvalidCloneAddr{Host: u.Host, IsURLError: true}
	}

	if u.Opaque != "" || u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "git" {
		return &git.ErrInvalidCloneAddr{Host: u.Host, IsProtocolInvalid: true, IsPermissionDenied: true, IsURLError: true}
	}

	if err := egress.NewMigrationPolicy().CheckHostIPs(u); err != nil {
		return &git.ErrInvalidCloneAddr{Host: u.Hostname(), IsPermissionDenied: true}
	}
	return nil
}

// MigrateRepository migrate repository according MigrateOptions
func MigrateRepository(ctx context.Context, doer *user_model.User, ownerName string, opts base.MigrateOptions, messenger base.Messenger) (*repo_model.Repository, error) {
	err := IsMigrateURLAllowedForService(opts.CloneAddr, opts.GitServiceType, doer)
	if err != nil {
		return nil, err
	}
	if opts.LFS && len(opts.LFSEndpoint) > 0 {
		err := IsMigrateURLAllowed(opts.LFSEndpoint, doer)
		if err != nil {
			return nil, err
		}
	}
	downloader, err := newDownloader(ctx, ownerName, opts)
	if err != nil {
		return nil, err
	}

	uploader := NewGiteaLocalUploader(ctx, doer, ownerName, opts.RepoName)
	uploader.gitServiceType = opts.GitServiceType

	if err := migrateRepository(ctx, doer, downloader, wrapGithubIssueRecoveryUploader(uploader, downloader), opts, messenger); err != nil {
		if err1 := uploader.Rollback(); err1 != nil {
			log.Error("rollback failed: %v", err1)
		}
		noticeMsg := fmt.Sprintf("Migrate repository (%s/%s) from %s failed: %v", ownerName, opts.RepoName, util.SanitizeCredentialURLs(opts.OriginalURL), util.SanitizeErrorCredentialURLs(err))
		if err2 := system_model.CreateRepositoryNotice(noticeMsg); err2 != nil {
			log.Error("create repository notice failed: ", err2)
		}
		return nil, err
	}
	return uploader.repo, nil
}

func newDownloader(ctx context.Context, ownerName string, opts base.MigrateOptions) (base.Downloader, error) {
	var (
		downloader base.Downloader
		err        error
	)

	for _, factory := range factories {
		if factory.GitServiceType() == opts.GitServiceType {
			downloader, err = factory.New(ctx, opts)
			if err != nil {
				return nil, err
			}
			break
		}
	}

	if downloader == nil {
		opts.Wiki = true
		opts.Milestones = false
		opts.Labels = false
		opts.Releases = false
		opts.Comments = false
		opts.Issues = false
		opts.PullRequests = false
		downloader = NewPlainGitDownloader(ownerName, opts.RepoName, opts.CloneAddr)
		log.Trace("Will migrate from git: %s", opts.OriginalURL)
	}

	if setting.Migrations.MaxAttempts > 1 {
		downloader = base.NewRetryDownloader(downloader, setting.Migrations.MaxAttempts, setting.Migrations.RetryBackoff)
	}
	return downloader, nil
}

func migrateRepository(ctx context.Context, doer *user_model.User, downloader base.Downloader, uploader base.Uploader, opts base.MigrateOptions, messenger base.Messenger) error {
	if messenger == nil {
		messenger = base.NilMessenger
	}

	repo, err := downloader.GetRepoInfo(ctx)
	if err != nil {
		if !base.IsErrNotSupported(err) {
			return err
		}
		log.Info("migrating repo infos is not supported, ignored")
	}
	repo.IsPrivate = opts.Private
	repo.IsMirror = opts.Mirror
	if opts.Description != "" {
		repo.Description = opts.Description
	}
	if repo.CloneURL, err = downloader.FormatCloneURL(opts, repo.CloneURL); err != nil {
		return err
	}

	// SECURITY: If the downloader is not a RepositoryRestorer then we need to recheck the CloneURL
	if _, ok := downloader.(*RepositoryRestorer); !ok {
		// Now the clone URL can be rewritten by the downloader so we must recheck
		if err := IsMigrateURLAllowed(repo.CloneURL, doer); err != nil {
			return err
		}

		// SECURITY: Ensure that we haven't been redirected from an external to a local filesystem
		// Now we know all of these must parse
		cloneAddrURL, _ := url.Parse(opts.CloneAddr)
		cloneURL, _ := url.Parse(repo.CloneURL)

		if cloneURL.Scheme == "file" || cloneURL.Scheme == "" {
			if cloneAddrURL.Scheme != "file" && cloneAddrURL.Scheme != "" {
				return errors.New("repo info has changed from external to local filesystem")
			}
		}

		// We don't actually need to check the OriginalURL as it isn't used anywhere
	}

	log.Trace("migrating git data from %s", util.SanitizeCredentialURLs(repo.CloneURL))
	messenger("repo.migrate.migrating_git")
	if err = uploader.CreateRepo(ctx, repo, opts); err != nil {
		return err
	}
	defer uploader.Close()

	if err := migrateRepositoryMetadata(ctx, downloader, uploader, opts, messenger); err != nil {
		return err
	}
	if err := migrateRepositoryIssueData(ctx, downloader, uploader, opts, messenger); err != nil {
		return err
	}
	return uploader.Finish(ctx)
}

func migrateRepositoryMetadata(ctx context.Context, downloader base.Downloader, uploader base.Uploader, opts base.MigrateOptions, messenger base.Messenger) error {
	log.Trace("migrating topics")
	messenger("repo.migrate.migrating_topics")
	topics, err := downloader.GetTopics(ctx)
	if err != nil {
		if !base.IsErrNotSupported(err) {
			return err
		}
		log.Warn("migrating topics is not supported, ignored")
	}
	if len(topics) != 0 {
		if err := uploader.CreateTopics(ctx, topics...); err != nil {
			return err
		}
	}

	if opts.Milestones {
		log.Trace("migrating milestones")
		messenger("repo.migrate.migrating_milestones")
		if err := migrateMetadataBatches(ctx, uploader, "milestone", downloader.GetMilestones, uploader.CreateMilestones); err != nil {
			return err
		}
	}
	if opts.Labels {
		log.Trace("migrating labels")
		messenger("repo.migrate.migrating_labels")
		if err := migrateMetadataBatches(ctx, uploader, "label", downloader.GetLabels, uploader.CreateLabels); err != nil {
			return err
		}
	}
	if opts.Releases {
		log.Trace("migrating releases")
		messenger("repo.migrate.migrating_releases")
		if err := migrateMetadataBatches(ctx, uploader, "release", downloader.GetReleases, uploader.CreateReleases); err != nil {
			return err
		}
		// Once all releases (if any) are inserted, sync any remaining non-release tags
		return uploader.SyncTags(ctx)
	}
	return nil
}

func migrateMetadataBatches[T any](ctx context.Context, uploader base.Uploader, entity string,
	download func(context.Context) ([]T, error), upload func(context.Context, ...T) error,
) error {
	items, err := download(ctx)
	if err != nil {
		if !base.IsErrNotSupported(err) {
			return err
		}
		log.Warn("migrating %ss is not supported, ignored", entity)
	}
	for batch := range slices.Chunk(items, uploader.MaxBatchInsertSize(entity)) {
		if err := upload(ctx, batch...); err != nil {
			return err
		}
	}
	return nil
}

func migrateRepositoryIssueData(ctx context.Context, downloader base.Downloader, uploader base.Uploader, opts base.MigrateOptions, messenger base.Messenger) error {
	commentBatchSize := uploader.MaxBatchInsertSize("comment")
	supportAllComments := downloader.SupportGetRepoComments()
	downloadComments := func(ctx context.Context, item base.Reviewable) ([]*base.Comment, error) {
		comments, _, err := downloader.GetComments(ctx, item)
		return comments, err
	}

	issueIndexes, pullIndexes := container.Set[int64]{}, container.Set[int64]{}
	if opts.Issues {
		log.Trace("migrating issues and comments")
		messenger("repo.migrate.migrating_issues")
		if err := migrateIssuePages(ctx, "issues", issueIndexes, uploader.MaxBatchInsertSize("issue"), downloader.GetIssues, uploader.CreateIssues, func(issues []*base.Issue) error {
			if opts.Comments && !supportAllComments {
				return migrateItemChildren(ctx, "comments", issues, commentBatchSize, downloadComments, uploader.CreateComments)
			}
			return nil
		}); err != nil {
			return err
		}
	}

	if opts.PullRequests {
		log.Trace("migrating pull requests and comments")
		messenger("repo.migrate.migrating_pulls")
		if err := migrateIssuePages(ctx, "pull requests", pullIndexes, uploader.MaxBatchInsertSize("pullrequest"), downloader.GetPullRequests, uploader.CreatePullRequests, func(pulls []*base.PullRequest) error {
			if !opts.Comments {
				return nil
			}
			if !supportAllComments {
				if err := migrateItemChildren(ctx, "comments", pulls, commentBatchSize, downloadComments, uploader.CreateComments); err != nil {
					return err
				}
			}
			return migrateItemChildren(ctx, "reviews", pulls, uploader.MaxBatchInsertSize("review"), downloader.GetReviews, uploader.CreateReviews)
		}); err != nil {
			return err
		}
		if len(pullIndexes) > 0 { // importing pull requests can create head branches for forks that were not migrated
			log.Trace("syncing branches after migrating pull requests")
			if err := uploader.SyncBranches(ctx); err != nil {
				return err
			}
		}
	}

	if !opts.Comments || !supportAllComments {
		return nil
	}
	log.Trace("migrating comments")
	for page := 1; ; page++ {
		comments, isEnd, err := downloader.GetAllComments(ctx, page, commentBatchSize)
		if err != nil {
			return err
		}
		comments = slices.DeleteFunc(comments, func(comment *base.Comment) bool {
			return !issueIndexes.Contains(comment.IssueIndex) && !pullIndexes.Contains(comment.IssueIndex)
		})
		if err := uploader.CreateComments(ctx, comments...); err != nil {
			return err
		}
		if isEnd {
			return nil
		}
	}
}

func migrateIssuePages[T base.Commentable](ctx context.Context, name string, indexes container.Set[int64], pageSize int,
	download func(context.Context, int, int) ([]T, bool, error),
	upload func(context.Context, ...T) error,
	afterPage func([]T) error,
) error {
	for page := 1; ; page++ {
		items, isEnd, err := download(ctx, page, pageSize)
		if err != nil {
			if !base.IsErrNotSupported(err) {
				return err
			}
			log.Warn("migrating %s is not supported, ignored", name)
			return nil
		}
		items = slices.DeleteFunc(items, func(item T) bool {
			return !indexes.Add(item.GetLocalIndex()) // deletions at the source can shift previously seen items into this page
		})
		if err := upload(ctx, items...); err != nil {
			return err
		}
		if err := afterPage(items); err != nil {
			return err
		}
		if isEnd {
			return nil
		}
	}
}

func migrateItemChildren[T base.Reviewable, C any](ctx context.Context, name string, items []T, batchSize int,
	download func(context.Context, base.Reviewable) ([]C, error), upload func(context.Context, ...C) error,
) error {
	pending := make([]C, 0, batchSize)
	for _, item := range items {
		log.Trace("migrating %s of #%d", name, item.GetLocalIndex())
		children, err := download(ctx, item)
		if err != nil {
			if !base.IsErrNotSupported(err) {
				return err
			}
			log.Warn("migrating %s is not supported, ignored", name)
			break
		}
		pending = append(pending, children...)
		if len(pending) >= batchSize {
			if err := upload(ctx, pending[:batchSize]...); err != nil {
				return err
			}
			pending = pending[batchSize:]
		}
	}
	if len(pending) > 0 {
		return upload(ctx, pending...)
	}
	return nil
}

// SyncRepository syncs new and updated issues and pull requests of a
// previously migrated repository from its remote
func SyncRepository(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, opts base.MigrateOptions, messenger base.Messenger) (*repo_model.Repository, error) {
	downloader, err := newDownloader(ctx, repo.OwnerName, opts)
	if err != nil {
		return nil, err
	}
	if !downloader.SupportSyncing() {
		log.Info("syncing is not supported for repositories of type %v, ignored", opts.GitServiceType)
		return repo, nil
	}

	uploader := NewGiteaLocalUploader(ctx, doer, repo.OwnerName, opts.RepoName)
	uploader.gitServiceType = opts.GitServiceType
	uploader.syncMode = true
	uploader.repo = repo
	uploader.sameApp = strings.HasPrefix(repo.OriginalURL, setting.AppURL)
	uploader.gitRepo, err = git.OpenRepository(ctx, repo)
	if err != nil {
		return nil, err
	}
	defer uploader.Close()

	if err := uploader.loadExistingLabelsAndMilestones(ctx); err != nil {
		return nil, err
	}

	// each stream resumes from its own watermark so a partly synced one is not skipped;
	// zero fetches everything, GitHub rejects since=1970-01-01
	mirror, err := repo_model.GetMirrorByRepoID(ctx, repo.ID)
	if err != nil {
		return nil, err
	}
	marks, err := newSyncWatermarks(ctx, repo.ID, mirror.LastSyncUnix)
	if err != nil {
		return nil, err
	}

	if err := syncRepository(ctx, downloader, uploader, opts, messenger, marks); err != nil {
		// unlike a failed migration there is nothing to roll back: rolling
		// back would delete the existing repository
		if err2 := system_model.CreateRepositoryNotice(fmt.Sprintf("Sync repository (%s/%s) from %s failed: %v", repo.OwnerName, opts.RepoName, opts.OriginalURL, err)); err2 != nil {
			log.Error("create repository notice failed: ", err2)
		}
		return nil, err
	}
	return uploader.repo, nil
}

// syncWatermarks are the per-stream resume points of a sync
type syncWatermarks struct {
	issues   time.Time
	pulls    time.Time
	comments time.Time
}

// syncResumeSkew allows for clock skew between the remote's timestamps and this instance's sync time
const syncResumeSkew = 5 * time.Minute

// newSyncWatermarks derives the resume points from the stored data, so a sync needs no extra state.
// Each is capped at the start of the last complete sync: the data is written out of update order,
// so after an interrupted sync the stored maximum can lie past entities that were never written.
func newSyncWatermarks(ctx context.Context, repoID int64, lastComplete timeutil.TimeStamp) (syncWatermarks, error) {
	issueMax, err := issues_model.GetMaxIssueUpdatedUnix(ctx, repoID, false)
	if err != nil {
		return syncWatermarks{}, err
	}
	prMax, err := issues_model.GetMaxIssueUpdatedUnix(ctx, repoID, true)
	if err != nil {
		return syncWatermarks{}, err
	}
	commentMax, err := issues_model.GetMaxCommentUpdatedUnix(ctx, repoID)
	if err != nil {
		return syncWatermarks{}, err
	}
	capAt := int64(0) // never completed: start over, the upserts are idempotent
	if lastComplete > 0 {
		capAt = max(int64(lastComplete)-int64(syncResumeSkew/time.Second), 1)
	}
	return syncWatermarks{
		issues:   watermarkTime(min(issueMax, capAt)),
		pulls:    watermarkTime(min(prMax, capAt)),
		comments: watermarkTime(min(commentMax, capAt)),
	}, nil
}

func watermarkTime(unix int64) time.Time {
	if unix <= 0 {
		return time.Time{}
	}
	return time.Unix(unix, 0)
}

// syncEntityComments syncs an entity's comments right after it: a later repo-wide pass would strand them
// if the sync stopped in between, since the next run resumes past the entity
func syncEntityComments(ctx context.Context, downloader base.Downloader, uploader base.Uploader, commentable base.Commentable, since time.Time) error {
	comments, _, err := downloader.GetNewComments(ctx, commentable, since)
	if err != nil {
		if !base.IsErrNotSupported(err) {
			return err
		}
		log.Warn("syncing comments is not supported, ignored")
		return nil
	}
	return uploader.PatchComments(ctx, comments...)
}

func syncRepository(ctx context.Context, downloader base.Downloader, uploader base.Uploader, opts base.MigrateOptions, messenger base.Messenger, marks syncWatermarks) error {
	if messenger == nil {
		messenger = base.NilMessenger
	}

	// milestones first, so issues and pull requests resolve to them rather than to title-only placeholders
	if opts.Issues || opts.PullRequests {
		milestones, err := downloader.GetMilestones(ctx)
		if err != nil {
			if !base.IsErrNotSupported(err) {
				return err
			}
			log.Warn("syncing milestones is not supported, ignored")
		} else if err := uploader.PatchMilestones(ctx, milestones...); err != nil {
			return err
		}
	}

	if opts.SyncTopics {
		// the full list every time: SaveTopics replaces the set, so removed topics go too
		topics, err := downloader.GetTopics(ctx)
		if err != nil {
			if !base.IsErrNotSupported(err) {
				return err
			}
		} else if err := uploader.CreateTopics(ctx, topics...); err != nil {
			return err
		}
	}

	commentedIssues, commentedPulls, err := getCommentedEntities(ctx, downloader, opts, marks)
	if err != nil {
		return err
	}

	if opts.Issues {
		log.Trace("syncing issues")
		messenger("repo.migrate.syncing_issues")
		issueBatchSize := uploader.MaxBatchInsertSize("issue")

		// oldest comment first and before the issue stream, so a stopped sync resumes before the ones left
		synced, err := syncCommentedIssues(ctx, downloader, uploader, commentedIssues, issueBatchSize)
		if err != nil {
			return err
		}

		for i := 1; ; i++ {
			issues, isEnd, err := downloader.GetNewIssues(ctx, i, issueBatchSize, marks.issues)
			if err != nil {
				if !base.IsErrNotSupported(err) {
					return err
				}
				log.Warn("syncing issues is not supported, ignored")
				break
			}

			if err := uploader.PatchIssues(ctx, issues...); err != nil {
				return err
			}
			if opts.Comments {
				for _, issue := range issues {
					if synced.Contains(issue.Number) {
						continue
					}
					if err := syncEntityComments(ctx, downloader, uploader, issue, marks.comments); err != nil {
						return err
					}
				}
			}

			if isEnd {
				break
			}
		}
	}

	// listed first and written oldest-first, so a sync that stops midway resumes from the last pull request written:
	// writing newest-first would move the watermark past the ones still left
	if opts.PullRequests {
		log.Trace("syncing pull requests")
		messenger("repo.migrate.syncing_pulls")
		if err := syncPullRequests(ctx, downloader, uploader, opts, marks, commentedPulls); err != nil {
			if !base.IsErrNotSupported(err) {
				return err
			}
			log.Warn("syncing pull requests is not supported, ignored")
		}
	}

	return uploader.Finish(ctx)
}

// getCommentedEntities finds the issues and pull requests changed only by a new comment, which the issue and
// pull request listings can miss; nothing on a first sync, the listings take everything then
func getCommentedEntities(ctx context.Context, downloader base.Downloader, opts base.MigrateOptions, marks syncWatermarks) (issues, pulls []base.CommentedEntity, err error) {
	if !opts.Comments || (!opts.Issues && !opts.PullRequests) {
		return nil, nil, nil
	}
	// from the oldest stream watermark, a stream a stopped sync left behind may have comments older than the newest one;
	// a repository whose synced entities have no comments yet has no comment watermark but still needs the scan
	var since time.Time
	for _, mark := range []struct {
		at   time.Time
		used bool
	}{{marks.comments, true}, {marks.issues, opts.Issues}, {marks.pulls, opts.PullRequests}} {
		if mark.used && !mark.at.IsZero() && (since.IsZero() || mark.at.Before(since)) {
			since = mark.at
		}
	}
	if since.IsZero() {
		return nil, nil, nil
	}
	entities, err := downloader.GetCommentedEntities(ctx, since)
	if err != nil {
		if !base.IsErrNotSupported(err) {
			return nil, nil, err
		}
		return nil, nil, nil
	}
	for _, entity := range entities {
		if entity.IsPull {
			pulls = append(pulls, entity)
		} else {
			issues = append(issues, entity)
		}
	}
	return issues, pulls, nil
}

// syncCommentedIssues syncs the issues found through their comments with their comments since the oldest new one
func syncCommentedIssues(ctx context.Context, downloader base.Downloader, uploader base.Uploader, entities []base.CommentedEntity, batchSize int) (container.Set[int64], error) {
	synced := make(container.Set[int64], len(entities))
	slices.SortFunc(entities, func(a, b base.CommentedEntity) int {
		return cmp.Or(a.Until.Compare(b.Until), cmp.Compare(a.Number, b.Number))
	})
	for batch := range slices.Chunk(entities, batchSize) {
		numbers := make([]int64, 0, len(batch))
		since := make(map[int64]time.Time, len(batch))
		for _, entity := range batch {
			numbers = append(numbers, entity.Number)
			since[entity.Number] = entity.Since
		}
		// downloaded before written, like the pull request batches
		issues, err := downloader.GetIssuesByNumber(ctx, numbers)
		if err != nil {
			if base.IsErrNotSupported(err) {
				return synced, nil
			}
			return nil, err
		}
		var comments []*base.Comment
		for _, issue := range issues {
			issueComments, _, err := downloader.GetNewComments(ctx, issue, since[issue.Number])
			if err != nil && !base.IsErrNotSupported(err) {
				return nil, err
			}
			comments = append(comments, issueComments...)
		}
		if err := uploader.PatchIssues(ctx, issues...); err != nil {
			return nil, err
		}
		if err := uploader.PatchComments(ctx, comments...); err != nil {
			return nil, err
		}
		for _, issue := range issues {
			synced.Add(issue.Number)
		}
	}
	return synced, nil
}

func syncPullRequests(ctx context.Context, downloader base.Downloader, uploader base.Uploader, opts base.MigrateOptions, marks syncWatermarks, commented []base.CommentedEntity) error {
	updates, err := downloader.GetPullRequestUpdates(ctx, marks.pulls)
	if err != nil {
		return err
	}
	// a pull request with only a new comment sorts at that comment, so the resume order holds
	commentSince := make(map[int64]time.Time, len(commented))
	for _, entity := range commented {
		commentSince[entity.Number] = entity.Since
		idx := slices.IndexFunc(updates, func(u base.PullRequestUpdate) bool { return u.Number == entity.Number })
		if idx < 0 {
			updates = append(updates, base.PullRequestUpdate{Number: entity.Number, Updated: entity.Until})
		} else if entity.Until.After(updates[idx].Updated) {
			updates[idx].Updated = entity.Until
		}
	}
	slices.SortFunc(updates, func(a, b base.PullRequestUpdate) int {
		return cmp.Or(a.Updated.Compare(b.Updated), cmp.Compare(a.Number, b.Number))
	})
	numbers := make([]int64, 0, len(updates))
	for _, update := range updates {
		numbers = append(numbers, update.Number)
	}

	for batch := range slices.Chunk(numbers, uploader.MaxBatchInsertSize("pullrequest")) {
		// everything of a batch is downloaded before any of it is written, a failed download leaves the watermark where it was
		prs, err := downloader.GetPullRequestsByNumber(ctx, batch)
		if err != nil {
			return err
		}
		var comments []*base.Comment
		var reviews []*base.Review
		for _, pr := range prs {
			if opts.Comments {
				// since the pull request watermark, the global comment one may already be past a pull request a stopped sync left
				since := marks.pulls
				if commentedSince, ok := commentSince[pr.Number]; ok && commentedSince.Before(since) {
					since = commentedSince
				}
				prComments, _, err := downloader.GetNewComments(ctx, pr, since)
				if err != nil && !base.IsErrNotSupported(err) {
					return err
				}
				comments = append(comments, prComments...)
			}
			prReviews, err := downloader.GetNewReviews(ctx, pr, marks.pulls)
			if err != nil && !base.IsErrNotSupported(err) {
				return err
			}
			reviews = append(reviews, prReviews...)
		}

		if err := uploader.PatchPullRequests(ctx, prs...); err != nil {
			return err
		}
		if err := uploader.PatchComments(ctx, comments...); err != nil {
			return err
		}
		for reviewBatch := range slices.Chunk(reviews, uploader.MaxBatchInsertSize("review")) {
			if err := uploader.PatchReviews(ctx, reviewBatch...); err != nil {
				return err
			}
		}
	}
	return nil
}
