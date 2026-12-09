// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package context

import (
	"slices"
	"strings"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

func TestCompareHeadRef(t *testing.T) {
	defer test.MockVariableValue(&setting.Repository.AllowForkIntoSameOwner, false)()
	baseRepo := &repo_model.Repository{ID: 1, OwnerID: 100, OwnerName: "base-owner", Name: "base-repo"}
	sameRepo := baseRepo
	sameOwner := &repo_model.Repository{ID: 2, OwnerID: 100, OwnerName: "head-owner", Name: "head-repo"}
	diffOwner := &repo_model.Repository{ID: 2, OwnerID: 101, OwnerName: "head-owner", Name: "head-repo"}

	assert.Equal(t, "my-branch", CompareHeadRef(baseRepo, sameRepo, "my-branch"))
	assert.Equal(t, "head-owner/head-repo:my-branch", CompareHeadRef(baseRepo, sameOwner, "my-branch"))
	assert.Equal(t, "head-owner:my-branch", CompareHeadRef(baseRepo, diffOwner, "my-branch"))
	setting.Repository.AllowForkIntoSameOwner = true
	assert.Equal(t, "head-owner/head-repo:my-branch", CompareHeadRef(baseRepo, diffOwner, "my-branch"))
}

func TestGetRefNameFromPath(t *testing.T) {
	lookup := func(path string, refs ...string) (refName, treePath string, lookups int) {
		repo := &Repository{}
		refName = getRefNameFromPath(repo, path, func(s string) bool {
			lookups++
			return slices.Contains(refs, s)
		})
		return refName, repo.TreePath, lookups
	}

	refName, treePath, _ := lookup("//feature/x/dir/file.txt", "feature/x")
	assert.Equal(t, "feature/x", refName)
	assert.Equal(t, "dir/file.txt", treePath)

	longRef := strings.Repeat("中", maxRefNameLengthInPath)
	refName, treePath, _ = lookup(longRef+"/file.txt", longRef)
	assert.Equal(t, longRef, refName)
	assert.Equal(t, "file.txt", treePath)

	for _, path := range []string{strings.Repeat("a/", 100000), strings.Repeat("/", 100000) + "a"} {
		_, _, lookups := lookup(path)
		assert.LessOrEqual(t, lookups, maxRefNameLengthInPath)
	}
}
