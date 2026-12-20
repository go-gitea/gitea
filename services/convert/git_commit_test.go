// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"testing"
	"time"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToCommitMetaAndTree(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	sha1 := git.Sha1ObjectFormat
	signature := &git.Signature{Name: "Test Signature", Email: "test@email.com", When: time.Unix(0, 0)}
	tag := &git.Tag{
		Name:          "Test Tag",
		ID:            sha1.EmptyObjectID(),
		Object:        sha1.EmptyObjectID(),
		Type:          "Test Type",
		Tagger:        signature,
		CommitMessage: git.CommitMessage{MessageRaw: "Test Message"},
	}

	commitMeta := ToCommitMeta(repo, tag)

	assert.NotNil(t, commitMeta)
	assert.Equal(t, &api.CommitMeta{
		SHA:     sha1.EmptyObjectID().String(),
		URL:     repo.APIURL() + "/git/commits/" + sha1.EmptyObjectID().String(),
		Created: time.Unix(0, 0),
	}, commitMeta)

	commit := &git.Commit{
		ID:        git.MustIDFromString("65f1bf27bc3bf70f64657658635e66094edbcb4d"),
		TreeID:    git.MustIDFromString("2a2f1d4670728a2e10049e345bd7a276468beab6"),
		Author:    signature,
		Committer: signature,
	}

	apiCommit, err := ToCommit(t.Context(), repo, nil, commit, nil, ToCommitOptions{})
	require.NoError(t, err)
	assert.Equal(t, "2a2f1d4670728a2e10049e345bd7a276468beab6", apiCommit.RepoCommit.Tree.SHA)
	assert.Equal(t, repo.APIURL()+"/git/trees/2a2f1d4670728a2e10049e345bd7a276468beab6", apiCommit.RepoCommit.Tree.URL)
	assert.Equal(t, "65f1bf27bc3bf70f64657658635e66094edbcb4d", apiCommit.SHA)
}

func TestToPushPayloadPusherEmail(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Service.NoReplyAddress, "noreply.example.org")()

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	opts := &repository.PushUpdateOptions{RefFullName: git.RefNameFromBranch("master")}

	// the pusher's real email is used if the user doesn't keep the email private
	user1 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	require.False(t, user1.KeepEmailPrivate)
	payload, err := ToPushPayload(t.Context(), repo, user1, opts, repository.NewPushCommits())
	require.NoError(t, err)
	assert.Equal(t, user1.Email, payload.Pusher.Email)
	assert.Equal(t, user1.Email, payload.Sender.Email)
	assert.False(t, payload.Pusher.IsAdmin, "private fields must not be exposed")

	// the placeholder email is used if the user keeps the email private
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	require.True(t, user2.KeepEmailPrivate)
	payload, err = ToPushPayload(t.Context(), repo, user2, opts, repository.NewPushCommits())
	require.NoError(t, err)
	assert.Equal(t, user2.GetPlaceholderEmail(), payload.Pusher.Email)
	assert.Equal(t, user2.GetPlaceholderEmail(), payload.Sender.Email)
}
