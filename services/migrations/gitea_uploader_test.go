// Copyright 2019 The Gitea Authors. All rights reserved.
// Copyright 2018 Jonas Franz. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/graceful"
	base "gitea.dev/modules/migration"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	pull_service "gitea.dev/services/pull"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/builder"
)

func TestGiteaUploadRepo(t *testing.T) {
	// FIXME: Since no accesskey or user/password will trigger rate limit of github, just skip
	t.Skip()

	unittest.PrepareTestEnv(t)

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})

	ctx := t.Context()
	downloader, err := NewGithubDownloaderV3(ctx, "https://github.com", "", "", "", "go-xorm", "builder")
	require.NoError(t, err)
	var (
		repoName = "builder-" + time.Now().Format("2006-01-02-15-04-05")
		uploader = NewGiteaLocalUploader(graceful.GetManager().HammerContext(), user, user.Name, repoName)
	)

	err = migrateRepository(t.Context(), user, downloader, uploader, base.MigrateOptions{
		CloneAddr:    "https://github.com/go-xorm/builder",
		RepoName:     repoName,
		AuthUsername: "",

		Wiki:         true,
		Issues:       true,
		Milestones:   true,
		Labels:       true,
		Releases:     true,
		Comments:     true,
		PullRequests: true,
		Private:      true,
		Mirror:       false,
	}, nil)
	assert.NoError(t, err)

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerID: user.ID, Name: repoName})
	assert.True(t, repo_service.HasWiki(ctx, repo))
	assert.Equal(t, repo_model.RepositoryReady, repo.Status)

	milestones, err := db.Find[issues_model.Milestone](t.Context(), issues_model.FindMilestoneOptions{
		RepoID:   repo.ID,
		IsClosed: optional.Some(false),
	})
	assert.NoError(t, err)
	assert.Len(t, milestones, 1)

	milestones, err = db.Find[issues_model.Milestone](t.Context(), issues_model.FindMilestoneOptions{
		RepoID:   repo.ID,
		IsClosed: optional.Some(true),
	})
	assert.NoError(t, err)
	assert.Empty(t, milestones)

	labels, err := issues_model.GetLabelsByRepoID(ctx, repo.ID, "", db.ListOptions{})
	assert.NoError(t, err)
	assert.Len(t, labels, 12)

	releases, err := db.Find[repo_model.Release](t.Context(), repo_model.FindReleasesOptions{
		ListOptions: db.ListOptions{
			PageSize: 10,
			Page:     0,
		},
		IncludeTags: true,
		RepoID:      repo.ID,
	})
	assert.NoError(t, err)
	assert.Len(t, releases, 8)

	releases, err = db.Find[repo_model.Release](t.Context(), repo_model.FindReleasesOptions{
		ListOptions: db.ListOptions{
			PageSize: 10,
			Page:     0,
		},
		IncludeTags: false,
		RepoID:      repo.ID,
	})
	assert.NoError(t, err)
	assert.Len(t, releases, 1)

	issues, err := issues_model.Issues(t.Context(), &issues_model.IssuesOptions{
		RepoIDs:  []int64{repo.ID},
		IsPull:   optional.Some(false),
		SortType: "oldest",
	})
	assert.NoError(t, err)
	assert.Len(t, issues, 15)
	assert.NoError(t, issues[0].LoadDiscussComments(t.Context()))
	assert.Empty(t, issues[0].Comments)

	pulls, _, err := issues_model.PullRequests(t.Context(), repo.ID, &issues_model.PullRequestsOptions{
		SortType: "oldest",
	})
	assert.NoError(t, err)
	assert.Len(t, pulls, 30)
	assert.NoError(t, pulls[0].LoadIssue(t.Context()))
	assert.NoError(t, pulls[0].Issue.LoadDiscussComments(t.Context()))
	assert.Len(t, pulls[0].Issue.Comments, 2)
}

