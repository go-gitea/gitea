// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package externalaccount

import (
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/structs"

	"github.com/markbates/goth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnsureLinkExternalToUserUpdatesMigrations(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	_, err := db.GetEngine(ctx).ID(1).Cols("original_service_type").Update(&repo_model.Repository{OriginalServiceType: structs.GithubService})
	require.NoError(t, err)
	_, err = db.GetEngine(ctx).ID(1).Cols("poster_id", "original_author", "original_author_id").
		Update(&issues_model.Issue{PosterID: -1, OriginalAuthor: "octocat", OriginalAuthorID: 12345})
	require.NoError(t, err)

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	gothUser := goth.User{Provider: "github", UserID: "12345"}

	require.NoError(t, EnsureLinkExternalToUser(ctx, 1, user, gothUser))
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	assert.Equal(t, user.ID, issue.PosterID)
	assert.Empty(t, issue.OriginalAuthor)
	assert.Zero(t, issue.OriginalAuthorID)

	// an existing link (a later sign-in) doesn't run the migration again
	_, err = db.GetEngine(ctx).ID(1).Cols("poster_id", "original_author", "original_author_id").
		Update(&issues_model.Issue{PosterID: -1, OriginalAuthor: "octocat", OriginalAuthorID: 12345})
	require.NoError(t, err)
	require.NoError(t, EnsureLinkExternalToUser(ctx, 1, user, gothUser))
	issue = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	assert.EqualValues(t, -1, issue.PosterID)
}
