// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/markup"
	repo_service "gitea.dev/services/repository"

	_ "gitea.dev/models/actions"
	_ "gitea.dev/modules/markup/orgmode"

	"github.com/stretchr/testify/assert"
)

func TestMain(m *testing.M) {
	markup.RefreshFileNamePatterns()
	unittest.MainTest(m)
}

func TestRepository_InitWiki(t *testing.T) {
	unittest.PrepareTestEnv(t)
	// repo1 already has a wiki
	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	assert.NoError(t, InitWiki(t.Context(), repo1))

	// repo2 does not already have a wiki
	repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	repo2.DefaultWikiBranch = "wiki-main"
	assert.NoError(t, InitWiki(t.Context(), repo2))
	assert.True(t, repo_service.HasWiki(t.Context(), repo2))
	branch, err := git.GetDefaultBranch(t.Context(), repo2.WikiStorageRepo())
	assert.NoError(t, err)
	assert.Equal(t, "wiki-main", branch)
}

func TestEntryMetaWebDirLink(t *testing.T) {
	assert.Equal(t, "", (&EntryMeta{WebLink: "Home"}).WebDirLink())
	assert.Equal(t, "dir/sub", (&EntryMeta{WebLink: "dir/sub/Page"}).WebDirLink())
	assert.Equal(t, "dir/sub", (&EntryMeta{WebLink: "dir/sub", IsDir: true}).WebDirLink())
}
