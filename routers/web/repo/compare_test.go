// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"net/http"
	"strings"
	"testing"

	asymkey_model "gitea.dev/models/asymkey"
	git_model "gitea.dev/models/git"
	"gitea.dev/models/gituser"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/contexttest"
	git_service "gitea.dev/services/git"
	"gitea.dev/services/gitdiff"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAttachCommentsToLines(t *testing.T) {
	section := &gitdiff.DiffSection{
		Lines: []*gitdiff.DiffLine{
			{LeftIdx: 5, RightIdx: 10},
			{LeftIdx: 6, RightIdx: 11},
		},
	}

	lineComments := map[int64][]*issues_model.Comment{
		-5: {{ID: 100, CreatedUnix: 1000}},                               // left side comment
		10: {{ID: 200, CreatedUnix: 2000}},                               // right side comment
		11: {{ID: 300, CreatedUnix: 1500}, {ID: 301, CreatedUnix: 2500}}, // multiple comments
	}

	attachCommentsToLines(section, lineComments)

	// First line should have left and right comments
	assert.Len(t, section.Lines[0].Comments, 2)
	assert.Equal(t, int64(100), section.Lines[0].Comments[0].ID)
	assert.Equal(t, int64(200), section.Lines[0].Comments[1].ID)

	// Second line should have two comments, sorted by creation time
	assert.Len(t, section.Lines[1].Comments, 2)
	assert.Equal(t, int64(300), section.Lines[1].Comments[0].ID)
	assert.Equal(t, int64(301), section.Lines[1].Comments[1].ID)
}

func TestNewPullRequestTitleContent(t *testing.T) {
	ci := &git_service.CompareInfo{HeadRef: "refs/heads/head-branch"}

	mockCommit := func(msg string) *git_model.SignCommitWithStatuses {
		return &git_model.SignCommitWithStatuses{
			SignCommit: &asymkey_model.SignCommit{
				UserCommit: &gituser.UserCommit{
					GitCommit: &git.Commit{
						CommitMessage: git.CommitMessage{MessageRaw: msg},
					},
				},
			},
		}
	}

	// no commit
	title, content := prepareNewPullRequestTitleContent(ci, nil, setting.RepoPRTitleSourceAuto)
	assert.Equal(t, "Head branch", title)
	assert.Empty(t, content)

	title, content = prepareNewPullRequestTitleContent(ci, nil, setting.RepoPRTitleSourceFirstCommit)
	assert.Equal(t, "Head branch", title)
	assert.Empty(t, content)

	title, content = prepareNewPullRequestTitleContent(ci, nil, setting.RepoPRTitleSourceBranchName)
	assert.Equal(t, "head-branch", title)
	assert.Empty(t, content)

	// single commit
	title, content = prepareNewPullRequestTitleContent(ci, []*git_model.SignCommitWithStatuses{mockCommit("single-commit-title\nbody")}, setting.RepoPRTitleSourceAuto)
	assert.Equal(t, "single-commit-title", title)
	assert.Equal(t, "body", content)

	title, content = prepareNewPullRequestTitleContent(ci, []*git_model.SignCommitWithStatuses{mockCommit("single-commit-title\nbody")}, setting.RepoPRTitleSourceFirstCommit)
	assert.Equal(t, "single-commit-title", title)
	assert.Equal(t, "body", content)

	// multiple commits
	commits := []*git_model.SignCommitWithStatuses{
		// ordered from newest to oldest
		mockCommit("title2\nbody2"),
		mockCommit("title1\nbody1"),
	}
	title, content = prepareNewPullRequestTitleContent(ci, commits, setting.RepoPRTitleSourceAuto)
	assert.Equal(t, "Head branch", title)
	assert.Empty(t, content)

	title, content = prepareNewPullRequestTitleContent(ci, commits, setting.RepoPRTitleSourceFirstCommit)
	assert.Equal(t, "title1", title)
	assert.Empty(t, content)

	// title string handling
	title, content = prepareNewPullRequestTitleContent(ci, []*git_model.SignCommitWithStatuses{mockCommit("title-" + strings.Repeat("a", 255))}, setting.RepoPRTitleSourceFirstCommit)
	assert.Equal(t, "title-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa…", title)
	assert.Equal(t, "…aaaaaaaaa\n", content)

	title, content = prepareNewPullRequestTitleContent(ci, []*git_model.SignCommitWithStatuses{mockCommit("title \xf0\nbody \xf0")}, setting.RepoPRTitleSourceFirstCommit)
	assert.Equal(t, "title ð", title)
	assert.Equal(t, "body ð", content)
}

