// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	"path"
	"strings"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/markup"
	repo_service "gitea.dev/services/repository"

	_ "gitea.dev/models/actions"
	_ "gitea.dev/modules/markup/orgmode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	markup.RefreshFileNamePatterns()
	unittest.MainTest(m)
}

func TestWikiPaths(t *testing.T) {
	for _, tt := range []struct{ title, filename string }{
		{"Café/中文", "Café%2F中文.md"},
		{"a+b & c", "a+b & c.md"},
		{`a%:<b>?*"|\`, "a%25%3A%3Cb%3E%3F%2A%22%7C%5C.md"},
		{"CON", "%43ON.md"},
		{".git/page", ".git%2Fpage.md"},
		{"a./b", "a.%2Fb.md"},
		{"..", "unnamed.md"},
	} {
		t.Run(tt.title, func(t *testing.T) {
			name := UserTitleToWebPath("", tt.title)
			assert.Equal(t, tt.filename, WebPathToGitPath(name))
			exact, err := GitPathToWebPath(tt.filename)
			require.NoError(t, err)
			assert.Equal(t, tt.filename, MatchFiles([]string{tt.filename}, exact)[0])
		})
	}
	assert.Equal(t, "目录/a%2Fb.org", PageGitPath("目录/a%2Fb", "old.org"))
	assert.Equal(t, WebPath("a%2Fb"), GitPathToPageName("a%2fb.-.md"))
}

func TestWikiURLs(t *testing.T) {
	for _, tt := range []struct {
		directory            WebPath
		title, url, filename string
	}{
		{"", "a/b", "a%2Fb", "a%2Fb.md"},
		{"", "a b", "a-b", "a b.md"},
		{"", "a-b", "a-b", "a-b.md"},
		{"parent%20directory", "a/b", "parent-directory/a%2Fb", "parent directory/a%2Fb.md"},
	} {
		name := UserTitleToWebPath(tt.directory, tt.title)
		assert.Equal(t, tt.url, WebPathToURLPath(name))
		assert.Equal(t, tt.filename, WebPathToGitPath(name))
		directory, title := GitPathToUserTitle(tt.filename)
		if tt.directory == "" {
			assert.Equal(t, WebPath("."), directory)
		} else {
			assert.Equal(t, tt.directory, directory)
		}
		assert.Equal(t, tt.title, title)
	}
	for _, tt := range []struct{ filename, url string }{
		{"a b.md", "a-b"},
		{"a-b.md", "a-b"},
		{"a b.-.md", "a-b"},
		{"dir.-/a b.-.org", "dir/a-b"},
		{"Caf%C3%A9.-.org", "Caf%C3%A9"},
		{"a%2fb.md", "a%2Fb"},
		{"a/b.md", "a/b"},
		{"a+b.md", "a+b"},
	} {
		assert.Equal(t, tt.url, GitPathToURLPath(tt.filename), tt.filename)
	}
}

func TestMatchWikiFiles(t *testing.T) {
	files := []string{
		"A B.html", "A B.jpg", "A B.md", "A-B.org", "Legacy.-.md",
		"a%2fb.md", "a/b.md", "a+b.md", "café.md", "caf%C3%A9.md",
		"image.png", "percent%.md", "reference.JPG", "reference.pdf", "reference.txt",
	}
	for _, tt := range []struct {
		name    WebPath
		matches []string
	}{
		{"A%20B.md", []string{"A B.md"}},
		{"A-B", []string{"A B.md", "A-B.org", "A B.html", "A B.jpg"}},
		{"A%20B.jpg", []string{"A B.jpg"}},
		{"Legacy.-", []string{"Legacy.-.md"}},
		{"Legacy", []string{"Legacy.-.md"}},
		{"a%2Fb", []string{"a%2fb.md"}},
		{"a/b", []string{"a/b.md"}},
		{"a+b", []string{"a+b.md"}},
		{"a%20b", nil},
		{"caf%C3%A9", []string{"café.md", "caf%C3%A9.md"}},
		{"caf%25C3%25A9.md", []string{"caf%C3%A9.md"}},
		{"image.png", []string{"image.png"}},
		{"image", []string{"image.png"}},
		{"percent%", []string{"percent%.md"}},
		{"reference", []string{"reference.txt", "reference.pdf", "reference.JPG"}},
		{"legacy", nil},
	} {
		t.Run(string(tt.name), func(t *testing.T) { assert.Equal(t, tt.matches, MatchFiles(files, tt.name)) })
	}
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

func TestRepository_AddWikiPage(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	const wikiContent = "This is the wiki content\r\nSecond line\n"
	const commitMsg = "Commit message"
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	for _, userTitle := range []string{
		"Another page",
		"Another-page",
		"jpeg",
		"Here's a <tag> and a/slash",
	} {
		t.Run("test wiki exist: "+userTitle, func(t *testing.T) {
			webPath := UserTitleToWebPath("", userTitle)
			assert.NoError(t, AddWikiPage(t.Context(), doer, repo, webPath, wikiContent, commitMsg))
			// Now need to show that the page has been added:
			gitRepo, err := git.OpenRepository(t.Context(), repo.WikiStorageRepo())
			require.NoError(t, err)

			defer gitRepo.Close()
			masterTree, err := gitRepo.GetTree(t.Context(), repo.DefaultWikiBranch)
			assert.NoError(t, err)
			gitPath := WebPathToGitPath(webPath)
			entry, err := masterTree.GetTreeEntryByPath(t.Context(), gitRepo, gitPath)
			assert.NoError(t, err)
			assert.Equal(t, path.Base(gitPath), entry.Name(), "%s not added correctly", userTitle)
			content, err := entry.Blob(gitRepo).GetBlobContent(t.Context(), 1024)
			require.NoError(t, err)
			assert.Equal(t, "This is the wiki content\nSecond line\n", content)
		})
	}

	t.Run("check wiki already exist", func(t *testing.T) {
		t.Parallel()
		// test for already-existing wiki name
		err := AddWikiPage(t.Context(), doer, repo, "Home", wikiContent, commitMsg)
		assert.Error(t, err)
		assert.True(t, repo_model.IsErrWikiAlreadyExist(err))
	})

	t.Run("check wiki reserved name", func(t *testing.T) {
		t.Parallel()
		// test for reserved wiki name
		err := AddWikiPage(t.Context(), doer, repo, "_edit", wikiContent, commitMsg)
		assert.Error(t, err)
		assert.True(t, repo_model.IsErrWikiReservedName(err))
	})
}

func TestRepository_EditWikiPage(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	const newWikiContent = "This is the new content\nSecond line\r\n"
	const commitMsg = "Commit message"
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	for _, test := range []struct {
		name, oldContent, wantContent string
	}{
		{"Home", "First line\n", "This is the new content\nSecond line\n"},
		{"New home", strings.Repeat("x", 4094) + "\r\n", "This is the new content\r\nSecond line\r\n"},
		{"New/name/with/slashes", strings.Repeat("x", 4095) + "\r\n", "This is the new content\nSecond line\n"},
	} {
		unittest.PrepareTestEnv(t)
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			gitRepo, err := git.OpenRepository(ctx, repo.WikiStorageRepo())
			require.NoError(t, err)
			defer gitRepo.Close()

			branch := git.BranchPrefix + repo.DefaultWikiBranch
			require.NoError(t, gitRepo.ReadTreeToIndex(ctx, branch))
			blobID, err := gitRepo.HashObjectBytes(ctx, []byte(test.oldContent))
			require.NoError(t, err)
			require.NoError(t, gitRepo.AddObjectToIndex(ctx, "100644", blobID, "Home.md"))
			tree, err := gitRepo.WriteTree(ctx)
			require.NoError(t, err)
			sig := doer.NewGitSig()
			commitID, err := git.CommitTree(ctx, gitRepo, sig, sig, tree.ID.String(), git.CommitTreeOpts{
				Message:   "Set original wiki content",
				Parents:   []string{branch},
				NoGPGSign: true,
			})
			require.NoError(t, err)
			require.NoError(t, git.UpdateRef(ctx, gitRepo, branch, commitID.String()))

			webPath := UserTitleToWebPath("", test.name)
			require.NoError(t, EditWikiPage(ctx, doer, repo, "Home.md", webPath, newWikiContent, commitMsg))

			updatedTree, err := gitRepo.GetTree(ctx, branch)
			require.NoError(t, err)
			blob, err := updatedTree.GetBlobByPath(ctx, gitRepo, WebPathToGitPath(webPath))
			require.NoError(t, err)
			content, err := blob.GetBlobContent(ctx, 1024)
			require.NoError(t, err)
			assert.Equal(t, test.wantContent, content)

			if webPath != "Home" {
				_, err := updatedTree.GetTreeEntryByPath(ctx, gitRepo, "Home.md")
				assert.Error(t, err)
			}
		})
	}
}

func TestRepository_WikiPathConflicts(t *testing.T) {
	unittest.PrepareTestEnv(t)
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	require.NoError(t, AddWikiPage(t.Context(), doer, repo, "Manual.md/Setup", "Setup", "Add setup page"))

	gitRepo, err := git.OpenRepository(t.Context(), repo.WikiStorageRepo())
	require.NoError(t, err)
	defer gitRepo.Close()
	before, err := gitRepo.GetBranchCommitID(t.Context(), repo.DefaultWikiBranch)
	require.NoError(t, err)

	for _, name := range []WebPath{"Home.md/Setup", "Manual"} {
		err := AddWikiPage(t.Context(), doer, repo, name, "New content", "Create")
		assert.True(t, repo_model.IsErrWikiAlreadyExist(err), "%s: %v", name, err)
		err = EditWikiPage(t.Context(), doer, repo, "Page-With-Image.md", name, "Edited content", "Rename")
		assert.True(t, repo_model.IsErrWikiAlreadyExist(err), "%s: %v", name, err)
	}

	after, err := gitRepo.GetBranchCommitID(t.Context(), repo.DefaultWikiBranch)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestRepository_DeleteWikiPage(t *testing.T) {
	unittest.PrepareTestEnv(t)
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	assert.NoError(t, DeleteWikiPage(t.Context(), doer, repo, "Home"))

	// Now need to show that the page has been added:
	gitRepo, err := git.OpenRepository(t.Context(), repo.WikiStorageRepo())
	require.NoError(t, err)

	defer gitRepo.Close()
	masterTree, err := gitRepo.GetTree(t.Context(), repo.DefaultWikiBranch)
	assert.NoError(t, err)
	gitPath := WebPathToGitPath("Home")
	_, err = masterTree.GetTreeEntryByPath(t.Context(), gitRepo, gitPath)
	assert.Error(t, err)
}

func TestPrepareWikiFileName(t *testing.T) {
	unittest.PrepareTestEnv(t)
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	gitRepo, err := git.OpenRepository(t.Context(), repo.WikiStorageRepo())
	require.NoError(t, err)

	defer gitRepo.Close()
	head, err := gitRepo.GetBranchCommit(t.Context(), repo.DefaultWikiBranch)
	require.NoError(t, err)

	tests := []struct {
		name      string
		arg       string
		existence bool
		wikiPath  string
		wantErr   bool
	}{{
		name:      "add suffix",
		arg:       "Home",
		existence: true,
		wikiPath:  "Home.md",
		wantErr:   false,
	}, {
		name:      "test special chars",
		arg:       "home of and & or wiki page!",
		existence: false,
		wikiPath:  "home of and & or wiki page!.md",
		wantErr:   false,
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			webPath := UserTitleToWebPath("", tt.arg)
			existence, newWikiPath, err := prepareGitPath(t.Context(), gitRepo, head, webPath)
			if (err != nil) != tt.wantErr {
				assert.NoError(t, err)
				return
			}
			if existence != tt.existence {
				if existence {
					t.Errorf("expect to find no escaped file but we detect one")
				} else {
					t.Errorf("expect to find an escaped file but we could not detect one")
				}
			}
			assert.Equal(t, tt.wikiPath, newWikiPath)
		})
	}
}

func TestPrepareWikiFileName_RawNonASCII(t *testing.T) {
	// a page pushed with git can have a raw UTF-8 file name, editing it must not create a percent-encoded copy
	const rawGitPath = "Café-menu.md"
	repo, err := git.ForceFastImportWithInit(t.Context(), t.TempDir(), []git.FastImportCommit{{
		Ref:   git.BranchPrefix + "master",
		Files: []git.FastImportFile{{Path: rawGitPath, Content: "content"}},
	}})
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(t.Context(), repo)
	require.NoError(t, err)
	defer gitRepo.Close()

	webPath, err := GitPathToWebPath(rawGitPath)
	require.NoError(t, err)
	assert.Equal(t, "Café-menu.md", WebPathToGitPath(GitPathToPageName(rawGitPath)))

	head, err := gitRepo.GetBranchCommit(t.Context(), "master")
	require.NoError(t, err)
	existence, gitPath, err := prepareGitPath(t.Context(), gitRepo, head, webPath)
	require.NoError(t, err)
	assert.True(t, existence)
	assert.Equal(t, rawGitPath, gitPath)
}

func TestPrepareWikiFileName_FirstPage(t *testing.T) {
	existence, newWikiPath, err := prepareGitPath(t.Context(), nil, nil, "Home")
	assert.False(t, existence)
	assert.NoError(t, err)
	assert.Equal(t, "Home.md", newWikiPath)
}
