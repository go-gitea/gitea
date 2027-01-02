// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/egress/policy"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	mirror_service "gitea.dev/services/mirror"
	repo_service "gitea.dev/services/repository"
	wiki_service "gitea.dev/services/wiki"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMirrorPush(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, serverURL *url.URL) {
		t.Run("SettingsUpdate", func(t *testing.T) {
			session := loginUser(t, "user2")
			repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
			testCreatePushMirror(t, session, "user2", "repo2", "https://127.0.0.1/user1/repo1.git", "", "", "24h")

			pushMirrors, cnt, err := repo_model.GetPushMirrorsByRepoID(t.Context(), repo2.ID, db.ListOptions{})
			assert.NoError(t, err)
			assert.EqualValues(t, 1, cnt)
			assert.Equal(t, 24*time.Hour, pushMirrors[0].Interval)
			repo2PushMirrorID := pushMirrors[0].ID

			// update repo2 push mirror
			assert.True(t, doUpdatePushMirror(t, session, "user2", "repo2", repo2PushMirrorID, "10m0s"))
			pushMirror := unittest.AssertExistsAndLoadBean(t, &repo_model.PushMirror{ID: repo2PushMirrorID})
			assert.Equal(t, 10*time.Minute, pushMirror.Interval)

			// avoid updating repo2 push mirror from repo1
			assert.False(t, doUpdatePushMirror(t, session, "user2", "repo1", repo2PushMirrorID, "20m0s"))
			pushMirror = unittest.AssertExistsAndLoadBean(t, &repo_model.PushMirror{ID: repo2PushMirrorID})
			assert.Equal(t, 10*time.Minute, pushMirror.Interval) // not changed

			// avoid deleting repo2 push mirror from repo1
			assert.False(t, doRemovePushMirror(t, session, "user2", "repo1", repo2PushMirrorID))
			unittest.AssertExistsAndLoadBean(t, &repo_model.PushMirror{ID: repo2PushMirrorID})

			// delete repo2 push mirror
			assert.True(t, doRemovePushMirror(t, session, "user2", "repo2", repo2PushMirrorID))
			unittest.AssertNotExistsBean(t, &repo_model.PushMirror{ID: repo2PushMirrorID})
		})
		t.Run("APIDelete", func(t *testing.T) {
			testMirrorPushAPIDelete(t, serverURL)
		})
		t.Run("Push", func(t *testing.T) {
			testMirrorPush(t, serverURL)
		})
		t.Run("WikiDefaultBranchMismatch", func(t *testing.T) {
			testMirrorPushWikiDefaultBranchMismatch(t, serverURL)
		})
		t.Run("RepoBeingMigrated", func(t *testing.T) {
			testMirrorPushRepoBeingMigrated(t, serverURL)
		})
	})
}

// testMirrorPushRepoBeingMigrated checks that push mirrors can't be added while the repository is still
// being migrated: the migration (re)writes the git data, so the push mirror remote would get lost (#20319).
func testMirrorPushRepoBeingMigrated(t *testing.T, u *url.URL) {
	_ = db.TruncateBeans(t.Context(), &repo_model.PushMirror{})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), &repo_model.Repository{ID: repo.ID, Status: repo_model.RepositoryBeingMigrated}, "status"))
	defer func() {
		require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), &repo_model.Repository{ID: repo.ID, Status: repo.Status}, "status"))
	}()

	session := loginUser(t, "user2")
	req := NewRequestWithValues(t, "POST", "/user2/repo1/settings", map[string]string{
		"action":               "push-mirror-add",
		"push_mirror_address":  "https://127.0.0.1/user1/repo1.git",
		"push_mirror_interval": "24h",
	})
	resp := session.MakeRequest(t, req, http.StatusBadRequest)
	assert.Contains(t, resp.Body.String(), "being migrated")

	token := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteRepository)
	req = NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/push_mirrors", &api.CreatePushMirrorOption{
		RemoteAddress: u.String() + "user2/repo2.git",
		Interval:      "0",
	}).AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusUnprocessableEntity)
	assert.Contains(t, resp.Body.String(), "being migrated")

	unittest.AssertCount(t, &repo_model.PushMirror{RepoID: repo.ID}, 0)
}