func TestCreateReleases(t *testing.T) {
	unittest.PrepareTestEnv(t)
	sourceRelease := &base.Release{Name: "assets", Latest: true, Assets: []*base.ReleaseAsset{
		{Name: "gone", Size: new(0), DownloadCount: new(0), DownloadFunc: func() (io.ReadCloser, error) { return nil, errors.New("gone") }},
		{Name: "kept", Size: new(0), DownloadCount: new(0), DownloadFunc: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("data")), nil }},
	}}

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	uploader := NewGiteaLocalUploader(t.Context(), doer, doer.Name, "repo1")
	uploader.repo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	gitRepo, err := git.OpenRepository(t.Context(), uploader.repo)
	require.NoError(t, err)
	defer gitRepo.Close()
	uploader.gitRepo = gitRepo
	_, err = db.GetEngine(t.Context()).Delete(&repo_model.Release{RepoID: 1, TagName: "v1.1"})
	require.NoError(t, err)
	require.NoError(t, uploader.CreateReleases(t.Context(), sourceRelease, &base.Release{TagName: "v1.1", Created: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}))
	require.NoError(t, uploader.SyncTags(t.Context()))
	commit, err := gitRepo.GetTagCommit(t.Context(), "v1.1")
	require.NoError(t, err)
	assert.Equal(t, commit.Committer.When.Unix(), int64(unittest.AssertExistsAndLoadBean(t, &repo_model.Release{RepoID: 1, TagName: "v1.1"}).CreatedUnix))
	assert.Zero(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1}).LatestReleaseID)
	require.NoError(t, uploader.CreateReleases(t.Context(), &base.Release{TagName: "newer", Created: time.Now().Add(time.Hour)}))
	require.NoError(t, uploader.SyncTags(t.Context()))
	release := unittest.AssertExistsAndLoadBean(t, &repo_model.Release{RepoID: 1, Title: "assets"})
	unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1, LatestReleaseID: release.ID})
	unittest.AssertExistsAndLoadBean(t, &repo_model.Attachment{ReleaseID: release.ID, Name: "kept", Size: 4})
	unittest.AssertNotExistsBean(t, &repo_model.Attachment{ReleaseID: release.ID, Name: "gone"})

	dumper := &RepositoryDumper{baseDir: t.TempDir(), opts: base.MigrateOptions{ReleaseAssets: true}}
	defer dumper.Close()
	require.NoError(t, dumper.CreateReleases(t.Context(), sourceRelease))
	require.Len(t, sourceRelease.Assets, 1)
	assert.Equal(t, "kept", sourceRelease.Assets[0].Name)
}

func TestGiteaUploadRemapLocalUser(t *testing.T) {
	unittest.PrepareTestEnv(t)
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	ctx := t.Context()
	repoName := "migrated"
	uploader := NewGiteaLocalUploader(ctx, doer, doer.Name, repoName)
	// call remapLocalUser
	uploader.sameApp = true

	for _, tc := range []struct {
		source         base.Release
		expectedUserID int64
	}{
		//
		// The externalID does not match any existing user, everything
		// belongs to the doer
		//
		{base.Release{PublisherID: 1234567, PublisherName: "username"}, doer.ID},
		//
		// The externalID matches a known user but the name does not match,
		// everything belongs to the doer
		//
		{base.Release{PublisherID: user.ID, PublisherName: "username"}, doer.ID},
		//
		// The externalID and externalName match an existing user, everything
		// belongs to the existing user
		//
		{base.Release{PublisherID: user.ID, PublisherName: user.Name}, user.ID},
	} {
		target := repo_model.Release{}
		uploader.userMap = make(map[int64]int64)
		err := uploader.remapUser(ctx, &tc.source, &target)
		assert.NoError(t, err)
		assert.Equal(t, tc.expectedUserID, target.GetUserID())
	}

	t.Run("TimelineLabelAndMilestoneComments", func(t *testing.T) {
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
		label := unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: 1})
		milestone := unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{ID: 1})

		uploader := NewGiteaLocalUploader(ctx, doer, doer.Name, "migrated")
		uploader.issues[issue.Index] = issue
		uploader.labels[label.Name] = label
		uploader.milestones[milestone.Name] = milestone.ID

		require.NoError(t, uploader.CreateComments(ctx,
			&base.Comment{IssueIndex: issue.Index, CommentType: "label", Content: "1", Meta: map[string]any{"LabelName": label.Name}},
			&base.Comment{IssueIndex: issue.Index, CommentType: "label", Meta: map[string]any{"LabelName": "deleted-upstream"}},
			&base.Comment{IssueIndex: issue.Index, CommentType: "milestone", Meta: map[string]any{"MilestoneTitle": milestone.Name}},
			&base.Comment{IssueIndex: issue.Index, CommentType: "milestone", Meta: map[string]any{"MilestoneTitle": milestone.Name, "Removed": true}},
			&base.Comment{IssueIndex: issue.Index, CommentType: "delete_branch", Content: "feature"},
			&base.Comment{IssueIndex: issue.Index, CommentType: "delete_branch", Content: strings.Repeat("a", 256)},
		))

		unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: issue.ID, Type: issues_model.CommentTypeLabel, LabelID: label.ID, Content: "1"})
		unittest.AssertCountByCond(t, "comment", builder.Eq{
			"issue_id": issue.ID,
			"type":     issues_model.CommentTypeLabel,
			"label_id": 0,
		}, 0)
		unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: issue.ID, Type: issues_model.CommentTypeMilestone, MilestoneID: milestone.ID})
		unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: issue.ID, Type: issues_model.CommentTypeMilestone, OldMilestoneID: milestone.ID})
		assert.Empty(t, unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: issue.ID, Type: issues_model.CommentTypeDeleteBranch, OldRef: "feature"}).Content)
		assert.Empty(t, unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: issue.ID, Type: issues_model.CommentTypeDeleteBranch, OldRef: strings.Repeat("a", 255)}).Content)
	})
}

