// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	base "gitea.dev/modules/migration"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/require"
)

func TestDumpValidationRoundTrip(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	dumper, err := NewRepositoryDumper(ctx, dir, "owner", "repo", base.MigrateOptions{})
	require.NoError(t, err)
	created := time.Date(2025, 3, 10, 12, 0, 0, 0, time.UTC)
	require.NoError(t, dumper.CreateIssues(ctx, &base.Issue{
		Number: 7, ForeignIndex: 7, Title: "Round trip", PosterID: 3, PosterName: "author",
		State: "open", Created: created, Updated: created,
		Labels: []*base.Label{{Name: "bug"}}, Reactions: []*base.Reaction{{UserID: 3, Content: "+1"}},
	}))
	require.NoError(t, dumper.CreateMilestones(ctx, &base.Milestone{
		Title: "No deadline", State: "open", Created: created,
	}))
	// GitLab issues and merge requests can share a source number.
	require.NoError(t, dumper.CreatePullRequests(ctx, &base.PullRequest{Number: 8, ForeignIndex: 7, EnsuredSafe: true}))
	require.NoError(t, dumper.CreateComments(ctx, &base.Comment{IssueIndex: 7}, &base.Comment{IssueIndex: 8}))
	require.NoError(t, dumper.CreateReviews(ctx, &base.Review{IssueIndex: 8}))
	dumper.Close()

	for _, tc := range []struct {
		name       string
		validation bool
	}{{"default", false}, {"validated", true}} {
		t.Run(tc.name, func(t *testing.T) {
			restore, err := NewRepositoryRestorer(ctx, filepath.Join(dir, "owner", "repo"), "owner", "copy", tc.validation)
			require.NoError(t, err)
			t.Run("issue", func(t *testing.T) {
				issues, _, err := restore.GetIssues(ctx, 1, 10)
				require.NoError(t, err)
				require.Len(t, issues, 1)
				require.Equal(t, int64(7), issues[0].ForeignIndex)
			})
			t.Run("renumbered pull request", func(t *testing.T) {
				if tc.validation {
					require.NoError(t, restore.validateMetadata(ctx, base.MigrateOptions{Issues: true, PullRequests: true, Comments: true}))
				}
				pulls, _, err := restore.GetPullRequests(ctx, 1, 10)
				require.NoError(t, err)
				require.Len(t, pulls, 1)
				pr := pulls[0]
				comments, _, err := restore.GetComments(ctx, pr)
				require.NoError(t, err)
				require.Len(t, comments, 1)
				require.Equal(t, pr.Number, comments[0].IssueIndex)
				reviews, err := restore.GetReviews(ctx, pr)
				require.NoError(t, err)
				require.Len(t, reviews, 1)
				require.Equal(t, pr.Number, reviews[0].IssueIndex)
			})
			t.Run("milestone", func(t *testing.T) {
				milestones, err := restore.GetMilestones(ctx)
				require.NoError(t, err)
				require.Len(t, milestones, 1)
				require.Nil(t, milestones[0].Deadline)
				require.Nil(t, milestones[0].Updated)
			})
		})
	}
}

func TestRestoreReleaseAssetWithNullMetadata(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx := t.Context()
	dir := t.TempDir()
	require.NoError(t, git.InitRepositoryLocal(ctx, filepath.Join(dir, "git"), true, "sha1", "main"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "repo.yml"), []byte("name: example\n"), 0o600))
	dumper, err := NewRepositoryDumper(ctx, dir, "", "", base.MigrateOptions{ReleaseAssets: true})
	require.NoError(t, err)
	require.NoError(t, dumper.CreateReleases(ctx, &base.Release{
		TagName: "v1",
		Assets: []*base.ReleaseAsset{{
			Name: "pkg.bin",
			DownloadFunc: func() (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader("data")), nil
			},
		}},
	}))
	dumper.Close()

	const name = "restore-null-asset"
	require.NoError(t, RestoreRepository(ctx, dir, "user2", name, []string{"releases", "release_assets"}, true))
	repo, err := repo_model.GetRepositoryByOwnerAndName(ctx, "user2", name)
	require.NoError(t, err)
	asset := unittest.AssertExistsAndLoadBean(t, &repo_model.Attachment{RepoID: repo.ID, Name: "pkg.bin"})
	require.EqualValues(t, 4, asset.Size)
	require.Zero(t, asset.DownloadCount)
}

