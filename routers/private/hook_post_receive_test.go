// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package private

import (
	"net/http"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/json"
	"gitea.dev/modules/private"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHookPostReceiveRespondWithTrailerArchivedBaseRepo(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	baseRepo := &repo_model.Repository{
		ID:            10,
		OwnerID:       12,
		OwnerName:     "user12",
		Name:          "repo10",
		DefaultBranch: "master",
		IsArchived:    true,
		Units:         []*repo_model.RepoUnit{{Type: unit.TypePullRequests}},
	}
	forkRepo := &repo_model.Repository{
		ID:            11,
		OwnerID:       13,
		OwnerName:     "user13",
		Name:          "repo11",
		DefaultBranch: "master",
		IsFork:        true,
		ForkID:        baseRepo.ID,
		BaseRepo:      baseRepo,
		Units:         []*repo_model.RepoUnit{{Type: unit.TypePullRequests}},
	}

	ctx, resp := contexttest.MockPrivateContext(t, "/")
	opts := &private.HookOptions{
		OldCommitIDs: []string{git.Sha1ObjectFormat.EmptyObjectID().String(), git.Sha1ObjectFormat.EmptyObjectID().String()},
		NewCommitIDs: []string{"1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"},
		RefFullNames: []git.RefName{git.RefNameFromBranch("master"), git.RefNameFromBranch("feature")},
	}

	hookPostReceiveRespondWithTrailer(ctx, opts, forkRepo)
	require.Equal(t, http.StatusOK, resp.Code)

	var res private.HookPostReceiveResult
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &res))
	require.Len(t, res.Results, 2)
	// Pushing to the fork's default branch should not suggest a PR when baseRepo fell back to the fork itself
	assert.False(t, res.Results[0].Message)
	assert.Empty(t, res.Results[0].URL)
	// Pushing to a feature branch should suggest a PR on the fork
	assert.True(t, res.Results[1].Message)
	assert.True(t, res.Results[1].Create)
	assert.Equal(t, forkRepo.HTMLURL()+"/pulls/new/feature", res.Results[1].URL)
}