func TestGiteaUploadRemapExternalUser(t *testing.T) {
	unittest.PrepareTestEnv(t)
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	ctx := t.Context()
	repoName := "migrated"
	uploader := NewGiteaLocalUploader(ctx, doer, doer.Name, repoName)
	uploader.gitServiceType = structs.GiteaService
	// call remapExternalUser
	uploader.sameApp = false

	externalID := int64(1234567)
	externalName := "username"
	source := base.Release{
		PublisherID:   externalID,
		PublisherName: externalName,
	}

	//
	// When there is no user linked to the external ID, the migrated data is authored
	// by the doer
	//
	uploader.userMap = make(map[int64]int64)
	target := repo_model.Release{}
	err := uploader.remapUser(ctx, &source, &target)
	assert.NoError(t, err)
	assert.Equal(t, doer.ID, target.GetUserID())

	//
	// Link the external ID to an existing user
	//
	linkedUser := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	externalLoginUser := &user_model.ExternalLoginUser{
		ExternalID:    strconv.FormatInt(externalID, 10),
		UserID:        linkedUser.ID,
		LoginSourceID: 0,
		Provider:      structs.GiteaService.Name(),
	}
	err = user_model.LinkExternalToUser(t.Context(), linkedUser, externalLoginUser)
	assert.NoError(t, err)

	//
	// When a user is linked to the external ID, it becomes the author of
	// the migrated data
	//
	uploader.userMap = make(map[int64]int64)
	target = repo_model.Release{}
	err = uploader.remapUser(ctx, &source, &target)
	assert.NoError(t, err)
	assert.Equal(t, linkedUser.ID, target.GetUserID())
}

func TestGiteaUploadReviewCommentResolved(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx := t.Context()
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	pull := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	require.NoError(t, pull.LoadIssue(ctx))

	uploader := NewGiteaLocalUploader(ctx, doer, repo.OwnerName, repo.Name)
	var err error
	uploader.repo = repo
	uploader.gitRepo, err = git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer uploader.Close()
	uploader.issues[pull.Issue.Index] = pull.Issue

	headCommitID, err := uploader.gitRepo.GetBranchCommitID(ctx, repo.DefaultBranch)
	require.NoError(t, err)
	require.NoError(t, git.UpdateRef(ctx, repo, pull.GetGitHeadRefName(), headCommitID))

	require.NoError(t, uploader.CreateReviews(ctx, &base.Review{
		IssueIndex: pull.Issue.Index,
		ReviewerID: doer.ID,
		State:      base.ReviewStateCommented,
		Comments: []*base.ReviewComment{
			{Content: "resolved thread", TreePath: "README.md", Line: 1, Resolved: true},
			{Content: "open thread", TreePath: "README.md", Line: 1},
		},
	}))

	comments, err := issues_model.FindComments(ctx, &issues_model.FindCommentsOptions{IssueID: pull.Issue.ID, Type: issues_model.CommentTypeCode})
	require.NoError(t, err)
	resolved := map[string]bool{}
	for _, c := range comments {
		if c.Content == "resolved thread" || c.Content == "open thread" {
			resolved[c.Content] = c.ResolveDoerID == doer.ID
		}
	}
	assert.Equal(t, map[string]bool{"resolved thread": true, "open thread": false}, resolved)
}

func TestGiteaUploadForkPullRequestHeadInRepository(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx := t.Context()
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	uploader := NewGiteaLocalUploader(ctx, doer, repo.OwnerName, repo.Name)
	var err error
	uploader.repo = repo
	uploader.gitRepo, err = git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer uploader.Close()

	headCommitID, err := uploader.gitRepo.GetBranchCommitID(ctx, repo.DefaultBranch)
	require.NoError(t, err)

	// the fork cannot be reached, but its head commit is already in the repository
	pr := &base.PullRequest{
		Number: 99,
		State:  "open",
		Head:   base.PullRequestBranch{OwnerName: "fork-owner", RepoName: "repo", Ref: "feature", SHA: headCommitID, CloneURL: "https://fork.invalid/fork-owner/repo.git"},
		Base:   base.PullRequestBranch{OwnerName: repo.OwnerName, RepoName: repo.Name, Ref: repo.DefaultBranch},
	}
	pr.PatchURL = "file:///nonexistent.patch"
	pr.EnsuredSafe = true
	require.True(t, pr.IsForkPullRequest())

	head, err := uploader.updateGitForPullRequest(ctx, pr)
	require.NoError(t, err)
	assert.Equal(t, "fork-owner/feature", head)
	assert.True(t, uploader.gitRepo.IsBranchExist(ctx, "fork-owner/feature"))
	branchCommitID, err := uploader.gitRepo.GetBranchCommitID(ctx, "fork-owner/feature")
	require.NoError(t, err)
	assert.Equal(t, headCommitID, branchCommitID)
	refCommitID, err := uploader.gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
	require.NoError(t, err)
	assert.Equal(t, headCommitID, refCommitID)
	remotes, _, err := gitcmd.NewCommand("remote").WithRepo(repo).RunStdString(ctx)
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(remotes), "no remote is added for a local head")
}

