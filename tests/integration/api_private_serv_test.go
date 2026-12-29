// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"context"
	"net/url"
	"testing"

	deploykey_model "gitea.dev/models/deploykey"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/user"
	"gitea.dev/modules/private"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIPrivateNoServ(t *testing.T) {
	onGiteaRun(t, func(*testing.T, *url.URL) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		key, user, err := private.ServNoCommand(ctx, 1)
		assert.NoError(t, err)
		assert.Equal(t, int64(2), user.ID)
		assert.Equal(t, "user2", user.Name)
		assert.Equal(t, int64(1), key.ID)
		assert.Equal(t, "user2@localhost", key.Name)

		keyContent := "sk-ecdsa-sha2-nistp256@openssh.com AAAAInNrLWVjZHNhLXNoYTItbmlzdHAyNTZAb3BlbnNzaC5jb20AAAAIbmlzdHAyNTYAAABBBGXEEzWmm1dxb+57RoK5KVCL0w2eNv9cqJX2AGGVlkFsVDhOXHzsadS3LTK4VlEbbrDMJdoti9yM8vclA8IeRacAAAAEc3NoOg== nocomment"
		deployKey, err := deploykey_model.AddDeployKey(ctx, &deploykey_model.DeployKey{RepoID: 1, KeyType: deploykey_model.KeyTypeSSH, Name: "test-deploy", Mode: perm.AccessModeRead}, keyContent)
		assert.NoError(t, err)

		key, user, err = private.ServNoCommand(ctx, deployKey.KeyID)
		assert.NoError(t, err)
		assert.Empty(t, user)
		assert.Equal(t, deployKey.KeyID, key.ID)
		assert.Equal(t, "(DeployKey)", key.Name)
	})
}

