// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	gocontext "context"
	"slices"
	"strings"
	"testing"
	"time"

	"gitea.dev/models/gituser"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/test"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBlame(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx, _ := contexttest.MockContext(t, "/user2/repo1/blame/branch/master/README.md")
	contexttest.LoadRepo(t, ctx, 1)
	contexttest.LoadRepoCommit(t, ctx)
	contexttest.LoadGitRepo(t, ctx)
	defer ctx.Repo.GitRepo.Close()

	sha := ctx.Repo.Commit.ID.String()
	partsOfSameCommit := []*git.BlamePart{{Sha: sha, Lines: []string{"a"}}, {Sha: sha, Lines: []string{"b"}}}

	t.Run("AvatarStackIsBuiltOncePerCommit", func(t *testing.T) {
		renderBlame(ctx, partsOfSameCommit, processBlameParts(ctx, partsOfSameCommit))

		rows, _ := ctx.Data["BlameRows"].([]*blameRow)
		require.Len(t, rows, 2)
		require.NotNil(t, rows[0].AvatarStackData)
		assert.Same(t, rows[0].AvatarStackData, rows[1].AvatarStackData)
	})

	t.Run("CommitIsLoadedOncePerCommit", func(t *testing.T) {
		// a file can have far more blame parts than commits, so nothing may be loaded or allocated per part
		manyParts := slices.Repeat(partsOfSameCommit, 1000)
		allocs := testing.AllocsPerRun(1, func() { processBlameParts(ctx, manyParts) })
		assert.Less(t, allocs, float64(len(manyParts)))
	})

	t.Run("LongCommitMessageIsCut", func(t *testing.T) {
		commit := &gituser.UserCommit{GitCommit: &git.Commit{
			CommitMessage: git.CommitMessage{MessageRaw: strings.Repeat("a", 2000)},
			Author:        &git.Signature{},
		}}
		row := &blameRow{}
		renderBlameFillFirstBlameRow("", &git.BlamePart{}, commit, row)
		assert.Equal(t, strings.Repeat("a", 1021)+"…", row.CommitMessage)
	})

	t.Run("TimeoutReportsUsedIgnoreRevs", func(t *testing.T) {
		require.NoError(t, git.ForceFastImport(ctx, ctx.Repo.Repository.CodeStorageRepo(), []git.FastImportCommit{{
			Ref:   "refs/heads/ignore-revs",
			Files: []git.FastImportFile{{Path: ".git-blame-ignore-revs"}, {Path: "a.txt", Content: "a\n"}},
		}}))
		var err error
		ctx.Repo.Commit, err = ctx.Repo.GitRepo.GetBranchCommit(ctx, "ignore-revs")
		require.NoError(t, err)
		ctx.Repo.TreePath = "a.txt"

		defer test.MockVariableValue(&git.BlameTimeout, time.Nanosecond)()
		result, err := performBlame(ctx, false)
		require.ErrorIs(t, err, gocontext.DeadlineExceeded)
		require.NotNil(t, result)
		assert.True(t, result.UsesIgnoreRevs)
	})
}