func TestGiteaUploadReviewCommentsWithoutHead(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx := t.Context()
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	pull := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	require.NoError(t, pull.LoadIssue(ctx))

	uploader := NewGiteaLocalUploader(ctx, doer, repo.OwnerName, repo.Name)
	var err error
	uploader.repo = repo
	uploader.gitRepo, err = git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer uploader.Close()
	uploader.issues[pull.Issue.Index] = pull.Issue
	require.NoError(t, git.RemoveRef(ctx, repo, pull.GetGitHeadRefName()))

	opts := issues_model.FindReviewOptions{IssueID: pull.Issue.ID}
	reviewsBefore, err := issues_model.CountReviews(ctx, opts)
	require.NoError(t, err)

	require.NoError(t, uploader.CreateReviews(ctx, &base.Review{
		IssueIndex: pull.Issue.Index,
		ReviewerID: doer.ID,
		State:      base.ReviewStateCommented,
		Comments:   []*base.ReviewComment{{Content: "lost anchor", TreePath: "README.md", Line: -3}},
	}))

	comments, err := issues_model.FindComments(ctx, &issues_model.FindCommentsOptions{IssueID: pull.Issue.ID, Type: issues_model.CommentTypeComment})
	require.NoError(t, err)
	var contents []string
	for _, c := range comments {
		contents = append(contents, c.Content)
	}
	assert.Contains(t, contents, "Comment on `README.md` line 3:\n\nlost anchor")
	reviewsAfter, err := issues_model.CountReviews(ctx, opts)
	require.NoError(t, err)
	assert.Equal(t, reviewsBefore, reviewsAfter) // no empty review is left behind
}

type syncTestDownloader struct {
	base.NullDownloader
	issues     []*base.Issue
	prs        []*base.PullRequest
	comments   []*base.Comment
	reviews    []*base.Review
	milestones []*base.Milestone

	failCommentsOf int64                // GetNewComments fails once for this pull request, to stop a sync midway
	fetched        []int64              // pull request numbers in the order they were fetched
	unlisted       container.Set[int64] // left out of the issue and pull request listings, as GitHub does for some new comments
	topics         []string
}

func (d *syncTestDownloader) SupportSyncing() bool { return true }

func (d *syncTestDownloader) GetMilestones(_ context.Context) ([]*base.Milestone, error) {
	return d.milestones, nil
}

func (d *syncTestDownloader) GetTopics(context.Context) ([]string, error) { return d.topics, nil }

func (d *syncTestDownloader) GetNewIssues(_ context.Context, page, _ int, updatedAfter time.Time) ([]*base.Issue, bool, error) {
	if page > 1 {
		return nil, true, nil
	}
	issues := make([]*base.Issue, 0, len(d.issues))
	for _, issue := range d.issues {
		if !issue.Updated.Before(updatedAfter) && !d.unlisted.Contains(issue.Number) {
			issues = append(issues, issue)
		}
	}
	return issues, true, nil
}

func (d *syncTestDownloader) GetPullRequestUpdates(_ context.Context, updatedAfter time.Time) ([]base.PullRequestUpdate, error) {
	var updates []base.PullRequestUpdate
	for _, pr := range d.prs {
		if !pr.Updated.Before(updatedAfter) && !d.unlisted.Contains(pr.Number) {
			updates = append(updates, base.PullRequestUpdate{Number: pr.Number, Updated: pr.Updated})
		}
	}
	return updates, nil
}

func (d *syncTestDownloader) GetPullRequestsByNumber(_ context.Context, numbers []int64) ([]*base.PullRequest, error) {
	prs := make([]*base.PullRequest, 0, len(numbers))
	for _, number := range numbers {
		for _, pr := range d.prs {
			if pr.Number == number {
				prs = append(prs, pr)
				d.fetched = append(d.fetched, number)
			}
		}
	}
	return prs, nil
}

func (d *syncTestDownloader) GetCommentedEntities(_ context.Context, updatedAfter time.Time) ([]base.CommentedEntity, error) {
	var entities []base.CommentedEntity
	for _, comment := range d.comments {
		if comment.Updated.Before(updatedAfter) {
			continue
		}
		isPull := slices.ContainsFunc(d.prs, func(pr *base.PullRequest) bool { return pr.Number == comment.IssueIndex })
		entities = append(entities, base.CommentedEntity{Number: comment.IssueIndex, IsPull: isPull, Since: comment.Updated, Until: comment.Updated})
	}
	return entities, nil
}

func (d *syncTestDownloader) GetIssuesByNumber(_ context.Context, numbers []int64) ([]*base.Issue, error) {
	var issues []*base.Issue
	for _, issue := range d.issues {
		if slices.Contains(numbers, issue.Number) {
			issues = append(issues, issue)
		}
	}
	return issues, nil
}

func (d *syncTestDownloader) GetNewComments(_ context.Context, commentable base.Commentable, updatedAfter time.Time) ([]*base.Comment, bool, error) {
	if d.failCommentsOf != 0 && commentable.GetForeignIndex() == d.failCommentsOf {
		d.failCommentsOf = 0
		return nil, false, errors.New("rate limit exceeded")
	}
	comments := make([]*base.Comment, 0, len(d.comments))
	for _, comment := range d.comments {
		if comment.IssueIndex == commentable.GetForeignIndex() && !comment.Updated.Before(updatedAfter) {
			comments = append(comments, comment)
		}
	}
	return comments, false, nil
}

