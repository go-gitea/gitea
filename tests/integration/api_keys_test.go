// Copyright 2017 The Gogs Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	asymkey_model "gitea.dev/models/asymkey"
	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	deploykey_model "gitea.dev/models/deploykey"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

func TestViewDeployKeysNoLogin(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("view", func(t *testing.T) {
		req := NewRequest(t, "GET", "/api/v1/repos/user2/repo1/keys")
		MakeRequest(t, req, http.StatusUnauthorized)
	})

	t.Run("create", func(t *testing.T) {
		req := NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/keys", api.CreateKeyOption{
			Title: "title",
			Key:   "key",
		})
		MakeRequest(t, req, http.StatusUnauthorized)
	})

	t.Run("get", func(t *testing.T) {
		req := NewRequest(t, "GET", "/api/v1/repos/user2/repo1/keys/1")
		MakeRequest(t, req, http.StatusUnauthorized)
	})

	t.Run("delete", func(t *testing.T) {
		req := NewRequest(t, "DELETE", "/api/v1/repos/user2/repo1/keys/1")
		MakeRequest(t, req, http.StatusUnauthorized)
	})
}

func TestCreateDeployKey(t *testing.T) {
	for _, testCase := range []struct {
		name     string
		readOnly bool
		mode     perm.AccessMode
	}{
		{"read-only", true, perm.AccessModeRead},
		{"read-write", false, perm.AccessModeWrite},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			defer tests.PrepareTestEnv(t)()
			repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{Name: "repo1"})
			repoOwner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

			session := loginUser(t, repoOwner.Name)
			token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
			keysURL := fmt.Sprintf("/api/v1/repos/%s/%s/keys", repoOwner.Name, repo.Name)
			rawKeyBody := api.CreateKeyOption{
				Title:    testCase.name,
				Key:      "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABgQC4cn+iXnA4KvcQYSV88vGn0Yi91vG47t1P7okprVmhNTkipNRIHWr6WdCO4VDr/cvsRkuVJAsLO2enwjGWWueOO6BodiBgyAOZ/5t5nJNMCNuLGT5UIo/RI1b0WRQwxEZTRjt6mFNw6lH14wRd8ulsr9toSWBPMOGWoYs1PDeDL0JuTjL+tr1SZi/EyxCngpYszKdXllJEHyI79KQgeD0Vt3pTrkbNVTOEcCNqZePSVmUH8X8Vhugz3bnE0/iE9Pb5fkWO9c4AnM1FgI/8Bvp27Fw2ShryIXuR6kKvUqhVMTuOSDHwu6A8jLE5Owt3GAYugDpDYuwTVNGrHLXKpPzrGGPE/jPmaLCMZcsdkec95dYeU3zKODEm8UQZFhmJmDeWVJ36nGrGZHL4J5aTTaeFUJmmXDaJYiJ+K2/ioKgXqnXvltu0A9R8/LGy4nrTJRr4JMLuJFoUXvGm1gXQ70w2LSpk6yl71RNC0hCtsBe8BP8IhYCM0EP5jh7eCMQZNvM= nocomment\n",
				ReadOnly: testCase.readOnly,
			}
			req := NewRequestWithJSON(t, "POST", keysURL, rawKeyBody).
				AddTokenAuth(token)
			resp := MakeRequest(t, req, http.StatusCreated)

			newDeployKey := DecodeJSON(t, resp, &api.DeployKey{})
			unittest.AssertExistsAndLoadBean(t, &deploykey_model.DeployKey{
				ID:   newDeployKey.ID,
				Name: rawKeyBody.Title,
				Mode: testCase.mode,
			})

			// Using the ID of a key that does not belong to the repository must fail
			if testCase.readOnly {
				req := NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/%s/keys/%d", repoOwner.Name, repo.Name, newDeployKey.ID)).
					AddTokenAuth(token)
				MakeRequest(t, req, http.StatusOK)

				session5 := loginUser(t, "user5")
				token5 := getTokenForLoggedInUser(t, session5, auth_model.AccessTokenScopeWriteRepository)
				req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/user5/repo4/keys/%d", newDeployKey.ID)).
					AddTokenAuth(token5)
				MakeRequest(t, req, http.StatusNotFound)
			}
		})
	}
}

