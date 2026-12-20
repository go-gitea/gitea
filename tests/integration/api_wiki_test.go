// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIGetWikiPage(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	wikiUnit, err := repo.GetUnit(t.Context(), unit.TypeWiki)
	require.NoError(t, err)
	wikiUnit.WikiConfig().FileTitleFormat = repo_model.WikiFileTitleFormatV1
	require.NoError(t, repo_model.UpdateRepoUnitConfig(t.Context(), wikiUnit))

	t.Run("GetWikiPage", func(t *testing.T) {
		username := "user2"

		urlStr := fmt.Sprintf("/api/v1/repos/%s/%s/wiki/page/Home", username, "repo1")

		req := NewRequest(t, "GET", urlStr)
		resp := MakeRequest(t, req, http.StatusOK)
		page := DecodeJSON(t, resp, &api.WikiPage{})

		expectedPage := &api.WikiPage{
			WikiPageMetaData: &api.WikiPageMetaData{
				Title:   "Home",
				HTMLURL: page.HTMLURL,
				SubURL:  "Home",
				LastCommit: &api.WikiCommit{
					ID: "2c54faec6c45d31c1abfaecdab471eac6633738a",
					Author: &api.CommitUser{
						Identity: api.Identity{
							Name:  "Ethan Koenig",
							Email: "ethantkoenig@gmail.com",
						},
						Date: "2017-11-27T04:31:18Z",
					},
					Message: "Add Home.md\n",
				},
			},
			ContentBase64: base64.RawStdEncoding.EncodeToString(
				[]byte("# Home page\n\nThis is the home page!\n"),
			),
			CommitCount: 1,
			Sidebar:     "",
			Footer:      "",
		}
		expectedPage.LastCommit.Committer = expectedPage.LastCommit.Author
		assert.Equal(t, expectedPage, page)
	})
	t.Run("ListWikiPages", func(t *testing.T) {
		username := "user2"

		urlStr := fmt.Sprintf("/api/v1/repos/%s/%s/wiki/pages", username, "repo1")

		req := NewRequest(t, "GET", urlStr)
		resp := MakeRequest(t, req, http.StatusOK)

		meta := DecodeJSON(t, resp, []*api.WikiPageMetaData{})

		dummymeta := []*api.WikiPageMetaData{
			{
				Title:   "Home",
				HTMLURL: meta[0].HTMLURL,
				SubURL:  "Home",
				LastCommit: &api.WikiCommit{
					ID: "2c54faec6c45d31c1abfaecdab471eac6633738a",
					Author: &api.CommitUser{
						Identity: api.Identity{
							Name:  "Ethan Koenig",
							Email: "ethantkoenig@gmail.com",
						},
						Date: "2017-11-27T04:31:18Z",
					},
					Message: "Add Home.md\n",
				},
			},
			{
				Title:   "Page With Image",
				HTMLURL: meta[1].HTMLURL,
				SubURL:  "Page-With-Image",
				LastCommit: &api.WikiCommit{
					ID: "0cf15c3f66ec8384480ed9c3cf87c9e97fbb0ec3",
					Author: &api.CommitUser{
						Identity: api.Identity{
							Name:  "Gabriel Silva Simões",
							Email: "simoes.sgabriel@gmail.com",
						},
						Date: "2019-01-25T01:41:55Z",
					},
					Message: "Add jpeg.jpg and page with image\n",
				},
			},
			{
				Title:   "Page With Spaced Name",
				HTMLURL: meta[2].HTMLURL,
				SubURL:  "Page-With-Spaced-Name",
				LastCommit: &api.WikiCommit{
					ID: "c10d10b7e655b3dab1f53176db57c8219a5488d6",
					Author: &api.CommitUser{
						Identity: api.Identity{
							Name:  "Gabriel Silva Simões",
							Email: "simoes.sgabriel@gmail.com",
						},
						Date: "2019-01-25T01:39:51Z",
					},
					Message: "Add page with spaced name\n",
				},
			},
			{
				Title:   "Unescaped File",
				HTMLURL: meta[3].HTMLURL,
				SubURL:  "Unescaped-File",
				LastCommit: &api.WikiCommit{
					ID: "0dca5bd9b5d7ef937710e056f575e86c0184ba85",
					Author: &api.CommitUser{
						Identity: api.Identity{
							Name:  "6543",
							Email: "6543@obermui.de",
						},
						Date: "2021-07-19T16:42:46Z",
					},
					Message: "add unescaped file\n",
				},
			},
		}

		for _, page := range dummymeta {
			page.LastCommit.Committer = page.LastCommit.Author
		}
		assert.Equal(t, dummymeta, meta)
	})
	t.Run("ListPageRevisions", func(t *testing.T) {
		username := "user2"

		urlStr := fmt.Sprintf("/api/v1/repos/%s/%s/wiki/revisions/Home", username, "repo1")

		req := NewRequest(t, "GET", urlStr)
		resp := MakeRequest(t, req, http.StatusOK)

		revisions := DecodeJSON(t, resp, &api.WikiCommitList{})

		dummyrevisions := &api.WikiCommitList{
			WikiCommits: []*api.WikiCommit{
				{
					ID: "2c54faec6c45d31c1abfaecdab471eac6633738a",
					Author: &api.CommitUser{
						Identity: api.Identity{
							Name:  "Ethan Koenig",
							Email: "ethantkoenig@gmail.com",
						},
						Date: "2017-11-27T04:31:18Z",
					},
					Message: "Add Home.md\n",
				},
			},
			Count: 1,
		}

		dummyrevisions.WikiCommits[0].Committer = dummyrevisions.WikiCommits[0].Author
		assert.Equal(t, dummyrevisions, revisions)
	})
	t.Run("EditWikiPage", func(t *testing.T) {
		username := "user2"
		session := loginUser(t, username)
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

		for _, title := range []string{"", " "} {
			content := base64.StdEncoding.EncodeToString(fmt.Appendf(nil, "Edited with title %q", title))
			req := NewRequestWithJSON(t, "PATCH", "/api/v1/repos/user2/repo1/wiki/page/Home", &api.CreateWikiPageOptions{
				Title:         title,
				ContentBase64: content,
			}).AddTokenAuth(token)
			page := DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.WikiPage{})
			assert.Equal(t, "Home", page.Title)
			assert.Equal(t, content, page.ContentBase64)
		}

		urlStr := fmt.Sprintf("/api/v1/repos/%s/%s/wiki/page/Page-With-Spaced-Name", username, "repo1")

		req := NewRequestWithJSON(t, "PATCH", urlStr, &api.CreateWikiPageOptions{
			Title:         "edited title",
			ContentBase64: base64.StdEncoding.EncodeToString([]byte("Edited wiki page content for API unit tests")),
			Message:       "",
		}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusOK)
	})
}