func (d *syncTestDownloader) GetNewReviews(_ context.Context, reviewable base.Reviewable, _ time.Time) ([]*base.Review, error) {
	reviews := make([]*base.Review, 0, len(d.reviews))
	for _, review := range d.reviews {
		if review.IssueIndex == reviewable.GetForeignIndex() {
			reviews = append(reviews, review)
		}
	}
	return reviews, nil
}

func TestGiteaSyncRepository(t *testing.T) {
	unittest.PrepareTestEnv(t)

	// the patch-checker queue is not initialised in unit tests
	originalAddToQueue := pull_service.AddPullRequestToCheckQueue
	pull_service.AddPullRequestToCheckQueue = func(int64) {}
	defer func() { pull_service.AddPullRequestToCheckQueue = originalAddToQueue }()

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	ctx := t.Context()
	uploader := NewGiteaLocalUploader(ctx, doer, "user2", repo.Name)
	uploader.gitServiceType = structs.GithubService
	uploader.repo = repo
	var err error
	uploader.gitRepo, err = git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer uploader.Close()
	require.NoError(t, uploader.loadExistingLabelsAndMilestones(ctx))

	marks, err := newSyncWatermarks(ctx, repo.ID, noResumeCap)
	require.NoError(t, err)
	// after every stream's watermark, so issues, pulls and comments all include them
	latest := marks.issues
	if marks.pulls.After(latest) {
		latest = marks.pulls
	}
	if marks.comments.After(latest) {
		latest = marks.comments
	}

	updated := latest.Add(time.Hour)
	downloader := &syncTestDownloader{
		topics: []string{"mirror", "sync"},
		issues: []*base.Issue{{
			Number:       100,
			Title:        "sync issue",
			Content:      "created by sync",
			PosterID:     9990,
			PosterName:   "external-user",
			State:        "open",
			Created:      updated,
			Updated:      updated,
			ForeignIndex: 100,
		}},
		prs: []*base.PullRequest{{
			Number:       101,
			Title:        "sync pull request",
			Content:      "created by sync",
			PosterID:     9991,
			PosterName:   "external-user",
			State:        "open",
			Created:      updated,
			Updated:      updated,
			ForeignIndex: 101,
			EnsuredSafe:  true,
			Head: base.PullRequestBranch{
				Ref:       "unknown-branch",
				SHA:       "e29fdd58dd8f8e6de2a44a5a1b18e196c43fd4b0",
				RepoName:  repo.Name,
				OwnerName: "deleted-user",
			},
			Base: base.PullRequestBranch{
				Ref:       "master",
				RepoName:  repo.Name,
				OwnerName: "user2",
			},
		}},
		comments: []*base.Comment{{
			IssueIndex: 100,
			Index:      770001, // the remote comment id, becomes the dedup key
			PosterID:   9990,
			PosterName: "external-user",
			Content:    "first synced comment",
			Created:    updated,
			Updated:    updated,
		}},
		reviews: []*base.Review{{
			ID:           660001, // the remote review id, becomes the dedup key
			IssueIndex:   101,
			ReviewerID:   9991,
			ReviewerName: "external-user",
			Content:      "please change this",
			State:        base.ReviewStateChangesRequested,
			CreatedAt:    updated,
		}},
	}

	opts := base.MigrateOptions{Issues: true, PullRequests: true, Comments: true, SyncTopics: true}

	issueCountBefore := unittest.GetCount(t, &issues_model.Issue{RepoID: repo.ID})

	// the first sync inserts the new issue and pull request
	require.NoError(t, syncRepository(ctx, downloader, uploader, opts, nil, marks))
	assert.ElementsMatch(t, []string{"mirror", "sync"}, repoTopicNames(t, repo.ID))

	createdIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: repo.ID, Index: 100})
	assert.Equal(t, "sync issue", createdIssue.Title)
	createdPRIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: repo.ID, Index: 101})
	assert.True(t, createdPRIssue.IsPull)
	createdPR := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: createdPRIssue.ID})
	assert.Equal(t, issueCountBefore+2, unittest.GetCount(t, &issues_model.Issue{RepoID: repo.ID}))

	// the comment attached to the synced issue, and the review to the synced PR
	createdComment := unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: createdIssue.ID, OriginalID: 770001})
	assert.Equal(t, "first synced comment", createdComment.Content)
	createdReview := unittest.AssertExistsAndLoadBean(t, &issues_model.Review{IssueID: createdPRIssue.ID, OriginalID: 660001})
	assert.Equal(t, issues_model.ReviewTypeReject, createdReview.Type)

	// a second sync of the same entities, some updated meanwhile, updates them in place
	downloader.issues[0].Title = "sync issue retitled"
	downloader.issues[0].Updated = updated.Add(time.Hour)
	downloader.prs[0].State = "closed"
	closed := updated.Add(time.Hour)
	downloader.prs[0].Closed = &closed
	downloader.prs[0].Updated = closed
	downloader.comments[0].Content = "edited synced comment"
	downloader.comments[0].Updated = updated.Add(time.Hour)
	downloader.reviews[0].Content = "looks good now"
	downloader.reviews[0].State = base.ReviewStateApproved
	downloader.topics = []string{"mirror"}

	require.NoError(t, syncRepository(ctx, downloader, uploader, opts, nil, marks))
	assert.Equal(t, []string{"mirror"}, repoTopicNames(t, repo.ID))

	// topics are only synced when asked for
	downloader.topics = []string{"other"}
	noTopics := opts
	noTopics.SyncTopics = false
	require.NoError(t, syncRepository(ctx, downloader, uploader, noTopics, nil, marks))
	assert.Equal(t, []string{"mirror"}, repoTopicNames(t, repo.ID))

	assert.Equal(t, issueCountBefore+2, unittest.GetCount(t, &issues_model.Issue{RepoID: repo.ID}))
	afterIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: repo.ID, Index: 100})
	assert.Equal(t, createdIssue.ID, afterIssue.ID)
	assert.Equal(t, "sync issue retitled", afterIssue.Title)
	afterPRIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: repo.ID, Index: 101})
	assert.Equal(t, createdPRIssue.ID, afterPRIssue.ID)
	assert.True(t, afterPRIssue.IsClosed)
	afterPR := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: afterPRIssue.ID})
	assert.Equal(t, createdPR.ID, afterPR.ID)

	// the comment and review updated in place, no duplicate rows
	assert.Equal(t, 1, unittest.GetCount(t, &issues_model.Comment{IssueID: createdIssue.ID, OriginalID: 770001}))
	afterComment := unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: createdIssue.ID, OriginalID: 770001})
	assert.Equal(t, createdComment.ID, afterComment.ID)
	assert.Equal(t, "edited synced comment", afterComment.Content)
	assert.Equal(t, 1, unittest.GetCount(t, &issues_model.Review{IssueID: createdPRIssue.ID, OriginalID: 660001}))
	afterReview := unittest.AssertExistsAndLoadBean(t, &issues_model.Review{IssueID: createdPRIssue.ID, OriginalID: 660001})
	assert.Equal(t, createdReview.ID, afterReview.ID)
	assert.Equal(t, issues_model.ReviewTypeApprove, afterReview.Type)

	// no CheckConsistencyFor: it counts only plain comments while NumComments also counts reviews
}