func TestCreateUserKey(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "user1"})

	session := loginUser(t, "user1")
	token := url.QueryEscape(getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteUser))
	keyType := "ssh-rsa"
	keyContent := "AAAAB3NzaC1yc2EAAAADAQABAAABgQC4cn+iXnA4KvcQYSV88vGn0Yi91vG47t1P7okprVmhNTkipNRIHWr6WdCO4VDr/cvsRkuVJAsLO2enwjGWWueOO6BodiBgyAOZ/5t5nJNMCNuLGT5UIo/RI1b0WRQwxEZTRjt6mFNw6lH14wRd8ulsr9toSWBPMOGWoYs1PDeDL0JuTjL+tr1SZi/EyxCngpYszKdXllJEHyI79KQgeD0Vt3pTrkbNVTOEcCNqZePSVmUH8X8Vhugz3bnE0/iE9Pb5fkWO9c4AnM1FgI/8Bvp27Fw2ShryIXuR6kKvUqhVMTuOSDHwu6A8jLE5Owt3GAYugDpDYuwTVNGrHLXKpPzrGGPE/jPmaLCMZcsdkec95dYeU3zKODEm8UQZFhmJmDeWVJ36nGrGZHL4J5aTTaeFUJmmXDaJYiJ+K2/ioKgXqnXvltu0A9R8/LGy4nrTJRr4JMLuJFoUXvGm1gXQ70w2LSpk6yl71RNC0hCtsBe8BP8IhYCM0EP5jh7eCMQZNvM="
	rawKeyBody := api.CreateKeyOption{
		Title: "test-key",
		Key:   keyType + " " + keyContent,
	}
	req := NewRequestWithJSON(t, "POST", "/api/v1/user/keys", rawKeyBody).
		AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusCreated)

	newPublicKey := DecodeJSON(t, resp, &api.PublicKey{})
	fingerprint, err := asymkey_model.CalcFingerprint(rawKeyBody.Key)
	assert.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t, &asymkey_model.PublicKey{
		ID:          newPublicKey.ID,
		OwnerID:     user.ID,
		Name:        rawKeyBody.Title,
		Fingerprint: fingerprint,
		Mode:        perm.AccessModeWrite,
	})
	event := unittest.AssertExistsAndLoadBean(t, &audit_model.Event{Action: audit_model.UserKeySSHAdd, ScopeID: user.ID})
	assert.Equal(t, fingerprint, audit_model.DecodeMetadata(event.Metadata)["fingerprint"])

	// Search by fingerprint
	for _, url := range []string{
		"/api/v1/user/keys?fingerprint=" + newPublicKey.Fingerprint,
		fmt.Sprintf("/api/v1/users/%s/keys?fingerprint=%s", user.Name, newPublicKey.Fingerprint),
	} {
		req = NewRequest(t, "GET", url).AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)

		fingerprintPublicKeys := DecodeJSON(t, resp, []api.PublicKey{})
		assert.Equal(t, newPublicKey.Fingerprint, fingerprintPublicKeys[0].Fingerprint)
		assert.Equal(t, newPublicKey.ID, fingerprintPublicKeys[0].ID)
		assert.Equal(t, user.ID, fingerprintPublicKeys[0].Owner.ID)
	}

	// Fail search by fingerprint
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/user/keys?fingerprint=%sA", newPublicKey.Fingerprint)).
		AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)

	fingerprintPublicKeys := DecodeJSON(t, resp, []api.PublicKey{})
	assert.Empty(t, fingerprintPublicKeys)

	// Fail searching for wrong users key
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/users/%s/keys?fingerprint=%s", "user2", newPublicKey.Fingerprint)).
		AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)

	fingerprintPublicKeys = DecodeJSON(t, resp, []api.PublicKey{})
	assert.Empty(t, fingerprintPublicKeys)

	// Now login as user 2
	session2 := loginUser(t, "user2")
	token2 := getTokenForLoggedInUser(t, session2, auth_model.AccessTokenScopeWriteUser)

	// Should find key even though not ours, but we shouldn't know whose it is
	for _, url := range []string{
		"/api/v1/user/keys?fingerprint=" + newPublicKey.Fingerprint,
		fmt.Sprintf("/api/v1/users/%s/keys?fingerprint=%s", user.Name, newPublicKey.Fingerprint),
	} {
		req = NewRequest(t, "GET", url).AddTokenAuth(token2)
		resp = MakeRequest(t, req, http.StatusOK)

		fingerprintPublicKeys := DecodeJSON(t, resp, []api.PublicKey{})
		assert.Equal(t, newPublicKey.Fingerprint, fingerprintPublicKeys[0].Fingerprint)
		assert.Equal(t, newPublicKey.ID, fingerprintPublicKeys[0].ID)
		assert.Nil(t, fingerprintPublicKeys[0].Owner)
	}

	// Fail when searching for key if it is not ours
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/users/%s/keys?fingerprint=%s", "user2", newPublicKey.Fingerprint)).
		AddTokenAuth(token2)
	resp = MakeRequest(t, req, http.StatusOK)

	fingerprintPublicKeys = DecodeJSON(t, resp, []api.PublicKey{})
	assert.Empty(t, fingerprintPublicKeys)

	MakeRequest(t, NewRequestf(t, "GET", "/api/v1/user/keys/%d", newPublicKey.ID).AddTokenAuth(token2), http.StatusNotFound)
	MakeRequest(t, NewRequestf(t, "DELETE", "/api/v1/user/keys/%d", newPublicKey.ID).AddTokenAuth(token2), http.StatusNotFound)
}

