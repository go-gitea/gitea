// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"math"
	"net/http"
	"testing"
	"time"

	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/lfs"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPILFSLocks(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("NotStarted", func(t *testing.T) {
		defer test.MockVariableValue(&setting.LFS.StartServer, false)()
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

		req := NewRequestf(t, "GET", "/%s/%s.git/info/lfs/locks", user.Name, repo.Name)
		MakeRequest(t, req, http.StatusNotFound)
		req = NewRequestf(t, "POST", "/%s/%s.git/info/lfs/locks", user.Name, repo.Name)
		MakeRequest(t, req, http.StatusNotFound)
		req = NewRequestf(t, "GET", "/%s/%s.git/info/lfs/locks/verify", user.Name, repo.Name)
		MakeRequest(t, req, http.StatusNotFound)
		req = NewRequestf(t, "GET", "/%s/%s.git/info/lfs/locks/10/unlock", user.Name, repo.Name)
		MakeRequest(t, req, http.StatusNotFound)
	})

	t.Run("NotLogin", func(t *testing.T) {
		defer test.MockVariableValue(&setting.LFS.StartServer, true)()
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

		req := NewRequestf(t, "GET", "/%s/%s.git/info/lfs/locks", user.Name, repo.Name)
		req.Header.Set("Accept", lfs.MediaType)
		resp := MakeRequest(t, req, http.StatusUnauthorized)
		lfsLockError := DecodeJSON(t, resp, &api.LFSLockError{})
		assert.Equal(t, "Unauthorized", lfsLockError.Message)
	})

	t.Run("Logged", func(t *testing.T) {
		defer test.MockVariableValue(&setting.LFS.StartServer, true)()
		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}) // in org 3
		user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4}) // in org 3

		repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
		repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}) // own by org 3

		tests := []struct {
			user       *user_model.User
			repo       *repo_model.Repository
			path       string
			httpResult int
			addTime    []int
		}{
			{user: user2, repo: repo1, path: "foo/bar.zip", httpResult: http.StatusCreated, addTime: []int{0}},
			{user: user2, repo: repo1, path: "path/test", httpResult: http.StatusCreated, addTime: []int{0}},
			{user: user2, repo: repo1, path: "path/test", httpResult: http.StatusConflict},
			{user: user2, repo: repo1, path: "Foo/BaR.zip", httpResult: http.StatusConflict},
			{user: user2, repo: repo1, path: "Foo/Test/../subFOlder/../Relative/../BaR.zip", httpResult: http.StatusConflict},
			{user: user4, repo: repo1, path: "FoO/BaR.zip", httpResult: http.StatusForbidden},
			{user: user4, repo: repo1, path: "path/test-user4", httpResult: http.StatusForbidden},
			{user: user4, repo: repo2, path: "foo", httpResult: http.StatusNotFound},
			{user: user4, repo: &repo_model.Repository{OwnerName: "user2", Name: "no-such-repo"}, path: "foo", httpResult: http.StatusNotFound},
			{user: user2, repo: repo1, path: "patH/Test-user4", httpResult: http.StatusCreated, addTime: []int{0}},
			{user: user2, repo: repo1, path: "some/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/long/path", httpResult: http.StatusCreated, addTime: []int{0}},

			{user: user2, repo: repo3, path: "test/foo/bar.zip", httpResult: http.StatusCreated, addTime: []int{1, 2}},
			{user: user4, repo: repo3, path: "test/foo/bar.zip", httpResult: http.StatusConflict},
			{user: user4, repo: repo3, path: "test/foo/bar.bin", httpResult: http.StatusCreated, addTime: []int{1, 2}},
		}

		resultsTests := []struct {
			user        *user_model.User
			repo        *repo_model.Repository
			totalCount  int
			oursCount   int
			theirsCount int
			locksOwners []*user_model.User
			locksTimes  []time.Time
		}{
			{user: user2, repo: repo1, totalCount: 4, oursCount: 4, theirsCount: 0, locksOwners: []*user_model.User{user2, user2, user2, user2}, locksTimes: []time.Time{}},
			{user: user2, repo: repo3, totalCount: 2, oursCount: 1, theirsCount: 1, locksOwners: []*user_model.User{user2, user4}, locksTimes: []time.Time{}},
			{user: user4, repo: repo3, totalCount: 2, oursCount: 1, theirsCount: 1, locksOwners: []*user_model.User{user2, user4}, locksTimes: []time.Time{}},
		}

		deleteTests := []struct {
			user   *user_model.User
			repo   *repo_model.Repository
			lockID string
		}{}

		sessions := map[string]*TestSession{
			user2.Name: loginUser(t, user2.Name),
			user4.Name: loginUser(t, user4.Name),
		}

		// create locks
		for _, test := range tests {
			session := sessions[test.user.Name]
			req := NewRequestWithJSON(t, "POST", fmt.Sprintf("/%s.git/info/lfs/locks", test.repo.FullName()), map[string]string{"path": test.path})
			req.Header.Set("Accept", lfs.AcceptHeader)
			req.Header.Set("Content-Type", lfs.MediaType)
			resp := session.MakeRequest(t, req, test.httpResult)
			if len(test.addTime) > 0 {
				lfsLock := DecodeJSON(t, resp, &api.LFSLockResponse{})
				assert.Equal(t, test.user.Name, lfsLock.Lock.Owner.Name)
				assert.Equal(t, lfsLock.Lock.LockedAt.Format(time.RFC3339), lfsLock.Lock.LockedAt.Format(time.RFC3339Nano)) // locked at should be rounded to second
				for _, id := range test.addTime {
					resultsTests[id].locksTimes = append(resultsTests[id].locksTimes, time.Now())
				}
			}
		}

		token := getTokenForLoggedInUser(t, sessions[user4.Name], auth_model.AccessTokenScopeReadUser)
		req := NewRequestf(t, "GET", "/%s.git/info/lfs/locks", repo2.FullName()).AddBasicAuth(user4.Name, token).SetHeader("Accept", lfs.MediaType)
		MakeRequest(t, req, http.StatusNotFound)

		// check creation
		for _, test := range resultsTests {
			session := sessions[test.user.Name]
			req := NewRequestf(t, "GET", "/%s.git/info/lfs/locks", test.repo.FullName())
			req.Header.Set("Accept", lfs.AcceptHeader)
			resp := session.MakeRequest(t, req, http.StatusOK)
			lfsLocks := DecodeJSON(t, resp, &api.LFSLockList{})
			assert.Len(t, lfsLocks.Locks, test.totalCount)
			for i, lock := range lfsLocks.Locks {
				assert.Equal(t, test.locksOwners[i].Name, lock.Owner.Name)
				assert.WithinDuration(t, test.locksTimes[i], lock.LockedAt, 10*time.Second)
				assert.Equal(t, lock.LockedAt.Format(time.RFC3339), lock.LockedAt.Format(time.RFC3339Nano)) // locked at should be rounded to second
			}

			req = NewRequestWithJSON(t, "POST", fmt.Sprintf("/%s.git/info/lfs/locks/verify", test.repo.FullName()), map[string]string{})
			req.Header.Set("Accept", lfs.AcceptHeader)
			req.Header.Set("Content-Type", lfs.MediaType)
			resp = session.MakeRequest(t, req, http.StatusOK)
			lfsLocksVerify := DecodeJSON(t, resp, &api.LFSLockListVerify{})
			assert.Len(t, lfsLocksVerify.Ours, test.oursCount)
			assert.Len(t, lfsLocksVerify.Theirs, test.theirsCount)
			for _, lock := range lfsLocksVerify.Ours {
				assert.Equal(t, test.user.Name, lock.Owner.Name)
				deleteTests = append(deleteTests, struct {
					user   *user_model.User
					repo   *repo_model.Repository
					lockID string
				}{test.user, test.repo, lock.ID})
			}
			for _, lock := range lfsLocksVerify.Theirs {
				assert.NotEqual(t, test.user.DisplayName(), lock.Owner.Name)
			}
		}

		// remove all locks
		for _, test := range deleteTests {
			session := sessions[test.user.Name]
			req := NewRequestWithJSON(t, "POST", fmt.Sprintf("/%s.git/info/lfs/locks/%s/unlock", test.repo.FullName(), test.lockID), map[string]string{})
			req.Header.Set("Accept", lfs.AcceptHeader)
			req.Header.Set("Content-Type", lfs.MediaType)
			resp := session.MakeRequest(t, req, http.StatusOK)
			lfsLockRep := DecodeJSON(t, resp, &api.LFSLockResponse{})
			assert.Equal(t, test.lockID, lfsLockRep.Lock.ID)
			assert.Equal(t, test.user.Name, lfsLockRep.Lock.Owner.Name)
		}

		// check that we don't have any lock
		for _, test := range resultsTests {
			session := sessions[test.user.Name]
			req := NewRequestf(t, "GET", "/%s.git/info/lfs/locks", test.repo.FullName())
			req.Header.Set("Accept", lfs.AcceptHeader)
			resp := session.MakeRequest(t, req, http.StatusOK)
			lfsLocks := DecodeJSON(t, resp, &api.LFSLockList{})
			assert.Empty(t, lfsLocks.Locks)
		}
	})

	t.Run("Paging", func(t *testing.T) {
		defer test.MockVariableValue(&setting.LFS.StartServer, true)()
		defer test.MockVariableValue(&setting.LFS.LocksPagingNum, 2)()
		repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		session := loginUser(t, "user2")

		paths := []string{"paging-a", "paging-b", "paging-c"}
		for _, path := range paths {
			req := NewRequestWithJSON(t, "POST", fmt.Sprintf("/%s.git/info/lfs/locks", repo1.FullName()), map[string]string{"path": path})
			req.Header.Set("Accept", lfs.AcceptHeader)
			session.MakeRequest(t, req, http.StatusCreated)
		}

		for _, limit := range []string{"", "-1", "100"} {
			var listed []string
			for cursor, pages := "", 0; pages == 0 || cursor != ""; pages++ {
				require.Less(t, pages, 4)
				req := NewRequestf(t, "GET", "/%s.git/info/lfs/locks?cursor=%s&limit=%s", repo1.FullName(), cursor, limit)
				req.Header.Set("Accept", lfs.AcceptHeader)
				lfsLocks := DecodeJSON(t, session.MakeRequest(t, req, http.StatusOK), &api.LFSLockList{})
				assert.LessOrEqual(t, len(lfsLocks.Locks), 2)
				for _, lock := range lfsLocks.Locks {
					listed = append(listed, lock.Path)
				}
				cursor = lfsLocks.Next
			}
			assert.Equal(t, paths, listed)
		}

		var verified []string
		for cursor, pages := "", 0; pages == 0 || cursor != ""; pages++ {
			require.Less(t, pages, 4)
			req := NewRequestWithJSON(t, "POST", fmt.Sprintf("/%s.git/info/lfs/locks/verify", repo1.FullName()), api.LFSLockVerifyRequest{Cursor: cursor, Limit: 1})
			req.Header.Set("Accept", lfs.AcceptHeader)
			lfsLocks := DecodeJSON(t, session.MakeRequest(t, req, http.StatusOK), &api.LFSLockListVerify{})
			assert.LessOrEqual(t, len(lfsLocks.Ours), 1)
			for _, lock := range lfsLocks.Ours {
				verified = append(verified, lock.Path)
			}
			cursor = lfsLocks.Next
		}
		assert.Equal(t, paths, verified)

		req := NewRequestWithBody(t, "POST", fmt.Sprintf("/%s.git/info/lfs/locks/verify", repo1.FullName()), http.NoBody)
		req.Header.Set("Accept", lfs.AcceptHeader)
		assert.Len(t, DecodeJSON(t, session.MakeRequest(t, req, http.StatusOK), &api.LFSLockListVerify{}).Ours, 2)

		defer test.MockVariableValue(&setting.LFS.LocksPagingNum, -1)()
		req = NewRequestf(t, "GET", "/%s.git/info/lfs/locks?limit=%d", repo1.FullName(), math.MaxInt)
		req.Header.Set("Accept", lfs.AcceptHeader)
		session.MakeRequest(t, req, http.StatusOK)
	})
}
