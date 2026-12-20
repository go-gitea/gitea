// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepoCommitInlineComments(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	sha := "65f1bf27bc3bf70f64657658635e66094edbcb4d"

	sessionUser2 := loginUser(t, "user2")
	sessionUser4 := loginUser(t, "user4")

	// 1. Commit diff page shows add-code-comment button and new-comment URL for signed-in users
	req := NewRequest(t, "GET", fmt.Sprintf("/user2/repo1/commit/%s", sha))
	resp := sessionUser2.MakeRequest(t, req, http.StatusOK)
	doc := NewHTMLParser(t, resp.Body)
	assert.Equal(t, fmt.Sprintf("/user2/repo1/commit/%s/comments/new", sha), doc.Find("table[data-new-comment-url]").First().AttrOr("data-new-comment-url", ""))
	assert.Greater(t, doc.Find(".add-code-comment").Length(), 0)

	// 2. Anonymous user cannot POST a commit comment (redirected to login)
	req = NewRequestWithValues(t, "POST", fmt.Sprintf("/user2/repo1/commit/%s/comments", sha), map[string]string{
		"path":    "README.md",
		"side":    "proposed",
		"line":    "1",
		"content": "anon comment",
	})
	MakeRequest(t, req, http.StatusSeeOther)

	// 3. GET new comment form returns form pointing to commit comments endpoint
	req = NewRequest(t, "GET", fmt.Sprintf("/user2/repo1/commit/%s/comments/new", sha))
	resp = sessionUser2.MakeRequest(t, req, http.StatusOK)
	formDoc := NewHTMLParser(t, resp.Body)
	assert.Equal(t, fmt.Sprintf("/user2/repo1/commit/%s/comments", sha), formDoc.Find("form").AttrOr("action", ""))

	// 4. Invalid diff line target returns 422 Unprocessable Entity
	req = NewRequestWithValues(t, "POST", fmt.Sprintf("/user2/repo1/commit/%s/comments", sha), map[string]string{
		"path":    "nonexistent.txt",
		"side":    "proposed",
		"line":    "999",
		"content": "bad target",
	})
	sessionUser2.MakeRequest(t, req, http.StatusUnprocessableEntity)

	// 5. Create valid inline commit comment with attachment + @user4 mention
	attach := &repo_model.Attachment{
		UUID:       "b0000000-0000-0000-0000-000000000002",
		RepoID:     repo1.ID,
		UploaderID: user2.ID,
		Name:       "patch-note.txt",
	}
	require.NoError(t, db.Insert(t.Context(), attach))

	formValues := url.Values{
		"path":    {"README.md"},
		"side":    {"proposed"},
		"line":    {"1"},
		"content": {"Inline commit comment for @user4"},
		"files":   {attach.UUID},
	}
	req = NewRequestWithURLValues(t, "POST", fmt.Sprintf("/user2/repo1/commit/%s/comments", sha), formValues)
	resp = sessionUser2.MakeRequest(t, req, http.StatusOK)
	assert.Contains(t, resp.Body.String(), "Inline commit comment for")

	// Verify DB state & attachment binding
	comments, err := issues_model.FindCommitCommentsByCommitSHA(t.Context(), repo1.ID, sha)
	require.NoError(t, err)
	require.Len(t, comments, 1)
	commentID := comments[0].ID
	require.Len(t, comments[0].Attachments, 1)
	assert.Equal(t, attach.UUID, comments[0].Attachments[0].UUID)

	// 6. Reloading commit page renders the inline comment
	req = NewRequest(t, "GET", fmt.Sprintf("/user2/repo1/commit/%s", sha))
	resp = sessionUser2.MakeRequest(t, req, http.StatusOK)
	assert.Contains(t, resp.Body.String(), fmt.Sprintf("commitcomment-%d", commentID))
	assert.Contains(t, resp.Body.String(), "Inline commit comment for")

	// 7. Mentioned user4 sees commit notification on /notifications
	var notif activities_model.Notification
	has, err := db.GetEngine(t.Context()).Where("user_id = ? AND repo_id = ? AND source = ? AND commit_id = ?",
		user4.ID, repo1.ID, activities_model.NotificationSourceCommit, sha).Get(&notif)
	require.NoError(t, err)
	require.True(t, has)

	req = NewRequest(t, "GET", "/notifications")
	resp = sessionUser4.MakeRequest(t, req, http.StatusOK)
	assert.Contains(t, resp.Body.String(), fmt.Sprintf("/user2/repo1/commit/%s#commitcomment-%d", sha, commentID))

	// 8. Get attachments endpoint works for commit comment
	req = NewRequest(t, "GET", fmt.Sprintf("/user2/repo1/comments/%d/attachments", commentID))
	resp = sessionUser2.MakeRequest(t, req, http.StatusOK)
	assert.Contains(t, resp.Body.String(), attach.UUID)

	// 9. Unrelated user4 cannot edit or delete user2's commit comment (403 Forbidden)
	req = NewRequestWithValues(t, "POST", fmt.Sprintf("/user2/repo1/comments/%d", commentID), map[string]string{
		"content":         "Unauthorized edit",
		"content_version": "0",
	})
	sessionUser4.MakeRequest(t, req, http.StatusForbidden)

	req = NewRequest(t, "POST", fmt.Sprintf("/user2/repo1/comments/%d/delete", commentID))
	sessionUser4.MakeRequest(t, req, http.StatusForbidden)

	// 10. Poster user2 can edit commit comment
	req = NewRequestWithValues(t, "POST", fmt.Sprintf("/user2/repo1/comments/%d", commentID), map[string]string{
		"content":            "Edited inline commit comment",
		"content_version":    "0",
		"ignore_attachments": "true",
	})
	resp = sessionUser2.MakeRequest(t, req, http.StatusOK)
	assert.Contains(t, resp.Body.String(), "Edited inline commit comment")

	// 11. DISABLE_COMMIT_COMMENTS returns 403
	defer test.MockVariableValue(&setting.Repository.DisableCommitComments, false)()
	setting.Repository.DisableCommitComments = true
	req = NewRequestWithValues(t, "POST", fmt.Sprintf("/user2/repo1/commit/%s/comments", sha), map[string]string{
		"path":    "README.md",
		"side":    "proposed",
		"line":    "1",
		"content": "Should be blocked",
	})
	sessionUser2.MakeRequest(t, req, http.StatusForbidden)
	setting.Repository.DisableCommitComments = false

	// 12. Poster user2 can delete commit comment (and cleans up DB + attachments)
	req = NewRequest(t, "POST", fmt.Sprintf("/user2/repo1/comments/%d/delete", commentID))
	sessionUser2.MakeRequest(t, req, http.StatusOK)

	_, err = issues_model.GetCommentByID(t.Context(), commentID)
	assert.True(t, issues_model.IsErrCommentNotExist(err))
	_, err = repo_model.GetAttachmentByUUID(t.Context(), attach.UUID)
	assert.True(t, repo_model.IsErrAttachmentNotExist(err))
	_ = strconv.FormatInt(user2.ID, 10)
}
