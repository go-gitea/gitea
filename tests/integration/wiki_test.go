// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	repo_service "gitea.dev/services/repository"
	wiki_service "gitea.dev/services/wiki"
	"gitea.dev/tests"

	_ "gitea.dev/modules/markup/orgmode"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepoWiki(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	t.Run("Pages", testRepoWikiPages)
	t.Run("DefaultBranch", testRepoWikiDefaultBranch)
	t.Run("FileTitleFormat", testRepoWikiFileTitleFormat)
}

func testRepoWikiFileTitleFormat(t *testing.T) {
	session := loginUser(t, "user2")
	const settingsURL = "/user2/repo1/settings"
	assertSelectedFormat := func(expected string) {
		t.Helper()
		resp := session.MakeRequest(t, NewRequest(t, "GET", settingsURL), http.StatusOK)
		doc := NewHTMLParser(t, resp.Body)
		assert.Equal(t, expected, doc.Find(`select[name="wiki_file_title_format"] option[selected]`).AttrOr("value", ""))
	}
	saveFormat := func(format string, status int) {
		t.Helper()
		values := map[string]string{
			"action":      "advanced",
			"enable_code": "true",
			"enable_wiki": "true",
		}
		if format != "" {
			values["wiki_file_title_format"] = format
		}
		session.MakeRequest(t, NewRequestWithValues(t, "POST", settingsURL, values), status)
	}

	assertSelectedFormat(repo_model.WikiFileTitleFormatV2)
	saveFormat(repo_model.WikiFileTitleFormatV1, http.StatusOK)
	assertSelectedFormat(repo_model.WikiFileTitleFormatV1)
	saveFormat("", http.StatusOK)
	saveFormat("invalid", http.StatusBadRequest)
	assertSelectedFormat(repo_model.WikiFileTitleFormatV1)
	saveFormat(repo_model.WikiFileTitleFormatV2, http.StatusOK)
	assertSelectedFormat(repo_model.WikiFileTitleFormatV2)
}