func TestGiteaSyncResumesStoppedPullRequestSync(t *testing.T) {
	unittest.PrepareTestEnv(t)

	originalAddToQueue := pull_service.AddPullRequestToCheckQueue
	pull_service.AddPullRequestToCheckQueue = func(int64) {}
	defer func() { pull_service.AddPullRequestToCheckQueue = originalAddToQueue }()

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	ctx := t.Context()
	uploader := NewGiteaLocalUploader(ctx, doer, "user2", repo.Name)
	uploader.gitServiceType = structs.GithubService
	uploader.repo = repo
	var err error
	uploader.gitRepo, err = git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer uploader.Close()
	require.NoError(t, uploader.loadExistingLabelsAndMilestones(ctx))

	marks, err := newSyncWatermarks(ctx, repo.ID, noResumeCap)
	require.NoError(t, err)
	base0 := marks.pulls
	for _, mark := range []time.Time{marks.issues, marks.comments} {
		if mark.After(base0) {
			base0 = mark
		}
	}
	marks.pulls = base0
	// the global comment watermark is already past the pull requests' comments, as after a stopped sync
	marks.comments = base0.Add(24 * time.Hour)

	newPR := func(number int64, updated time.Time) *base.PullRequest {
		return &base.PullRequest{
			Number: number, Title: fmt.Sprintf("pull %d", number), PosterID: 9991, PosterName: "external-user",
			State: "open", Created: updated, Updated: updated, ForeignIndex: number, EnsuredSafe: true,
			Head: base.PullRequestBranch{Ref: "unknown-branch", SHA: "e29fdd58dd8f8e6de2a44a5a1b18e196c43fd4b0", RepoName: repo.Name, OwnerName: "deleted-user"},
			Base: base.PullRequestBranch{Ref: "master", RepoName: repo.Name, OwnerName: "user2"},
		}
	}
	t1, t2, t3 := base0.Add(time.Hour), base0.Add(2*time.Hour), base0.Add(3*time.Hour)
	downloader := &syncTestDownloader{
		// listed newest first, like GitHub
		prs: []*base.PullRequest{newPR(203, t3), newPR(202, t2), newPR(201, t1)},
		comments: []*base.Comment{
			{IssueIndex: 201, Index: 880201, PosterID: 9991, PosterName: "external-user", Content: "on 201", Created: t1, Updated: t1},
			{IssueIndex: 203, Index: 880203, PosterID: 9991, PosterName: "external-user", Content: "on 203", Created: t3, Updated: t3},
		},
		failCommentsOf: 202,
	}
	opts := base.MigrateOptions{PullRequests: true, Comments: true}

	// a download failure stops the sync before anything of the batch is written
	require.Error(t, syncRepository(ctx, downloader, uploader, opts, nil, marks))
	unittest.AssertNotExistsBean(t, &issues_model.Issue{RepoID: repo.ID, Index: 201})
	after, err := newSyncWatermarks(ctx, repo.ID, noResumeCap)
	require.NoError(t, err)
	assert.False(t, after.pulls.After(base0), "a stopped sync must not move the pull request watermark")
	assert.Equal(t, []int64{201, 202, 203}, downloader.fetched, "pull requests are fetched oldest first")

	// the next sync picks every pull request up, comments included
	marks.pulls = after.pulls
	require.NoError(t, syncRepository(ctx, downloader, uploader, opts, nil, marks))
	for _, number := range []int64{201, 202, 203} {
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: repo.ID, Index: number})
		assert.True(t, issue.IsPull)
	}
	issue201 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: repo.ID, Index: 201})
	unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: issue201.ID, OriginalID: 880201})
	issue203 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: repo.ID, Index: 203})
	unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: issue203.ID, OriginalID: 880203})
}

