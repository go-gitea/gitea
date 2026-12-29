// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPushFromCommit(t *testing.T) {
	ctx := t.Context()
	repo, err := ForceFastImportWithInit(ctx, t.TempDir(), []FastImportCommand{
		{Ref: "refs/heads/main"},
		{Ref: "refs/heads/other"},
	})
	require.NoError(t, err)
	commitID, err := GetBranchCommitID(ctx, repo, "main")
	require.NoError(t, err)
	otherCommitID, err := GetBranchCommitID(ctx, repo, "other")
	require.NoError(t, err)

	// a branch named after the commit ID must not be pushed in place of the commit
	require.NoError(t, UpdateRef(ctx, repo, BranchPrefix+commitID, otherCommitID))
	require.NoError(t, PushManaged(ctx, repo, repo, PushOptions{FromCommit: commitID, ToRefName: BranchPrefix + "pushed"}))
	pushedCommitID, err := GetBranchCommitID(ctx, repo, "pushed")
	require.NoError(t, err)
	assert.Equal(t, commitID, pushedCommitID)
}
