// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"encoding/base64"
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
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/tests"

	_ "gitea.dev/modules/markup/orgmode"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepoWikiPages(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	req := NewRequest(t, "GET", "/user2/repo1/wiki/?action=_pages")
	resp := MakeRequest(t, req, http.StatusOK)

	doc := NewHTMLParser(t, resp.Body)
	expectedPagePaths := []string{
		"files?action=_pages", "images?action=_pages", "Home", "Page-With-Image", "Page-With-Spaced-Name", "Unescaped-File",
	}
	doc.Find("tr").Each(func(i int, s *goquery.Selection) {
		firstAnchor := s.Find("a").First()
		href, _ := firstAnchor.Attr("href")
		pagePath := strings.TrimPrefix(href, "/user2/repo1/wiki/")

		assert.Equal(t, expectedPagePaths[i], pagePath)
	})

	req = NewRequest(t, "GET", "/user2/repo1/wiki/blob_excerpt/a5bbc0fd39a696feabed2d4cccaf05abbcaf3b02?last_left=0&last_right=0&left=2&right=2&left_hunk_size=2&right_hunk_size=2&path=Home.md&style=split&direction=up")
	MakeRequest(t, req, http.StatusOK)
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

func TestWikiPathResolution(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	wikiRepo, err := git.OpenRepository(t.Context(), repo.WikiStorageRepo())
	require.NoError(t, err)
	defer wikiRepo.Close()
	parent, err := wikiRepo.GetBranchCommit(t.Context(), repo.DefaultWikiBranch)
	require.NoError(t, err)
	require.NoError(t, git.ForceFastImport(t.Context(), wikiRepo, []git.FastImportCommit{{
		Ref:    git.BranchPrefix + repo.DefaultWikiBranch,
		Parent: parent.ID.String(),
		Files: []git.FastImportFile{
			{Path: "a b.md", Content: "# Spaced title"},
			{Path: "a-b.md", Content: "# Hyphenated title"},
			{Path: "a%2fb.md", Content: "# Encoded slash"},
			{Path: "parent directory/a%2Fb.md", Content: "# Nested slash title"},
			{Path: "parent directory/v1.0/guide.md", Content: "# Guide"},
			{Path: "a/b.md", Content: "# Nested page\n\n[Next](next)"},
			{Path: "同名 页面.md", Content: "# First match"},
			{Path: "同名-页面.org", Content: "* Org heading"},
			{Path: "Legacy.-.org", Content: "* Legacy heading"},
			{Path: "Renamed.org", Content: "* Overwrite me"},
			{Path: "Caf%C3%A9.-.org", Content: "* Encoded title"},
			{Path: "_Sidebar.org", Content: "* Sidebar heading"},
		},
	}}))

	for _, tt := range []struct{ path, heading string }{
		{"a-b", "Spaced title"},
		{"a%20b.md", "Spaced title"},
		{"a-b.md", "Hyphenated title"},
		{"a%2fb", "Encoded slash"},
		{"a/b", "Nested page"},
		{"parent-directory/a%2Fb", "Nested slash title"},
		{util.PathEscapeSegments("同名-页面"), "First match"},
		{util.PathEscapeSegments("同名-页面.org"), "Org heading"},
		{"Legacy.-", "Legacy heading"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			resp := MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/wiki/"+tt.path), http.StatusOK)
			doc := NewHTMLParser(t, resp.Body)
			assert.Equal(t, tt.heading, strings.TrimSpace(doc.Find(".wiki-content-main h1, .wiki-content-main h2").First().Text()))
			assert.Equal(t, "Sidebar heading", strings.TrimSpace(doc.Find(".wiki-content-sidebar h2").First().Text()))
			if tt.heading == "First match" {
				assert.Contains(t, doc.Find(".warning.message").Text(), "同名-页面.org")
				assert.Equal(t, "/user2/repo1/wiki/"+util.PathEscapeSegments("同名-页面.org"), doc.Find(".warning.message a").AttrOr("href", ""))
			}
			if tt.path == "a-b" {
				assert.Equal(t, "/user2/repo1/wiki/a-b.md", doc.Find(".warning.message a").AttrOr("href", ""))
				assert.Equal(t, "/user2/repo1/wiki/a-b?action=_revision", doc.Find(`a[title="Page Revision"]`).AttrOr("href", ""))
			}
			if tt.heading == "Nested page" {
				assert.Equal(t, "/user2/repo1/wiki/a/next", doc.Find(".wiki-content-main a").AttrOr("href", ""))
			}
		})
	}

	resp := MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/wiki/?action=_pages"), http.StatusOK)
	doc := NewHTMLParser(t, resp.Body)
	assert.Equal(t, 0, doc.Find(`a[href="/user2/repo1/wiki/a/b.md"]`).Length())
	assert.Equal(t, 0, doc.Find(`a[href="/user2/repo1/wiki/a/b"]`).Length())
	assert.Equal(t, 2, doc.Find(`.wiki-pages-list a[href="/user2/repo1/wiki/a-b"]`).Length())
	assert.Equal(t, 1, doc.Find(`.wiki-git-entry[href="/user2/repo1/wiki/a%20b.md"]`).Length())
	assert.Equal(t, 1, doc.Find(`.wiki-pages-list a[href="/user2/repo1/wiki/Legacy"]`).Length())

	for _, tt := range []struct{ directory, page string }{
		{"a", "a/b"},
		{"parent-directory", "parent-directory/a%2Fb"},
	} {
		directoryURL := doc.Find(`a[href="/user2/repo1/wiki/`+tt.directory+`?action=_pages"]`).AttrOr("href", "")
		require.NotEmpty(t, directoryURL)
		listing := MakeRequest(t, NewRequest(t, "GET", directoryURL), http.StatusOK)
		directoryDoc := NewHTMLParser(t, listing.Body)
		assert.Equal(t, 1, directoryDoc.Find(`a[href="/user2/repo1/wiki/`+tt.page+`"]`).Length())
		assert.Equal(t, "/user2/repo1/wiki/?action=_pages", directoryDoc.Find(".parent-link").AttrOr("href", ""))
		assert.Equal(t, 0, directoryDoc.Find(`a[href="/user2/repo1/wiki/Home"]`).Length())
		if tt.directory == "parent-directory" {
			nestedURL := directoryDoc.Find(`a[href="/user2/repo1/wiki/parent-directory/v1.0?action=_pages"]`).AttrOr("href", "")
			require.NotEmpty(t, nestedURL)
			nested := MakeRequest(t, NewRequest(t, "GET", nestedURL), http.StatusOK)
			nestedDoc := NewHTMLParser(t, nested.Body)
			assert.Equal(t, 1, nestedDoc.Find(`a[href="/user2/repo1/wiki/parent-directory/v1.0/guide"]`).Length())
			assert.Equal(t, directoryURL, nestedDoc.Find(".parent-link").AttrOr("href", ""))
		}
	}
	MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/wiki/missing?action=_pages"), http.StatusNotFound)

	t.Run("API", func(t *testing.T) {
		const wikiAPI = "/api/v1/repos/user2/repo1/wiki"
		for _, tt := range []struct{ path, content string }{
			{"a/b", "# Nested page\n\n[Next](next)"},
			{"a%2Fb", "# Encoded slash"},
			{"parent-directory/a%2Fb", "# Nested slash title"},
		} {
			resp := MakeRequest(t, NewRequest(t, "GET", wikiAPI+"/page/"+tt.path), http.StatusOK)
			page := DecodeJSON(t, resp, &api.WikiPage{})
			require.NotNil(t, page.WikiPageMetaData)
			assert.Equal(t, tt.path, page.SubURL)
			assert.Equal(t, base64.StdEncoding.EncodeToString([]byte(tt.content)), page.ContentBase64)
		}
		resp := MakeRequest(t, NewRequest(t, "GET", wikiAPI+"/revisions/a/b"), http.StatusOK)
		assert.Equal(t, int64(1), DecodeJSON(t, resp, &api.WikiCommitList{}).Count)
	})

	session := loginUser(t, "user2")
	for _, tt := range []struct{ oldFilename, title, newFilename string }{
		{"Legacy.-.org", "Renamed", "Renamed.org"},
		{"a%2fb.md", "a/b", "a%2Fb.md"},
		{"Caf%C3%A9.-.org", "Café", "Café.org"},
		{"parent directory/a%2Fb.md", "c/d", "parent directory/c%2Fd.md"},
	} {
		pageURL := "/user2/repo1/wiki/" + util.PathEscapeSegments(tt.oldFilename)
		resp := session.MakeRequest(t, NewRequest(t, "GET", pageURL+"?action=_edit"), http.StatusOK)
		doc := NewHTMLParser(t, resp.Body)
		assert.Equal(t, tt.oldFilename, doc.Find("input[name=old_file_name]").AttrOr("value", ""))
		if tt.oldFilename == "parent directory/a%2Fb.md" {
			assert.Equal(t, "a/b", doc.GetInputValueByName("title"))
		}
		req := NewRequestWithValues(t, "POST", pageURL+"?action=_edit", map[string]string{
			"_csrf": doc.GetInputValueByName("_csrf"), "old_file_name": tt.oldFilename, "title": tt.title, "content": "* Edited content",
		}).SetHeader("X-Gitea-Fetch-Action", "1")
		session.MakeRequest(t, req, http.StatusOK)
		updated, err := wikiRepo.GetBranchCommit(t.Context(), repo.DefaultWikiBranch)
		require.NoError(t, err)
		_, err = updated.GetTreeEntryByPath(t.Context(), wikiRepo, tt.oldFilename)
		assert.True(t, git.IsErrNotExist(err))
		entry, err := updated.GetTreeEntryByPath(t.Context(), wikiRepo, tt.newFilename)
		require.NoError(t, err)
		content, err := entry.Blob(wikiRepo).GetBlobContent(t.Context(), 1024)
		require.NoError(t, err)
		assert.Equal(t, "* Edited content", content)
	}
}