func testAPICreateWikiPage(t *testing.T, session *TestSession, userName, repoName, title string, status int) {
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

	urlStr := fmt.Sprintf("/api/v1/repos/%s/%s/wiki/new", userName, repoName)

	req := NewRequestWithJSON(t, "POST", urlStr, &api.CreateWikiPageOptions{
		Title:         title,
		ContentBase64: base64.StdEncoding.EncodeToString([]byte("Wiki page content for API unit tests")),
		Message:       "",
	}).AddTokenAuth(token)
	MakeRequest(t, req, status)
}

func TestAPINewWikiPage(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	session := loginUser(t, "user2")
	for title, status := range map[string]int{
		"":  http.StatusUnprocessableEntity,
		" ": http.StatusUnprocessableEntity,
	} {
		testAPICreateWikiPage(t, session, "user2", "repo1", title, status)
	}

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	wikiUnit, err := repo.GetUnit(t.Context(), unit.TypeWiki)
	require.NoError(t, err)
	assert.Equal(t, repo_model.WikiFileTitleFormatV2, wikiUnit.WikiConfig().FileTitleFormat)

	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	t.Run("ExactPathTakesPrecedence", func(t *testing.T) {
		const wikiAPI = "/api/v1/repos/user2/repo1/wiki"
		req := NewRequestWithJSON(t, "POST", wikiAPI+"/new", &api.CreateWikiPageOptions{
			Title:         "Home.md",
			ContentBase64: base64.StdEncoding.EncodeToString([]byte("Another page")),
		}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusCreated)

		resp := MakeRequest(t, NewRequest(t, "GET", wikiAPI+"/page/Home.md"), http.StatusOK)
		page := DecodeJSON(t, resp, &api.WikiPage{})
		assert.Equal(t, "Home", page.Title)
	})

	for _, test := range []struct {
		format   string
		title    string
		fileName string
		webPaths []string
	}{
		{repo_model.WikiFileTitleFormatV1, "2020-01-01 会议", "2020-01-01 %E4%BC%9A%E8%AE%AE.-.md", []string{
			"2020-01-01-%E4%BC%9A%E8%AE%AE",
			"2020-01-01+%E4%BC%9A%E8%AE%AE.-",
			"2020-01-01%20%E4%BC%9A%E8%AE%AE",
			"2020-01-01%20%25E4%25BC%259A%25E8%25AE%25AE.-.md",
		}},
		{repo_model.WikiFileTitleFormatV2, "2020-01-02 会议", "2020-01-02 会议.md", []string{
			"2020-01-02-%E4%BC%9A%E8%AE%AE",
			"2020-01-02+%E4%BC%9A%E8%AE%AE.-",
			"2020-01-02%20%E4%BC%9A%E8%AE%AE",
			"2020-01-02%20%E4%BC%9A%E8%AE%AE.md",
		}},
	} {
		t.Run(test.format, func(t *testing.T) {
			wikiUnit.WikiConfig().FileTitleFormat = test.format
			require.NoError(t, repo_model.UpdateRepoUnitConfig(t.Context(), wikiUnit))

			const wikiAPI = "/api/v1/repos/user2/repo1/wiki"
			content := base64.StdEncoding.EncodeToString([]byte("Wiki content"))
			req := NewRequestWithJSON(t, "POST", wikiAPI+"/new", &api.CreateWikiPageOptions{
				Title: test.title, ContentBase64: content,
			}).AddTokenAuth(token)
			created := DecodeJSON(t, MakeRequest(t, req, http.StatusCreated), &api.WikiPage{})
			assert.Equal(t, test.title, created.Title)
			assert.Equal(t, test.webPaths[0], created.SubURL)

			wikiRepo, err := git.OpenRepositoryFromContext(t.Context(), repo.WikiStorageRepo())
			require.NoError(t, err)
			defer wikiRepo.Close()
			commit, err := wikiRepo.GetBranchCommit(t.Context(), repo.DefaultWikiBranch)
			require.NoError(t, err)
			_, err = commit.GetTreeEntryByPath(t.Context(), wikiRepo, test.fileName)
			require.NoError(t, err)

			for _, webPath := range test.webPaths {
				t.Run("GetWikiPage "+webPath, func(t *testing.T) {
					req = NewRequest(t, "GET", wikiAPI+"/page/"+webPath)
					resp := MakeRequest(t, req, http.StatusOK)
					if resp.Code == http.StatusOK {
						page := DecodeJSON(t, resp, &api.WikiPage{})
						assert.Equal(t, test.title, page.Title)
						assert.Equal(t, test.webPaths[0], page.SubURL)
						assert.Equal(t, content, page.ContentBase64)
					}
				})
			}
		})
	}
}