func TestGiteaSyncCatchesCommentOnlyChanges(t *testing.T) {
	unittest.PrepareTestEnv(t)

	originalAddToQueue := pull_service.AddPullRequestToCheckQueue
	pull_service.AddPullRequestToCheckQueue = func(int64) {}
	defer func() { pull_service.AddPullRequestToCheckQueue = originalAddToQueue }()

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	ctx := t.Context()
	uploader := NewGiteaLocalUploader(ctx, doer, "user2", repo.Name)
	uploader.gitServiceType = structs.GithubService
	uploader.repo = repo
	var err error
	uploader.gitRepo, err = git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer uploader.Close()
	require.NoError(t, uploader.loadExistingLabelsAndMilestones(ctx))

	marks, err := newSyncWatermarks(ctx, repo.ID, noResumeCap)
	require.NoError(t, err)
	latest := marks.issues
	for _, mark := range []time.Time{marks.pulls, marks.comments} {
		if mark.After(latest) {
			latest = mark
		}
	}
	t1, t2 := latest.Add(time.Hour), latest.Add(2*time.Hour)
	downloader := &syncTestDownloader{
		issues: []*base.Issue{{
			Number: 300, Title: "commented issue", PosterID: 9990, PosterName: "external-user",
			State: "open", Created: t1, Updated: t1, ForeignIndex: 300,
		}},
		prs: []*base.PullRequest{{
			Number: 301, Title: "commented pull", PosterID: 9991, PosterName: "external-user",
			State: "open", Created: t1, Updated: t1, ForeignIndex: 301, EnsuredSafe: true,
			Head: base.PullRequestBranch{Ref: "unknown-branch", SHA: "e29fdd58dd8f8e6de2a44a5a1b18e196c43fd4b0", RepoName: repo.Name, OwnerName: "deleted-user"},
			Base: base.PullRequestBranch{Ref: "master", RepoName: repo.Name, OwnerName: "user2"},
		}},
		comments: []*base.Comment{
			{IssueIndex: 300, Index: 990300, PosterID: 9990, PosterName: "external-user", Content: "first on 300", Created: t1, Updated: t1},
			{IssueIndex: 301, Index: 990301, PosterID: 9991, PosterName: "external-user", Content: "first on 301", Created: t1, Updated: t1},
		},
	}
	opts := base.MigrateOptions{Issues: true, PullRequests: true, Comments: true}
	require.NoError(t, syncRepository(ctx, downloader, uploader, opts, nil, marks))

	// a new comment on each, with neither moving in the listings
	downloader.issues[0].Updated = t2
	downloader.prs[0].Updated = t2
	downloader.comments = append(downloader.comments,
		&base.Comment{IssueIndex: 300, Index: 990302, PosterID: 9990, PosterName: "external-user", Content: "second on 300", Created: t2, Updated: t2},
		&base.Comment{IssueIndex: 301, Index: 990303, PosterID: 9991, PosterName: "external-user", Content: "second on 301", Created: t2, Updated: t2},
	)
	downloader.unlisted = container.SetOf[int64](300, 301)

	marks, err = newSyncWatermarks(ctx, repo.ID, noResumeCap)
	require.NoError(t, err)
	require.NoError(t, syncRepository(ctx, downloader, uploader, opts, nil, marks))

	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: repo.ID, Index: 300})
	assert.Equal(t, timeutil.TimeStamp(t2.Unix()), issue.UpdatedUnix)
	unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: issue.ID, OriginalID: 990302})
	pull := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: repo.ID, Index: 301})
	assert.True(t, pull.IsPull)
	unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: pull.ID, OriginalID: 990303})
	assert.Equal(t, 1, unittest.GetCount(t, &issues_model.Comment{IssueID: issue.ID, OriginalID: 990300}))
}

// noResumeCap leaves the stored watermarks uncapped, as after a long run of complete syncs
var noResumeCap = timeutil.TimeStampNow() + 365*24*3600