func TestAutoTitleFromBranchName(t *testing.T) {
	cases := []struct {
		branch string
		want   string
	}{
		{"fix/the-bug", "Fix/the bug"},
		{"Already-Capitalized", "Already capitalized"},
		{"ALL-CAPS-BRANCH", "All caps branch"},
		{"FixHTMLBug", "Fix html bug"},
		{"MixedCase-Name", "Mixed case name"},
		{"fooBar-baz", "Foo bar baz"},
		{"foo/BAR", "Foo/bar"},
		{"_leading-underscore", "Leading underscore"},
		{"CamelCase", "Camel case"},
		{"foo--double-dash", "Foo double dash"},
		{"123-fix", "123 fix"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, autoTitleFromBranchName(c.branch), "branch: %q", c.branch)
	}
}

func TestPullsNewRedirect(t *testing.T) {
	defer test.MockVariableValue(&setting.Repository.AllowForkIntoSameOwner, false)()

	run := func(t *testing.T, headRepo *repo_model.Repository, branch string) (int, string) {
		t.Helper()
		ctx, resp := contexttest.MockContext(t, "/"+headRepo.FullName()+"/pulls/new/"+branch)
		ctx.Repo.Repository = headRepo
		ctx.SetPathParam("*", branch)
		PullsNewRedirect(ctx)
		return resp.Code, resp.Header().Get("Location")
	}

	t.Run("fork with active base repo", func(t *testing.T) {
		baseRepo := &repo_model.Repository{
			ID:            10,
			OwnerID:       100,
			OwnerName:     "base-owner",
			Name:          "base-repo",
			DefaultBranch: "main",
			Units:         []*repo_model.RepoUnit{{Type: unit.TypePullRequests}},
		}
		headRepo := &repo_model.Repository{
			ID:            11,
			OwnerID:       101,
			OwnerName:     "fork-owner",
			Name:          "fork-repo",
			DefaultBranch: "main",
			IsFork:        true,
			ForkID:        baseRepo.ID,
			BaseRepo:      baseRepo,
			Units:         []*repo_model.RepoUnit{{Type: unit.TypePullRequests}},
		}
		code, loc := run(t, headRepo, "feature")
		assert.Equal(t, http.StatusSeeOther, code)
		assert.Equal(t, "/base-owner/base-repo/compare/main...fork-owner:feature?expand=1", loc)
	})

	t.Run("fork with archived base repo falls back to fork", func(t *testing.T) {
		baseRepo := &repo_model.Repository{
			ID:            10,
			OwnerID:       100,
			OwnerName:     "base-owner",
			Name:          "base-repo",
			DefaultBranch: "main",
			IsArchived:    true,
			Units:         []*repo_model.RepoUnit{{Type: unit.TypePullRequests}},
		}
		headRepo := &repo_model.Repository{
			ID:            11,
			OwnerID:       101,
			OwnerName:     "fork-owner",
			Name:          "fork-repo",
			DefaultBranch: "main",
			IsFork:        true,
			ForkID:        baseRepo.ID,
			BaseRepo:      baseRepo,
			Units:         []*repo_model.RepoUnit{{Type: unit.TypePullRequests}},
		}
		code, loc := run(t, headRepo, "feature")
		assert.Equal(t, http.StatusSeeOther, code)
		assert.Equal(t, "/fork-owner/fork-repo/compare/main...feature?expand=1", loc)
	})

	t.Run("fork with pulls disabled on base repo falls back to fork", func(t *testing.T) {
		baseRepo := &repo_model.Repository{
			ID:            10,
			OwnerID:       100,
			OwnerName:     "base-owner",
			Name:          "base-repo",
			DefaultBranch: "main",
			Units:         []*repo_model.RepoUnit{{Type: unit.TypeCode}},
		}
		headRepo := &repo_model.Repository{
			ID:            11,
			OwnerID:       101,
			OwnerName:     "fork-owner",
			Name:          "fork-repo",
			DefaultBranch: "main",
			IsFork:        true,
			ForkID:        baseRepo.ID,
			BaseRepo:      baseRepo,
			Units:         []*repo_model.RepoUnit{{Type: unit.TypePullRequests}},
		}
		code, loc := run(t, headRepo, "feature")
		assert.Equal(t, http.StatusSeeOther, code)
		assert.Equal(t, "/fork-owner/fork-repo/compare/main...feature?expand=1", loc)
	})

	t.Run("fork with missing base repo falls back to fork", func(t *testing.T) {
		require.NoError(t, unittest.PrepareTestDatabase())
		headRepo := &repo_model.Repository{
			ID:            11,
			OwnerID:       101,
			OwnerName:     "fork-owner",
			Name:          "fork-repo",
			DefaultBranch: "main",
			IsFork:        true,
			ForkID:        999999,
			Units:         []*repo_model.RepoUnit{{Type: unit.TypePullRequests}},
		}
		code, loc := run(t, headRepo, "feature")
		assert.Equal(t, http.StatusSeeOther, code)
		assert.Equal(t, "/fork-owner/fork-repo/compare/main...feature?expand=1", loc)
	})
}
