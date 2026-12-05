// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

func TestAPIGetWikiPage(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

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
				SubURL:  "Home.md",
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
				SubURL:  "Home.md",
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
				Title:   "Page-With-Image",
				HTMLURL: meta[1].HTMLURL,
				SubURL:  "Page-With-Image.md",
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
				Title:   "Page-With-Spaced-Name",
				HTMLURL: meta[2].HTMLURL,
				SubURL:  "Page-With-Spaced-Name.md",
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
				SubURL:  "Unescaped%20File.md",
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
		"New page": http.StatusCreated,
		"&&&&":     http.StatusCreated,
		"":         http.StatusUnprocessableEntity,
		" ":        http.StatusUnprocessableEntity,
	} {
		testAPICreateWikiPage(t, session, "user2", "repo1", title, status)
	}
}
