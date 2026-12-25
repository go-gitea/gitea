// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"os"
	"path/filepath"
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
	require.NoError(t, RestoreRepository(ctx, dir, "user2", name, []string{"milestones"}, true), "retry with corrected dump")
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
		{"pull_request.yml", "- title: missing number", base.MigrateOptions{PullRequests: true}},
		{"comments/10.yml", "- content: missing issue_index", base.MigrateOptions{Issues: true, Comments: true}},
		{"comments/11.yml", "- content: missing issue_index", base.MigrateOptions{PullRequests: true, Comments: true}},
		{"reviews/11.yml", "- issue_index: 2\n  comments: [null]", base.MigrateOptions{PullRequests: true, Comments: true}},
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
