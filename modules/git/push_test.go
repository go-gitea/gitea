// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPushRefSpecFromCommit(t *testing.T) {
	for _, objectFormat := range []ObjectFormat{Sha1ObjectFormat, Sha256ObjectFormat} {
		t.Run(objectFormat.Name(), func(t *testing.T) {
			if objectFormat == Sha256ObjectFormat && !DefaultFeatures().SupportHashSha256 {
				t.Skip("git version 2.42 is required to support sha256")
			}
			ctx := t.Context()
			repo, err := ForceFastImportWithInit(ctx, t.TempDir(), []FastImportCommit{
				{Ref: "refs/heads/main"},
				{Ref: "refs/heads/other"},
			}, FastImportInit{Bare: true, ObjectFormat: objectFormat.Name()})
			require.NoError(t, err)
			commitID, err := GetBranchCommitID(ctx, repo, "main")
			require.NoError(t, err)
			otherCommitID, err := GetBranchCommitID(ctx, repo, "other")
			require.NoError(t, err)
			require.NoError(t, UpdateRef(ctx, repo, BranchPrefix+commitID, otherCommitID))

			require.NoError(t, PushManaged(ctx, repo, repo, PushOptions{Branch: PushRefSpecFromCommit(commitID, BranchPrefix+"pushed")}))
			pushedCommitID, err := GetBranchCommitID(ctx, repo, "pushed")
			require.NoError(t, err)
			assert.Equal(t, commitID, pushedCommitID)

			missingCommitID := strings.Repeat("1", len(commitID))
			assert.Error(t, PushManaged(ctx, repo, repo, PushOptions{Branch: PushRefSpecFromCommit(missingCommitID, BranchPrefix+"missing")}))
			assert.False(t, IsBranchExist(ctx, repo, "missing"))
		})
	}
}
