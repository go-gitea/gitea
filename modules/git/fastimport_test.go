// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"strings"
	"testing"
	"time"

	"gitea.dev/modules/git/gitcmd"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestForceFastImportTags(t *testing.T) {
	ctx := t.Context()
	tagger := &Signature{Name: "Tagger", Email: "tagger@example.com", When: time.Unix(1600000000, 0).UTC()}
	repo, err := ForceFastImportWithInit(ctx, t.TempDir(), []FastImportCommit{{Ref: "refs/heads/main"}})
	require.NoError(t, err)
	require.NoError(t, ForceFastImport(ctx, repo, []FastImportCommit{{Ref: "refs/heads/other"}},
		FastImportTag{Name: "v1-commit", From: ":1", Message: "tag a commit", Tagger: tagger},
		FastImportTag{Name: "v1-tree", From: "refs/heads/main^{tree}", Message: "tag a tree without tagger"},
	))

	catFile := func(rev string) string {
		stdout, _, runErr := gitcmd.NewCommand("cat-file", "-p").AddDynamicArguments(rev).WithRepo(repo).RunStdString(ctx)
		require.NoError(t, runErr)
		return strings.TrimSpace(stdout)
	}
	otherCommitID, err := GetBranchCommitID(ctx, repo, "other")
	require.NoError(t, err)
	treeID, _, runErr := gitcmd.NewCommand("rev-parse", "refs/heads/main^{tree}").WithRepo(repo).RunStdString(ctx)
	require.NoError(t, runErr)
	treeID = strings.TrimSpace(treeID)

	assert.Equal(t, "object "+otherCommitID+"\ntype commit\ntag v1-commit\ntagger Tagger <tagger@example.com> 1600000000 +0000\n\ntag a commit", catFile("refs/tags/v1-commit"))
	assert.Equal(t, "object "+treeID+"\ntype tree\ntag v1-tree\n\ntag a tree without tagger", catFile("refs/tags/v1-tree"))
}