func TestSyncWatermarksResumeFromLastCompleteSync(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	stored, err := newSyncWatermarks(ctx, repo.ID, noResumeCap)
	require.NoError(t, err)
	require.False(t, stored.issues.IsZero(), "the fixture repository has synced issues")

	// an interrupted sync wrote entities past the last complete one: resume from that one
	lastComplete := timeutil.TimeStamp(stored.issues.Unix() - 3600)
	capped, err := newSyncWatermarks(ctx, repo.ID, lastComplete)
	require.NoError(t, err)
	assert.Equal(t, time.Unix(int64(lastComplete)-int64(syncResumeSkew/time.Second), 0), capped.issues)

	// a mirror that never completed a sync starts over
	fresh, err := newSyncWatermarks(ctx, repo.ID, 0)
	require.NoError(t, err)
	assert.True(t, fresh.issues.IsZero() && fresh.pulls.IsZero() && fresh.comments.IsZero())
}

func TestCommentedEntitiesScanWithoutStoredComments(t *testing.T) {
	synced := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	downloader := &syncTestDownloader{comments: []*base.Comment{{IssueIndex: 7, Index: 1, Content: "first comment", Created: synced.Add(time.Hour), Updated: synced.Add(time.Hour)}}}
	opts := base.MigrateOptions{Issues: true, Comments: true}

	// issues are synced but none had a comment yet: a first comment must still be discovered
	issues, _, err := getCommentedEntities(t.Context(), downloader, opts, syncWatermarks{issues: synced})
	require.NoError(t, err)
	assert.Len(t, issues, 1)

	// a first sync scans nothing, the listings take everything
	issues, _, err = getCommentedEntities(t.Context(), downloader, opts, syncWatermarks{})
	require.NoError(t, err)
	assert.Empty(t, issues)
}

func TestSyncRefreshesLabelColorAndDescription(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	uploader := NewGiteaLocalUploader(ctx, doer, "user2", repo.Name)
	uploader.repo = repo
	uploader.syncMode = true
	require.NoError(t, uploader.loadExistingLabelsAndMilestones(ctx))

	// the source recolored and redescribed an existing label
	labels, err := uploader.ensureLabels(ctx, []*base.Label{{Name: "label1", Color: "112233", Description: "recolored upstream"}})
	require.NoError(t, err)
	require.Len(t, labels, 1)
	stored := unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: 1})
	assert.Equal(t, "#112233", stored.Color)
	assert.Equal(t, "recolored upstream", stored.Description)
	assert.Equal(t, "label1", stored.Name)

	// a migration (not a sync) leaves existing labels alone
	uploader.syncMode = false
	_, err = uploader.ensureLabels(ctx, []*base.Label{{Name: "label1", Color: "445566", Description: "ignored"}})
	require.NoError(t, err)
	assert.Equal(t, "#112233", unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: 1}).Color)
}

func TestSyncFillsInMilestones(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	uploader := NewGiteaLocalUploader(ctx, doer, "user2", repo.Name)
	uploader.repo = repo
	uploader.syncMode = true
	require.NoError(t, uploader.loadExistingLabelsAndMilestones(ctx))

	// an issue named the milestone before the sync knew it: a title-only, open placeholder
	placeholderID, err := uploader.ensureMilestone(ctx, "1.20.0")
	require.NoError(t, err)

	created := time.Date(2023, 1, 2, 0, 0, 0, 0, time.UTC)
	due := time.Date(2023, 6, 1, 0, 0, 0, 0, time.UTC)
	closed := time.Date(2023, 6, 20, 0, 0, 0, 0, time.UTC)
	downloader := &syncTestDownloader{milestones: []*base.Milestone{
		{Title: "1.20.0", Description: "the 1.20 release", State: "closed", Created: created, Deadline: &due, Closed: &closed},
		{Title: "1.26.0", Description: "next", State: "open", Created: created},
	}}
	opts := base.MigrateOptions{Issues: true}
	for range 2 { // a second sync updates in place, nothing is duplicated
		require.NoError(t, syncRepository(ctx, downloader, uploader, opts, nil, syncWatermarks{}))
	}

	ms := unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{ID: placeholderID})
	assert.True(t, ms.IsClosed)
	assert.Equal(t, "the 1.20 release", ms.Content)
	assert.Equal(t, timeutil.TimeStamp(due.Unix()), ms.DeadlineUnix)
	assert.Equal(t, timeutil.TimeStamp(closed.Unix()), ms.ClosedDateUnix)
	assert.Equal(t, 1, unittest.GetCount(t, &issues_model.Milestone{RepoID: repo.ID, Name: "1.20.0"}))
	next := unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{RepoID: repo.ID, Name: "1.26.0"})
	assert.False(t, next.IsClosed)
	assert.Equal(t, 1, unittest.GetCount(t, &issues_model.Milestone{RepoID: repo.ID, Name: "1.26.0"}))
}

func repoTopicNames(t *testing.T, repoID int64) []string {
	topics, err := db.Find[repo_model.Topic](t.Context(), &repo_model.FindTopicOptions{RepoID: repoID})
	require.NoError(t, err)
	names := make([]string, 0, len(topics))
	for _, topic := range topics {
		names = append(names, topic.Name)
	}
	return names
}
