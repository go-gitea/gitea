// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"strings"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"

	"github.com/stretchr/testify/assert"
)

func TestEditorUtils(t *testing.T) {
	unittest.PrepareTestEnv(t)
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	t.Run("getUniquePatchBranchName", func(t *testing.T) {
		branchName := getUniquePatchBranchName(t.Context(), "user2", repo)
		assert.Equal(t, "user2-patch-1", branchName)
	})
	t.Run("getClosestParentWithFiles", func(t *testing.T) {
		gitRepo, _ := git.OpenRepository(t.Context(), repo)
		defer gitRepo.Close()
		treePath := getClosestParentWithFiles(t.Context(), gitRepo, "sub-home-md-img-check", "docs/foo/bar")
		assert.Equal(t, "docs", treePath)
		treePath = getClosestParentWithFiles(t.Context(), gitRepo, "sub-home-md-img-check", "any/other")
		assert.Empty(t, treePath)
	})
	t.Run("getParentTreeFields", func(t *testing.T) {
		treeNames, treePaths := getParentTreeFields("a/bc/d")
		assert.Equal(t, []string{"a", "bc", "d"}, treeNames)
		assert.Equal(t, []string{"a", "a/bc", "a/bc/d"}, treePaths)

		// the paths share the memory of the tree path, so only the two slices are allocated
		longTreePath := strings.Repeat("a/", 1000)
		assert.LessOrEqual(t, testing.AllocsPerRun(1, func() { getParentTreeFields(longTreePath) }), float64(2))
	})
	t.Run("editorContentWithLineEnding", func(t *testing.T) {
		posted := "a\r\nb\r\n"
		assert.Equal(t, "a\r\nb\r\n", editorContentWithLineEnding(posted, "x\r\ny\r\n", ""))
		assert.Equal(t, "a\r\nb\r\n", editorContentWithLineEnding(posted, "x\r\ny\r\nz\n", "lf"))
		assert.Equal(t, "a\nb\n", editorContentWithLineEnding(posted, "x\r\ny\n", ""))
		assert.Equal(t, "a\r\nb\r\n", editorContentWithLineEnding(posted, "x\r\ny\n", "crlf"))
		assert.Equal(t, "a\r\nb\r\n", editorContentWithLineEnding("a\nb\n", "x\r\ny\r\n", ""))
	})
}
