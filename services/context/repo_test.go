// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package context

import (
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
	lookups := 0
	getRefNameFromPath(&Repository{}, strings.Repeat("/", 300)+strings.Repeat("a/", 300), func(string) bool {
		lookups++
		return false
	})
	assert.LessOrEqual(t, lookups, maxRefNameLengthInPath)

	// the limit is in characters, not bytes
	repo := &Repository{}
	refName := strings.Repeat("é", maxRefNameLengthInPath-2) + "/x"
	assert.Equal(t, refName, getRefNameFromPath(repo, "//"+refName+"/dir//file", func(candidate string) bool {
		return candidate == refName
	}))
	assert.Equal(t, "dir//file", repo.TreePath)
}