func TestCreateDeployToken(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{Name: "repo1"})
	repoOwner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

	session := loginUser(t, repoOwner.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	keysURL := fmt.Sprintf("/api/v1/repos/%s/%s/keys", repoOwner.Name, repo.Name)

	req := NewRequestWithJSON(t, "POST", keysURL+"/tokens", api.CreateDeployKeyTokenOption{Title: "ci", ReadOnly: true}).
		AddTokenAuth(token)
	created := DecodeJSON(t, MakeRequest(t, req, http.StatusCreated), &api.DeployKey{})
	assert.NotEmpty(t, created.Token)
	assert.True(t, created.ReadOnly)

	assert.Nil(t, created.ExpiresAt)

	// a token is listed and deleted like a deploy key, but it is never readable again
	resp := MakeRequest(t, NewRequest(t, "GET", keysURL).AddTokenAuth(token), http.StatusOK)
	listed := DecodeJSON(t, resp, []api.DeployKey{})
	assert.Len(t, listed, 1)
	assert.NotContains(t, resp.Body.String(), created.Token)
	assert.Equal(t, created.Fingerprint, listed[0].Fingerprint)
	assert.Contains(t, created.Fingerprint, "********")

	MakeRequest(t, NewRequest(t, "DELETE", fmt.Sprintf("%s/%d", keysURL, created.ID)).AddTokenAuth(token), http.StatusNoContent)
	resp = MakeRequest(t, NewRequest(t, "GET", keysURL).AddTokenAuth(token), http.StatusOK)
	assert.Empty(t, DecodeJSON(t, resp, []api.DeployKey{}))
}

func TestCreateExpiringDeployKey(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	token := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteUser)
	create := func(path string, option any, status int) *httptest.ResponseRecorder {
		return MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/keys"+path, option).AddTokenAuth(token), status)
	}
	const sshKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICV0MGX/W9IvLA4FXpIuUcdDcbj5KX4syHgsTy7soVgf"
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)

	create("", api.CreateKeyOption{Title: "ssh", Key: sshKey, ExpiresAt: &past}, http.StatusUnprocessableEntity)
	create("/tokens", api.CreateDeployKeyTokenOption{Title: "token", ExpiresAt: &past}, http.StatusUnprocessableEntity)
	MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/user/keys", api.CreateKeyOption{Title: "user", Key: sshKey, ExpiresAt: &future}).AddTokenAuth(token), http.StatusUnprocessableEntity)
	for _, resp := range []*httptest.ResponseRecorder{
		create("", api.CreateKeyOption{Title: "ssh", Key: sshKey, ExpiresAt: &future}, http.StatusCreated),
		create("/tokens", api.CreateDeployKeyTokenOption{Title: "token", ExpiresAt: &future}, http.StatusCreated),
	} {
		assert.Equal(t, future.Unix(), DecodeJSON(t, resp, &api.DeployKey{}).ExpiresAt.Unix())
	}
}
