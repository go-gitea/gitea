// Copyright 2019 The Gitea Authors. All rights reserved.
// Copyright 2018 Jonas Franz. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/graceful"
	base "gitea.dev/modules/migration"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/structs"
	"gitea.dev/services/gitdiff"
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

	err = migrateRepository(t.Context(), downloader, uploader, base.MigrateOptions{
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
	assert.Zero(t, repo_model.GetLatestReleaseID(t.Context(), uploader.repo))
	require.NoError(t, uploader.CreateReleases(t.Context(), &base.Release{TagName: "newer", Created: time.Now().Add(time.Hour)}))
	require.NoError(t, uploader.SyncTags(t.Context()))
	release := unittest.AssertExistsAndLoadBean(t, &repo_model.Release{RepoID: 1, Title: "assets"})
	assert.Equal(t, release.ID, repo_model.GetLatestReleaseID(t.Context(), uploader.repo))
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
		uploader.milestones["old"] = 2

		require.NoError(t, uploader.CreateComments(ctx,
			&base.Comment{IssueIndex: issue.Index, CommentType: "label", Content: "1", Meta: map[string]any{"LabelName": label.Name}},
			&base.Comment{IssueIndex: issue.Index, CommentType: "label", Meta: map[string]any{"LabelName": "deleted-upstream"}},
			&base.Comment{IssueIndex: issue.Index, CommentType: "milestone", Meta: map[string]any{"MilestoneTitle": milestone.Name, "OldMilestoneTitle": "old"}},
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
		unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: issue.ID, Type: issues_model.CommentTypeMilestone, MilestoneID: milestone.ID, OldMilestoneID: 2})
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

func TestGiteaUploadReviewComments(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx := t.Context()
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	other := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	pull := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	require.NoError(t, pull.LoadIssue(ctx))

	uploader := NewGiteaLocalUploader(ctx, doer, repo.OwnerName, repo.Name)
	var err error
	uploader.repo = repo
	uploader.sameApp = true
	uploader.gitRepo, err = git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer uploader.Close()
	uploader.issues[pull.Issue.Index] = pull.Issue

	headCommitID, err := uploader.gitRepo.GetBranchCommitID(ctx, "branch2")
	require.NoError(t, err)
	require.NoError(t, git.UpdateRef(ctx, repo, pull.GetGitHeadRefName(), headCommitID))
	originalCommitID, err := uploader.gitRepo.GetRefCommitID(ctx, headCommitID+"^")
	require.NoError(t, err)
	reviewsBefore := unittest.GetCount(t, &issues_model.Review{IssueID: pull.Issue.ID})

	reaction := &base.Reaction{UserID: other.ID, UserName: other.Name, Content: "+1"}
	require.NoError(t, uploader.CreateReviews(ctx, &base.Review{
		IssueIndex:   pull.Issue.Index,
		ReviewerID:   doer.ID,
		ReviewerName: doer.Name,
		State:        base.ReviewStateCommented,
		Comments: []*base.ReviewComment{
			{
				ID: 100, Content: "moved range", TreePath: "README.md", StartLine: 4, Line: 5, Resolved: true,
				OriginalStartLine: 3, OriginalLine: 4, CommitID: originalCommitID,
				DiffHunk:  "@@ -1,2 +1,4 @@\n # repo1\n \n+first source line\n+last source line",
				Reactions: []*base.Reaction{reaction},
			},
			{ID: 101, InReplyTo: 999, Content: "independent thread", TreePath: "README.md", Line: 5},
			{ID: 102, Content: "outdated", TreePath: "README.md", OriginalLine: 5, CommitID: originalCommitID, Outdated: true},
			{ID: 103, Content: "missing commit", TreePath: "README.md", OriginalLine: 1},
			{ID: 104, Content: "old side", TreePath: "README.md", Line: -1},
			{ID: 105, Content: "whole file", TreePath: "README.md"},
		},
	}, &base.Review{
		IssueIndex:   pull.Issue.Index,
		ReviewerID:   doer.ID,
		ReviewerName: doer.Name,
		State:        base.ReviewStateCommented,
		Comments: []*base.ReviewComment{
			{ID: 106, InReplyTo: 100, Content: "reply", PosterID: other.ID, PosterName: other.Name, Resolved: true, Reactions: []*base.Reaction{reaction}},
			{ID: 107, InReplyTo: 106, Content: "nested reply"},
			{ID: 108, InReplyTo: 105, Content: "plain reply", TreePath: "README.md", Line: 5},
		},
	}, &base.Review{
		IssueIndex:   pull.Issue.Index,
		ReviewerID:   doer.ID,
		ReviewerName: doer.Name,
		State:        base.ReviewStatePending,
		Comments: []*base.ReviewComment{
			{InReplyTo: 100, Content: "draft reply"},
			{Content: "draft on file", TreePath: "README.md"},
		},
	}, &base.Review{
		IssueIndex:   pull.Issue.Index,
		ReviewerID:   doer.ID,
		ReviewerName: doer.Name,
		State:        base.ReviewStateCommented,
		Dismissed:    true,
	}))

	loadComment := func(content string, kind issues_model.CommentType) *issues_model.Comment {
		t.Helper()
		comment := unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: pull.Issue.ID, Content: content})
		require.Equal(t, kind, comment.Type)
		return comment
	}
	moved := loadComment("moved range", issues_model.CommentTypeCode)
	assert.Equal(t, doer.ID, moved.PosterID)
	assert.Equal(t, doer.ID, moved.ResolveDoerID)
	assert.Equal(t, moved.ID, moved.CodeThreadID())
	assert.Equal(t, issues_model.CodeLines{Start: 4, End: 5, CommitID: headCommitID}, moved.CodeLines())
	assert.Equal(t, issues_model.CodeLines{Start: 3, End: 4, CommitID: originalCommitID}, moved.OriginalCodeLines())
	patch, err := gitdiff.CommentAsDiff(ctx, moved)
	require.NoError(t, err)
	require.Len(t, patch.Files, 1)
	assert.Equal(t, "README.md", patch.Files[0].Name)
	require.Len(t, patch.Files[0].Sections[0].Lines, 3)
	assert.Equal(t, "+last source line", patch.Files[0].Sections[0].Lines[2].Content)
	assert.Equal(t, 4, patch.Files[0].Sections[0].Lines[2].RightIdx)

	reply := loadComment("reply", issues_model.CommentTypeCode)
	assert.Equal(t, moved.ReviewID, reply.ReviewID)
	assert.Equal(t, moved.ID, reply.CodeThreadID())
	assert.Equal(t, moved.CodeLines(), reply.CodeLines())
	assert.Equal(t, moved.OriginalCodeLines(), reply.OriginalCodeLines())
	assert.Equal(t, moved.Patch, reply.Patch)
	assert.Equal(t, moved.CommitSHA, reply.CommitSHA)
	assert.Zero(t, reply.ResolveDoerID)
	assert.Equal(t, other.ID, reply.PosterID)
	unittest.AssertExistsAndLoadBean(t, &issues_model.Reaction{IssueID: pull.Issue.ID, CommentID: reply.ID, UserID: other.ID, Type: "+1"})
	assert.Equal(t, moved.ID, loadComment("nested reply", issues_model.CommentTypeCode).CodeThreadID())

	unittest.AssertExistsAndLoadBean(t, &issues_model.Reaction{IssueID: pull.Issue.ID, CommentID: moved.ID, UserID: other.ID, Type: "+1"})

	independent := loadComment("independent thread", issues_model.CommentTypeCode)
	assert.Equal(t, moved.Line, independent.Line)
	assert.Equal(t, independent.ID, independent.CodeThreadID())
	assert.Zero(t, independent.ResolveDoerID)
	outdated := loadComment("outdated", issues_model.CommentTypeCode)
	assert.True(t, outdated.Invalidated)
	assert.Equal(t, issues_model.CodeLines{Start: 5, End: 5, CommitID: originalCommitID}, outdated.CodeLines())
	assert.Contains(t, outdated.Patch, "And change for branch2")
	missing := loadComment("missing commit", issues_model.CommentTypeCode)
	assert.True(t, missing.Invalidated)
	assert.Equal(t, git.Sha1ObjectFormat.EmptyObjectID().String(), missing.CodeCommitID())
	assert.Equal(t, missing.ID, missing.CodeThreadID())
	oldSide := loadComment("old side", issues_model.CommentTypeCode)
	assert.Equal(t, issues_model.CodeLines{Start: -1, End: -1, CommitID: pull.MergeBase}, oldSide.CodeLines())
	loadComment("Comment on `README.md`:\n\nwhole file", issues_model.CommentTypeComment)
	loadComment("plain reply", issues_model.CommentTypeComment)
	require.NoError(t, git.RemoveRef(ctx, repo, pull.GetGitHeadRefName()))
	require.NoError(t, uploader.CreateReviews(ctx, &base.Review{
		IssueIndex:   pull.Issue.Index,
		ReviewerID:   doer.ID,
		ReviewerName: doer.Name,
		State:        base.ReviewStateCommented,
		Comments:     []*base.ReviewComment{{Content: "lost anchor", TreePath: "README.md", Line: -3}},
	}))
	loadComment("Comment on `README.md` line 3:\n\nlost anchor", issues_model.CommentTypeComment)
	unittest.AssertCount(t, &issues_model.Review{IssueID: pull.Issue.ID}, reviewsBefore+3)
	unittest.AssertNotExistsBean(t, &issues_model.Comment{IssueID: pull.Issue.ID, Content: "draft reply"})
	unittest.AssertNotExistsBean(t, &issues_model.Comment{IssueID: pull.Issue.ID, Content: "Comment on `README.md`:\n\ndraft on file"})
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
	assert.False(t, uploader.gitRepo.IsBranchExist(ctx, "fork-owner/feature"))
	refCommitID, err := uploader.gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
	require.NoError(t, err)
	assert.Equal(t, headCommitID, refCommitID)
	dumpedPR := &base.PullRequest{
		Number: 98, State: "open", EnsuredSafe: true, Base: pr.Base,
		Head: base.PullRequestBranch{OwnerName: "fork-owner", RepoName: "repo", Ref: repo.DefaultBranch, CloneURL: gitrepo.RepoLocalPath(repo)},
	}
	dumper := &RepositoryDumper{gitRepo: uploader.gitRepo}
	require.NoError(t, dumper.handlePullRequest(ctx, dumpedPR))
	assert.False(t, uploader.gitRepo.IsBranchExist(ctx, "fork-owner/"+repo.DefaultBranch))
	assert.True(t, dumpedPR.HeadUntrusted)
	assert.Equal(t, headCommitID, dumpedPR.Head.SHA)
	remotes, _, err := gitcmd.NewCommand("remote").WithRepo(repo).RunStdString(ctx)
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(remotes))
}

func TestGiteaMigrateAgitHead(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	uploader := NewGiteaLocalUploader(ctx, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1}), repo.OwnerName, repo.Name)
	uploader.repo = repo

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/version":
			_, _ = w.Write([]byte(`{"version":"1.27.0"}`))
		case "/api/v1/repos/user2/repo1/pulls":
			_, _ = w.Write([]byte(`[{"user":{},"head":{"label":"","ref":"feature","repo":{"name":"repo1","owner":{"login":"user2"}}},"base":{}}]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer server.Close()
	downloader, err := NewGiteaDownloader(ctx, server.URL, repo.FullName(), "", "", "")
	require.NoError(t, err)
	listedAgit, _, err := downloader.GetPullRequests(ctx, 1, 1)
	require.NoError(t, err)
	require.Len(t, listedAgit, 1)
	imported, err := uploader.newPullRequest(ctx, listedAgit[0])
	require.NoError(t, err)
	assert.Equal(t, issues_model.PullRequestFlowAGit, imported.Flow)
}