func TestAPIPrivateServ(t *testing.T) {
	onGiteaRun(t, func(*testing.T, *url.URL) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		for _, testCase := range []struct {
			ownerName, repoName string
			mode                perm.AccessMode
			repoID              int64
		}{
			// Can push to a repo we own
			{"user2", "repo1", perm.AccessModeWrite, 1},
			// Cannot push to a private repo we're not associated with
			{"user15", "big_test_private_1", perm.AccessModeWrite, 0},
			// Cannot pull from a private repo we're not associated with
			{"user15", "big_test_private_1", perm.AccessModeRead, 0},
			// Can pull from a public repo we're not associated with
			{"user5", "repo4", perm.AccessModeRead, 4},
			// Cannot pull disabled units of a public repo
			{"user15", "big_test_public_1", perm.AccessModeRead, 0},
			{"user15", "big_test_public_1.wiki", perm.AccessModeRead, 0},
			// Cannot push to a public repo we're not associated with
			{"user5", "repo4", perm.AccessModeWrite, 0},
		} {
			results, extra := private.ServCommand(ctx, 1, testCase.ownerName, testCase.repoName, testCase.mode, "git-upload-pack", "")
			if testCase.repoID == 0 {
				assert.Error(t, extra.Error)
				assert.Empty(t, results)
			} else {
				assert.NoError(t, extra.Error)
				assert.False(t, results.IsWiki)
				assert.Empty(t, results.UserExtDoerData)
				assert.Equal(t, int64(1), results.PublicKeyID)
				assert.Equal(t, "user2", results.UserName)
				assert.Equal(t, int64(2), results.UserID)
				assert.Equal(t, testCase.ownerName, results.OwnerName)
				assert.Equal(t, testCase.repoName, results.RepoName)
				assert.Equal(t, testCase.repoID, results.RepoID)
			}
		}

		require.NoError(t, repo_model.NewRedirect(ctx, 15, 19, "old_private", "big_test_private_1"))
		_, extra := private.ServCommand(ctx, 1, "user15", "old_private", perm.AccessModeRead, "git-upload-pack", "")
		assert.Contains(t, extra.UserMsg, "user15/old_private")
		assert.NotContains(t, extra.UserMsg, "big_test_private_1")

		// Add reading deploy key
		testContent := "sk-ecdsa-sha2-nistp256@openssh.com AAAAInNrLWVjZHNhLXNoYTItbmlzdHAyNTZAb3BlbnNzaC5jb20AAAAIbmlzdHAyNTYAAABBBGXEEzWmm1dxb+57RoK5KVCL0w2eNv9cqJX2AGGVlkFsVDhOXHzsadS3LTK4VlEbbrDMJdoti9yM8vclA8IeRacAAAAEc3NoOg== nocomment"
		deployKey, err := deploykey_model.AddDeployKey(ctx, &deploykey_model.DeployKey{RepoID: 19, KeyType: deploykey_model.KeyTypeSSH, Name: "test-deploy", Mode: perm.AccessModeRead}, testContent)
		assert.NoError(t, err)

		// Can pull from repo we're a deploy-key for
		deployKeyUser := user.NewDeployKeyUser()
		results, extra := private.ServCommand(ctx, deployKey.KeyID, "user15", "big_test_private_1", perm.AccessModeRead, "git-upload-pack", "")
		assert.NoError(t, extra.Error)
		assert.False(t, results.IsWiki)
		assert.NotEmpty(t, results.UserExtDoerData)
		assert.Equal(t, deployKey.KeyID, results.PublicKeyID)
		assert.Equal(t, deployKeyUser.Name, results.UserName)
		assert.Equal(t, deployKeyUser.ID, results.UserID)
		assert.Equal(t, "user15", results.OwnerName)
		assert.Equal(t, "big_test_private_1", results.RepoName)
		assert.Equal(t, int64(19), results.RepoID)

		// Cannot push to a private repo with reading key
		results, extra = private.ServCommand(ctx, deployKey.KeyID, "user15", "big_test_private_1", perm.AccessModeWrite, "git-upload-pack", "")
		assert.Error(t, extra.Error)
		assert.Empty(t, results)

		// Cannot pull from a private repo we're not associated with
		results, extra = private.ServCommand(ctx, deployKey.KeyID, "user15", "big_test_private_2", perm.AccessModeRead, "git-upload-pack", "")
		assert.Error(t, extra.Error)
		assert.Empty(t, results)

		// Cannot pull from a public repo we're not associated with
		results, extra = private.ServCommand(ctx, deployKey.KeyID, "user15", "big_test_public_1", perm.AccessModeRead, "git-upload-pack", "")
		assert.Error(t, extra.Error)
		assert.Empty(t, results)

		// Add writing deploy key
		testContent = "sk-ecdsa-sha2-nistp256@openssh.com AAAAInNrLWVjZHNhLXNoYTItbmlzdHAyNTZAb3BlbnNzaC5jb20AAAAIbmlzdHAyNTYAAABBBGXEEzWmm1dxb+57RoK5KVCL0w2eNv9cqJX2AGGVlkFsVDhOXHzsadS3LTK4VlEbbrDMJdoti9yM8vclA8IeRacAAAAEc3NoOg== nocomment"
		deployKey, err = deploykey_model.AddDeployKey(ctx, &deploykey_model.DeployKey{RepoID: 20, KeyType: deploykey_model.KeyTypeSSH, Name: "test-deploy", Mode: perm.AccessModeWrite, ExpiresUnix: timeutil.TimeStampNow().Add(60)}, testContent)
		assert.NoError(t, err)

		// Cannot push to a private repo with reading key
		results, extra = private.ServCommand(ctx, deployKey.KeyID, "user15", "big_test_private_1", perm.AccessModeWrite, "git-upload-pack", "")
		assert.Error(t, extra.Error)
		assert.Empty(t, results)

		for _, mode := range []perm.AccessMode{
			// Can pull from repo we're a writing deploy key for
			perm.AccessModeRead,
			// Can push to repo we're a writing deploy key for
			perm.AccessModeWrite,
		} {
			results, extra = private.ServCommand(ctx, deployKey.KeyID, "user15", "big_test_private_2", mode, "git-upload-pack", "")
			assert.NoError(t, extra.Error)
			assert.False(t, results.IsWiki)
			assert.NotEmpty(t, results.UserExtDoerData)
			assert.Equal(t, deployKey.KeyID, results.PublicKeyID)
			assert.Equal(t, deployKeyUser.Name, results.UserName)
			assert.Equal(t, deployKeyUser.ID, results.UserID)
			assert.Equal(t, "user15", results.OwnerName)
			assert.Equal(t, "big_test_private_2", results.RepoName)
			assert.Equal(t, int64(20), results.RepoID)
		}

		defer timeutil.MockSet(deployKey.ExpiresUnix.AsTime())()
		_, extra = private.ServCommand(ctx, deployKey.KeyID, "user15", "big_test_private_2", perm.AccessModeRead, "git-upload-pack", "")
		assert.Contains(t, extra.UserMsg, "has expired")
	})
}