func testMirrorPushAPIDelete(t *testing.T, u *url.URL) {
	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	token := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteRepository)
	createPushMirror := func() string {
		req := NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/push_mirrors", &api.CreatePushMirrorOption{
			RemoteAddress:  u.String() + "user2/repo1.git",
			RemoteUsername: "user2",
			RemotePassword: userPassword,
			Interval:       "0",
		}).AddTokenAuth(token)
		return DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.PushMirror{}).RemoteName
	}

	remoteName := createPushMirror()
	MakeRequest(t, NewRequest(t, "DELETE", "/api/v1/repos/user2/repo1/push_mirrors/"+remoteName).AddTokenAuth(token), http.StatusNoContent)
	_, err := git.GetRemoteAddress(t.Context(), repo1, remoteName)
	assert.True(t, git.IsRemoteNotExistError(err))
	MakeRequest(t, NewRequest(t, "DELETE", "/api/v1/repos/user2/repo1/push_mirrors/"+remoteName).AddTokenAuth(token), http.StatusNotFound)

	remoteName = createPushMirror()
	_, err = git.GetRemoteAddress(t.Context(), repo1.WikiStorageRepo(), remoteName)
	require.NoError(t, err)
	require.NoError(t, git.ManagedRemoteRemove(t.Context(), repo1, remoteName))
	MakeRequest(t, NewRequest(t, "DELETE", "/api/v1/repos/user2/repo1/push_mirrors/"+remoteName).AddTokenAuth(token), http.StatusNoContent)
	_, err = git.GetRemoteAddress(t.Context(), repo1.WikiStorageRepo(), remoteName)
	assert.True(t, git.IsRemoteNotExistError(err))
}

func testMirrorPush(t *testing.T, u *url.URL) {
	_ = db.TruncateBeans(t.Context(), &repo_model.PushMirror{})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	srcRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	mirrorRepo, err := repo_service.CreateRepositoryDirectly(t.Context(), user, user, repo_service.CreateRepoOptions{
		Name: "test-push-mirror",
	}, true)
	assert.NoError(t, err)

	session := loginUser(t, user.Name)

	branchPrefix := setting.Repository.PullRequest.MergeQueueBranchPrefix
	queueBranch, ordinaryBranch := branchPrefix+"queued", branchPrefix+"ordinary"
	for _, branch := range []string{queueBranch, ordinaryBranch} {
		require.NoError(t, git.CreateBranch(t.Context(), srcRepo, branch, "master"))
		defer func() { assert.NoError(t, git.DeleteBranch(t.Context(), srcRepo, branch, true)) }()
	}
	queueEntry := &pull_model.MergeQueueEntry{RepoID: srcRepo.ID, PullID: 2, GroupRef: git.BranchPrefix + queueBranch}
	require.NoError(t, db.Insert(t.Context(), queueEntry))
	defer func() { assert.NoError(t, db.DeleteByIDs[pull_model.MergeQueueEntry](t.Context(), queueEntry.ID)) }()

	pushMirrorURL := fmt.Sprintf("%s%s/%s", u.String(), url.PathEscape(user.Name), url.PathEscape(mirrorRepo.Name))
	testCreatePushMirror(t, session, user.Name, srcRepo.Name, pushMirrorURL, user.LowerName, userPassword, "0")

	mirrors, _, err := repo_model.GetPushMirrorsByRepoID(t.Context(), srcRepo.ID, db.ListOptions{})
	assert.NoError(t, err)
	assert.Len(t, mirrors, 1)

	ok := mirror_service.SyncPushMirror(t.Context(), mirrors[0].ID)
	assert.True(t, ok)
	assert.NotZero(t, unittest.AssertExistsAndLoadBean(t, &repo_model.PushMirror{ID: mirrors[0].ID}).LastUpdateUnix)

	srcGitRepo, err := git.OpenRepository(t.Context(), srcRepo)
	assert.NoError(t, err)
	defer srcGitRepo.Close()

	srcCommit, err := srcGitRepo.GetBranchCommit(t.Context(), "master")
	assert.NoError(t, err)

	mirrorGitRepo, err := git.OpenRepository(t.Context(), mirrorRepo)
	assert.NoError(t, err)
	defer mirrorGitRepo.Close()

	mirrorCommit, err := mirrorGitRepo.GetBranchCommit(t.Context(), "master")
	assert.NoError(t, err)

	assert.Equal(t, srcCommit.ID, mirrorCommit.ID)
	assert.False(t, git.IsBranchExist(t.Context(), mirrorRepo, queueBranch))
	assert.True(t, git.IsBranchExist(t.Context(), mirrorRepo, ordinaryBranch))

	defer test.MockVariableValue(&setting.Egress, setting.Egress)()
	setting.Egress.Migrations = setting.EgressPolicy{Mode: policy.Lax}
	assert.False(t, mirror_service.SyncPushMirror(t.Context(), mirrors[0].ID))
	assert.NotEmpty(t, unittest.AssertExistsAndLoadBean(t, &repo_model.PushMirror{ID: mirrors[0].ID}).LastError)

	// Cleanup
	assert.True(t, doRemovePushMirror(t, session, user.Name, srcRepo.Name, mirrors[0].ID))
	mirrors, _, err = repo_model.GetPushMirrorsByRepoID(t.Context(), srcRepo.ID, db.ListOptions{})
	assert.NoError(t, err)
	assert.Empty(t, mirrors)
}

