// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"strings"
	"testing"

	"gitea.dev/models/gituser"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBlame(t *testing.T) {
	t.Run("ReuseCommitAndAvatars", func(t *testing.T) {
		unittest.PrepareTestEnv(t)
		ctx, _ := contexttest.MockContext(t, "/user2/repo1/blame/branch/master/README.md")
		contexttest.LoadRepo(t, ctx, 1)
		contexttest.LoadRepoCommit(t, ctx)
		contexttest.LoadGitRepo(t, ctx)
		defer ctx.Repo.GitRepo.Close()

		sha := ctx.Repo.Commit.ID.String()
		parts := []*git.BlamePart{{Sha: sha, Lines: []string{"a"}}, {Sha: sha, Lines: []string{"b"}}}
		commits := processBlameParts(ctx, parts)
		require.NotNil(t, commits[sha])
		assert.Same(t, ctx.Repo.Commit, commits[sha].GitCommit)

		renderBlame(ctx, parts, commits)
		rows, _ := ctx.Data["BlameRows"].([]*blameRow)
		require.Len(t, rows, 2)
		require.NotNil(t, rows[0].AvatarStackData)
		assert.Same(t, commits[sha].AvatarStackData, rows[0].AvatarStackData)
		assert.Same(t, rows[0].AvatarStackData, rows[1].AvatarStackData)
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
}