func testRepoWikiPages(t *testing.T) {
	t.Run("ListPages", func(t *testing.T) {
		req := NewRequest(t, "GET", "/user2/repo1/wiki/?action=_pages")
		resp := MakeRequest(t, req, http.StatusOK)

		doc := NewHTMLParser(t, resp.Body)
		assert.Equal(t, "Pages", doc.Find(".wiki.pages h2 > span").First().Text())
		assert.Zero(t, doc.Find(".wiki-pages-list .parent-link").Length())
		expectedPagePaths := []string{
			"files", "images", "Home", "jpeg.jpg", "Page-With-Image", "Page-With-Spaced-Name", "Unescaped-File",
		}
		actualPagePaths := doc.Find(".wiki-pages-list tbody tr").Map(func(_ int, row *goquery.Selection) string {
			href, _ := row.Find("a").First().Attr("href")
			return strings.TrimPrefix(href, "/user2/repo1/wiki/")
		})
		assert.Equal(t, expectedPagePaths, actualPagePaths)
	})

	t.Run("BlobExcerpt", func(t *testing.T) {
		req := NewRequest(t, "GET", "/user2/repo1/wiki/blob_excerpt/a5bbc0fd39a696feabed2d4cccaf05abbcaf3b02?last_left=0&last_right=0&left=2&right=2&left_hunk_size=2&right_hunk_size=2&path=Home.md&style=split&direction=up")
		MakeRequest(t, req, http.StatusOK)
	})

	t.Run("RawFile", func(t *testing.T) {
		const rawURL = "/user2/repo1/wiki/raw/"
		MakeRequest(t, NewRequest(t, "GET", rawURL+"jpeg.jpg"), http.StatusOK)
		MakeRequest(t, NewRequest(t, "GET", rawURL+"missing.png"), http.StatusNotFound)
	})

	t.Run("CreateDirectory", func(t *testing.T) {
		session := loginUser(t, "user2")
		req := NewRequestWithValues(t, "POST", "/user2/repo1/wiki/files?action=_mkdir", map[string]string{"name": "New folder 100%"})
		session.MakeRequest(t, req, http.StatusOK)
		const dirURL = "/user2/repo1/wiki/files/New-folder-100%25"

		t.Run("HomePage", func(t *testing.T) {
			repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
			wikiRepo, err := git.OpenRepository(t.Context(), repo.WikiStorageRepo())
			require.NoError(t, err)
			defer wikiRepo.Close()
			commit, err := wikiRepo.GetCommit(t.Context(), "HEAD")
			require.NoError(t, err)
			blob, err := commit.GetBlobByPath(t.Context(), wikiRepo, "files/New folder 100%25/Home.md")
			require.NoError(t, err)
			content, err := blob.GetBlobContent(t.Context(), 1)
			require.NoError(t, err)
			assert.Empty(t, content)

			resp := MakeRequest(t, NewRequest(t, "GET", dirURL), http.StatusOK)
			doc := NewHTMLParser(t, resp.Body)
			assert.Contains(t, doc.Find(".wiki .dividing.header .gt-ellipsis").First().Text(), "files / New folder 100% / Home")
			MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/wiki/raw/files/New-folder-100%25"), http.StatusNotFound)
		})

		t.Run("ParentDirectory", func(t *testing.T) {
			resp := MakeRequest(t, NewRequest(t, "GET", dirURL+"?action=_pages"), http.StatusOK)
			doc := NewHTMLParser(t, resp.Body)
			parentURL := doc.Find(".wiki-pages-list .parent-link").AttrOr("href", "")
			require.Equal(t, "/user2/repo1/wiki/files?action=_pages", parentURL)

			resp = MakeRequest(t, NewRequest(t, "GET", parentURL), http.StatusOK)
			doc = NewHTMLParser(t, resp.Body)
			assert.Equal(t, "Pages / files", doc.Find(".wiki.pages h2 > span").First().Text())
			assert.Equal(t, "/user2/repo1/wiki/?action=_pages", doc.Find(".wiki-pages-list .parent-link").AttrOr("href", ""))
		})

		t.Run("CreatePage", func(t *testing.T) {
			resp := session.MakeRequest(t, NewRequest(t, "GET", dirURL+"?action=_pages"), http.StatusOK)
			doc := NewHTMLParser(t, resp.Body)
			assert.Equal(t, "Pages / files / New folder 100%", doc.Find(".wiki.pages h2 > span").First().Text())

			newPageURL, found := doc.Find(".wiki.pages h2 a.primary").Attr("href")
			require.True(t, found)
			resp = session.MakeRequest(t, NewRequest(t, "GET", newPageURL), http.StatusOK)
			doc = NewHTMLParser(t, resp.Body)
			gitDir := doc.Find("input[name=new_git_dir]").AttrOr("value", "")
			require.Equal(t, "files/New folder 100%25", gitDir)

			req := NewRequestWithValues(t, "POST", newPageURL, map[string]string{
				"new_git_dir": gitDir,
				"title":       "Notes + plans",
				"file_ext":    ".md",
				"content":     "Nested page",
			})
			session.MakeRequest(t, req, http.StatusOK)

			const pageURL = dirURL + "/Notes-+-plans"
			resp = session.MakeRequest(t, NewRequest(t, "GET", pageURL), http.StatusOK)
			t.Run("DeletePage", func(t *testing.T) {
				doc := NewHTMLParser(t, resp.Body)
				deleteURL, found := doc.Find("a[data-modal-confirm='#repo-wiki-delete-page-modal']").Attr("data-url")
				require.True(t, found)
				pageRequestURL, err := url.Parse(pageURL)
				require.NoError(t, err)
				deleteRequestURL, err := pageRequestURL.Parse(deleteURL)
				require.NoError(t, err)
				require.Equal(t, gitDir+"/Notes + plans.md", deleteRequestURL.Query().Get("git_path"))

				session.MakeRequest(t, NewRequest(t, "POST", pageURL+"?action=_delete"), http.StatusBadRequest)
				session.MakeRequest(t, NewRequest(t, "POST", deleteRequestURL.String()), http.StatusOK)
				session.MakeRequest(t, NewRequest(t, "GET", pageURL), http.StatusSeeOther)
			})
		})
	})
}