func testMirrorPushWikiDefaultBranchMismatch(t *testing.T, u *url.URL) {
	_ = db.TruncateBeans(t.Context(), &repo_model.PushMirror{})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	srcRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	mirrorRepo, err := repo_service.CreateRepositoryDirectly(t.Context(), user, user, repo_service.CreateRepoOptions{
		Name:          "test-push-mirror-wiki",
		DefaultBranch: "develop",
		AutoInit:      true,
		Readme:        "Default",
	}, true)
	require.NoError(t, err)

	wikiBranch, err := git.GetDefaultBranch(t.Context(), srcRepo.WikiStorageRepo())
	require.NoError(t, err)
	require.NotEqual(t, mirrorRepo.DefaultBranch, wikiBranch)
	require.NoError(t, wiki_service.ChangeDefaultWikiBranch(t.Context(), mirrorRepo, wikiBranch))

	session := loginUser(t, user.Name)
	testAPICreateWikiPage(t, session, user.Name, mirrorRepo.Name, "Home", http.StatusCreated)
	wikiCommitID, err := git.GetBranchCommitID(t.Context(), mirrorRepo.WikiStorageRepo(), wikiBranch)
	require.NoError(t, err)
	require.NoError(t, git.CreateBranch(t.Context(), mirrorRepo.WikiStorageRepo(), mirrorRepo.DefaultBranch, wikiCommitID))

	pushMirrorURL := fmt.Sprintf("%s%s/%s", u.String(), url.PathEscape(user.Name), url.PathEscape(mirrorRepo.Name))
	testCreatePushMirror(t, session, user.Name, srcRepo.Name, pushMirrorURL, user.LowerName, userPassword, "0")

	mirrors, _, err := repo_model.GetPushMirrorsByRepoID(t.Context(), srcRepo.ID, db.ListOptions{})
	require.NoError(t, err)
	require.Len(t, mirrors, 1)

	require.True(t, mirror_service.SyncPushMirror(t.Context(), mirrors[0].ID))
	assert.False(t, git.IsBranchExist(t.Context(), mirrorRepo.WikiStorageRepo(), mirrorRepo.DefaultBranch))
	srcWikiCommitID, err := git.GetBranchCommitID(t.Context(), srcRepo.WikiStorageRepo(), wikiBranch)
	require.NoError(t, err)
	mirrorWikiCommitID, err := git.GetBranchCommitID(t.Context(), mirrorRepo.WikiStorageRepo(), wikiBranch)
	require.NoError(t, err)
	assert.Equal(t, srcWikiCommitID, mirrorWikiCommitID)
}

func testCreatePushMirror(t *testing.T, session *TestSession, owner, repo, address, username, password, interval string) {
	req := NewRequestWithValues(t, "POST", fmt.Sprintf("/%s/%s/settings", url.PathEscape(owner), url.PathEscape(repo)), map[string]string{
		"action":               "push-mirror-add",
		"push_mirror_address":  address,
		"push_mirror_username": username,
		"push_mirror_password": password,
		"push_mirror_interval": interval,
	})
	session.MakeRequest(t, req, http.StatusOK)

	flashMsg := session.GetCookieFlashMessage()
	assert.NotEmpty(t, flashMsg.SuccessMsg)
}

func doRemovePushMirror(t *testing.T, session *TestSession, owner, repo string, pushMirrorID int64) bool {
	req := NewRequestWithValues(t, "POST", fmt.Sprintf("/%s/%s/settings", url.PathEscape(owner), url.PathEscape(repo)), map[string]string{
		"action":         "push-mirror-remove",
		"push_mirror_id": strconv.FormatInt(pushMirrorID, 10),
	})
	resp := session.MakeRequest(t, req, NoExpectedStatus)
	flashMsg := session.GetCookieFlashMessage()
	return resp.Code == http.StatusOK && assert.NotEmpty(t, flashMsg.SuccessMsg)
}

func doUpdatePushMirror(t *testing.T, session *TestSession, owner, repo string, pushMirrorID int64, interval string) bool {
	req := NewRequestWithValues(t, "POST", fmt.Sprintf("/%s/%s/settings", owner, repo), map[string]string{
		"action":                 "push-mirror-update",
		"push_mirror_id":         strconv.FormatInt(pushMirrorID, 10),
		"push_mirror_interval":   interval,
		"push_mirror_defer_sync": "true",
	})
	resp := session.MakeRequest(t, req, NoExpectedStatus)
	return resp.Code == http.StatusOK
}