func TestDumpValidationBeforeCreatingDestination(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx := t.Context()
	dir := t.TempDir()
	require.NoError(t, git.InitRepositoryLocal(ctx, filepath.Join(dir, "git"), true, "sha1", "main"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "repo.yml"), []byte("name: example\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "milestone.yml"), []byte("- title: incomplete\n"), 0o600))
	const name = "restore-validation-repro"
	err := RestoreRepository(ctx, dir, "user2", name, []string{"milestones"}, true)
	require.ErrorContains(t, err, "missing properties")
	_, err = repo_model.GetRepositoryByOwnerAndName(ctx, "user2", name)
	require.True(t, repo_model.IsErrRepoNotExist(err))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "milestone.yml"), []byte("[]\n"), 0o600))
	dumper, err := NewRepositoryDumper(ctx, dir, "", "", base.MigrateOptions{})
	require.NoError(t, err)
	require.NoError(t, dumper.CreateIssues(ctx, &base.Issue{Number: 1, Title: "Issue", State: "open"}))
	dumper.Close()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "comments"), 0o700))
	comments := filepath.Join(dir, "comments", "1.yml")
	require.NoError(t, os.WriteFile(comments, []byte("- issue_index: 999\n  content: misplaced\n"), 0o600))
	units := []string{"milestones", "issues", "comments"}
	err = RestoreRepository(ctx, dir, "user2", name, units, true)
	require.ErrorContains(t, err, "comments/1.yml: comment 1 has issue_index 999, expected 1")
	_, err = repo_model.GetRepositoryByOwnerAndName(ctx, "user2", name)
	require.True(t, repo_model.IsErrRepoNotExist(err))

	require.NoError(t, os.WriteFile(comments, []byte("- issue_index: 1\n  content: corrected\n"), 0o600))
	require.NoError(t, RestoreRepository(ctx, dir, "user2", name, units, true), "retry with corrected dump")
}

func TestValidateSelectedDumpMetadata(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		file    string
		content string
		opts    base.MigrateOptions
	}{
		{"label.yml", "- color: red", base.MigrateOptions{Labels: true}},
		{"release.yml", "- tag_name: v1\n  assets: [{name: pkg}]", base.MigrateOptions{Releases: true}},
		{"release.yml", "- tag_name: v1\n  assets: [{size: 1.5, download_count: null}]", base.MigrateOptions{Releases: true}},
		{"release.yml", "- tag_name: v1\n  assets: [{size: null, download_count: 1.5}]", base.MigrateOptions{Releases: true}},
		{"pull_request.yml", "- title: missing number", base.MigrateOptions{PullRequests: true}},
		{"comments/1.yml", "- content: missing issue_index", base.MigrateOptions{Issues: true, Comments: true}},
		{"comments/2.yml", "- content: missing issue_index", base.MigrateOptions{PullRequests: true, Comments: true}},
		{"comments/2.yml", "- issue_index: 2\n- issue_index: 1", base.MigrateOptions{Issues: true, PullRequests: true, Comments: true}},
		{"reviews/2.yml", "- issue_index: 1", base.MigrateOptions{Issues: true, PullRequests: true, Comments: true}},
		{"reviews/2.yml", "- issue_index: 2\n  comments: [null]", base.MigrateOptions{PullRequests: true, Comments: true}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, contents string) {
				t.Helper()
				path := filepath.Join(dir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
			}
			write("repo.yml", "name: example")
			write("issue.yml", `- {number: 1, foreignindex: 10, poster_id: 3, poster_name: author, title: title, content: body, state: open, is_locked: false, created: 2025-01-01T00:00:00Z, updated: 2025-01-01T00:00:00Z}`)
			write("pull_request.yml", "- {number: 2, foreignindex: 11}")
			write(tc.file, tc.content)
			r, err := NewRepositoryRestorer(ctx, dir, "owner", "copy", true)
			require.NoError(t, err)
			require.ErrorContains(t, r.validateMetadata(ctx, tc.opts), tc.file)
			// Restoring parent records alone skips their comments and reviews.
			other := base.MigrateOptions{Issues: true, PullRequests: tc.file != "pull_request.yml"}
			require.NoError(t, r.validateMetadata(ctx, other))
		})
	}
}

func TestRestoreUsesValidatedMetadata(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "repo.yml"), []byte("description: original"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "release.yml"), []byte("- tag_name: v1\n  assets: [{name: pkg, size: 0, download_count: 0, download_url: pkg.bin}]"), 0o600))
	r, err := NewRepositoryRestorer(ctx, dir, "owner", "copy", true)
	require.NoError(t, err)
	require.NoError(t, r.prepareMetadata(ctx, base.MigrateOptions{Releases: true, Labels: true}, t.TempDir()))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "repo.yml"), []byte("description: replaced"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "label.yml"), []byte("- name: added-later"), 0o600))
	require.NoError(t, os.Remove(filepath.Join(dir, "release.yml")))
	repo, err := r.GetRepoInfo(ctx)
	require.NoError(t, err)
	require.Equal(t, "original", repo.Description)
	labels, err := r.GetLabels(ctx)
	require.NoError(t, err)
	require.Empty(t, labels)
	releases, err := r.GetReleases(ctx)
	require.NoError(t, err)
	require.Len(t, releases, 1)
	require.Len(t, releases[0].Assets, 1)
	require.Equal(t, util.FilePathToURL(filepath.Join(dir, "pkg.bin")).String(), *releases[0].Assets[0].DownloadURL)
}
