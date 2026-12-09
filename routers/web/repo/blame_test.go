// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"slices"
	"strings"
	"testing"

	"gitea.dev/models/gituser"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
)

func TestRenderBlame(t *testing.T) {
	unittest.PrepareTestEnv(t)

	ctx, _ := contexttest.MockContext(t, "/user2/repo1/blame/branch/master/README.md")
	contexttest.LoadRepo(t, ctx, 1)
	contexttest.LoadRepoCommit(t, ctx)
	contexttest.LoadGitRepo(t, ctx)
	defer ctx.Repo.GitRepo.Close()

	sha := ctx.Repo.Commit.ID.String()
	blameParts := []*git.BlamePart{{Sha: sha, Lines: []string{"a"}}, {Sha: sha, Lines: []string{"b"}}}
	renderBlame(ctx, blameParts, processBlameParts(ctx, blameParts))
	rows, _ := ctx.Data["BlameRows"].([]*blameRow)
	assert.Same(t, rows[0].AvatarStackData.Participants[0], rows[1].AvatarStackData.Participants[0])
	assert.Empty(t, rows[0].AvatarStackData.SearchByEmailLink)
	assert.Less(t, testing.AllocsPerRun(1, func() { processBlameParts(ctx, slices.Repeat(blameParts, 100)) }), 2*testing.AllocsPerRun(1, func() { processBlameParts(ctx, blameParts) }))

	br := &blameRow{}
	renderBlameFillFirstBlameRow("", &git.BlamePart{}, &gituser.UserCommit{GitCommit: &git.Commit{CommitMessage: git.CommitMessage{MessageRaw: strings.Repeat("a", 2000)}, Author: &git.Signature{}}}, br)
	assert.Len(t, br.CommitMessage, 1024)
}