func testRepoWikiDefaultBranch(t *testing.T) {
	t.Run("RepoWithNoWiki", func(t *testing.T) {
		repoWithNoWiki := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
		assert.False(t, repo_service.HasWiki(t.Context(), repoWithNoWiki))
		assert.NoError(t, wiki_service.ChangeDefaultWikiBranch(t.Context(), repoWithNoWiki, "main"))
	})

	t.Run("WrongBranchName", func(t *testing.T) {
		// repo with wiki
		assert.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(
			t.Context(),
			&repo_model.Repository{ID: 1, DefaultWikiBranch: "wrong-branch"},
			"default_wiki_branch",
		),
		)

		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		assert.Equal(t, "wrong-branch", repo.DefaultWikiBranch)
		// after the visiting, the out-of-sync database record will update the branch name to "master"
		req := NewRequest(t, "GET", "/user2/repo1/wiki/?action=_pages")
		MakeRequest(t, req, http.StatusOK)
		repo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		assert.Equal(t, "master", repo.DefaultWikiBranch)
	})

	t.Run("ChangeDefaultWikiBranch", func(t *testing.T) {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		// invalid branch name should fail
		assert.Error(t, wiki_service.ChangeDefaultWikiBranch(t.Context(), repo, "the bad name"))
		repo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		assert.Equal(t, "master", repo.DefaultWikiBranch)

		// the same branch name, should succeed (actually a no-op)
		assert.NoError(t, wiki_service.ChangeDefaultWikiBranch(t.Context(), repo, "master"))
		repo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		assert.Equal(t, "master", repo.DefaultWikiBranch)

		// change to another name
		assert.NoError(t, wiki_service.ChangeDefaultWikiBranch(t.Context(), repo, "main"))
		repo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		assert.Equal(t, "main", repo.DefaultWikiBranch)
	})
}

func testRepoWikiCloneHTTP(t *testing.T, u *url.URL) {
	wikiURL := *u
	wikiURL.Path = "/user2/repo1.wiki.git"

	dstLocalPath := t.TempDir()

	// reader can clone
	wikiURL.User = url.UserPassword("user20", userPassword)
	require.NoError(t, git.Clone(t.Context(), wikiURL.String(), dstLocalPath, git.CloneRepoOptions{}))
	_, _, runErr := gitcmd.NewCommand("fast-import").WithDir(dstLocalPath).WithStdinBytes([]byte(`commit refs/heads/master
committer unauthorized-user <user20@example.com> 1714310400 +0000
data <<EOM
dummy-message
EOM
from refs/heads/master^0
M 100644 inline Home.md
data <<EOF
changed-content
EOF
`)).RunStdString(t.Context())
	require.NoError(t, runErr)

	content, err := os.ReadFile(filepath.Join(dstLocalPath, "Home.md"))
	assert.NoError(t, err)
	assert.Equal(t, "# Home page\n\nThis is the home page!\n", string(content))

	// reader can't push
	_, _, runErr = gitcmd.NewCommand("push", "origin", "refs/heads/master").WithDir(dstLocalPath).RunStdString(t.Context())
	assert.Contains(t, runErr.Stderr(), "remote: Repository not found\n")
	req := NewRequest(t, "GET", "/user2/repo1/wiki/raw/Home.md")
	resp := MakeRequest(t, req, http.StatusOK)
	assert.Contains(t, resp.Body.String(), "This is the home page!")

	// owner can push
	wikiURL.User = url.UserPassword("user2", userPassword)
	_, _, runErr = gitcmd.NewCommand("remote", "add", "origin-owner").AddDynamicArguments(wikiURL.String()).WithDir(dstLocalPath).RunStdString(t.Context())
	require.NoError(t, runErr)
	_, _, runErr = gitcmd.NewCommand("push", "origin-owner", "refs/heads/master").WithDir(dstLocalPath).RunStdString(t.Context())
	assert.NoError(t, runErr)
	req = NewRequest(t, "GET", "/user2/repo1/wiki/raw/Home.md")
	resp = MakeRequest(t, req, http.StatusOK)
	assert.Equal(t, "changed-content", strings.TrimSpace(resp.Body.String()))
}

func testRepoWikiCloneSSH(t *testing.T, u *url.URL) {
	dstLocalPath := t.TempDir()
	baseAPITestContext := NewAPITestContext(t, "user2", "repo1", auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteUser)
	sshURL := createSSHUrl("/user2/repo1.wiki.git", u)

	withKeyFile(t, "my-testing-key", func(keyFile string) {
		t.Run("CreateUserKey", doAPICreateUserKey(baseAPITestContext, "test-key", keyFile))
		assert.NoError(t, git.Clone(t.Context(), sshURL.String(), dstLocalPath, git.CloneRepoOptions{}))
		content, err := os.ReadFile(filepath.Join(dstLocalPath, "Home.md"))
		assert.NoError(t, err)
		assert.Equal(t, "# Home page\n\nThis is the home page!\n", string(content))
	})
}

func TestRepoWikiClonePush(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		t.Run("SSH", func(t *testing.T) { testRepoWikiCloneSSH(t, u) })
		t.Run("HTTP", func(t *testing.T) { testRepoWikiCloneHTTP(t, u) })
	})
}
