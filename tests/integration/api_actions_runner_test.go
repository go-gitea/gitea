// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"testing"

	runnerv1 "gitea.dev/actionslib/runner/v1"
	actions_model "gitea.dev/models/actions"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/routers/api/actions/runner"
	repo_service "gitea.dev/services/repository"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIActionsRunner(t *testing.T) {
	t.Run("AdminRunner", testActionsRunnerAdmin)
	t.Run("UserRunner", testActionsRunnerUser)
	t.Run("OwnerRunner", testActionsRunnerOwner)
	t.Run("RepoRunner", testActionsRunnerRepo)
	t.Run("RunnerGroups", testActionsRunnerGroups)
	t.Run("AvailableAndReadOnlyAccess", testActionsRunnerAvailableAndReadOnly)
}

func testActionsRunnerGroups(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	const orgGroupsURL, adminGroupsURL = "/api/v1/orgs/org3/actions/runner-groups", "/api/v1/admin/actions/runner-groups"
	token := getUserToken(t, "user2", auth_model.AccessTokenScopeReadOrganization)
	adminToken := getUserToken(t, "user1", auth_model.AccessTokenScopeReadAdmin)
	groupRunners := func(groupsURL, token string, groupID int64) map[int64]int64 {
		req := NewRequestf(t, "GET", "%s/%d/runners", groupsURL, groupID).AddTokenAuth(token)
		runners := map[int64]int64{}
		for _, runner := range DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.ActionRunnersResponse{}).Entries {
			runners[runner.ID] = runner.RunnerGroupID
		}
		return runners
	}
	assert.Equal(t, map[int64]int64{34347: 0, 34349: 0, 34350: 0}, groupRunners(orgGroupsURL, token, 0))
	assert.Equal(t, map[int64]int64{34349: 0}, groupRunners(adminGroupsURL, adminToken, 0))

	global, err := actions_model.CreateRunnerGroup(t.Context(), 0, "global-gpu")
	require.NoError(t, err)
	require.NoError(t, actions_model.UpdateRunnerGroup(t.Context(), global, false, []int64{3}, []int64{34349}, nil))
	unused, err := actions_model.CreateRunnerGroup(t.Context(), 0, "unused")
	require.NoError(t, err)
	orgGroup, err := actions_model.CreateRunnerGroup(t.Context(), 3, "org-gpu")
	require.NoError(t, err)
	assert.Equal(t, map[int64]int64{34349: global.ID}, groupRunners(orgGroupsURL, token, global.ID))

	listGroups := func(url, token string, total int64) map[string]bool {
		resp := MakeRequest(t, NewRequest(t, "GET", url).AddTokenAuth(token), http.StatusOK)
		res := DecodeJSON(t, resp, &api.ActionRunnerGroupsResponse{})
		assert.Equal(t, total, res.TotalCount)
		assert.Equal(t, strconv.FormatInt(total, 10), resp.Header().Get("X-Total-Count"))
		inherited := map[string]bool{}
		for _, group := range res.Entries {
			inherited[group.Name] = group.Inherited
		}
		return inherited
	}
	assert.Equal(t, map[string]bool{"Default": false, "global-gpu": true, "org-gpu": false}, listGroups(orgGroupsURL, token, 3))
	assert.Equal(t, map[string]bool{"global-gpu": true}, listGroups(orgGroupsURL+"?page=2&limit=1", token, 3))
	assert.Equal(t, map[string]bool{"Default": false, "global-gpu": true}, listGroups(orgGroupsURL+"?visible_to_repository=repo3", token, 2))
	assert.Equal(t, map[string]bool{"Default": false, "global-gpu": false, "unused": false}, listGroups(adminGroupsURL, adminToken, 3))

	req := NewRequestf(t, "GET", "%s/%d", orgGroupsURL, global.ID).AddTokenAuth(token)
	assert.Equal(t, &api.ActionRunnerGroup{
		ID: global.ID, Name: "global-gpu", Visibility: "selected", Inherited: true, AllowsPublicRepositories: true,
		RunnersURL: fmt.Sprintf("%s%s/%d/runners", setting.AppURL, orgGroupsURL[1:], global.ID),
	}, DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.ActionRunnerGroup{}))
	MakeRequest(t, NewRequestf(t, "GET", "%s/%d", orgGroupsURL, unused.ID).AddTokenAuth(token), http.StatusNotFound)
	MakeRequest(t, NewRequest(t, "GET", orgGroupsURL+"/global-gpu").AddTokenAuth(token), http.StatusNotFound)

	writeToken := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteOrganization)
	registrationToken := func(url, token string) string {
		resp := MakeRequest(t, NewRequest(t, "POST", url).AddTokenAuth(token), http.StatusOK)
		return DecodeJSON(t, resp, &struct {
			Token string `json:"token"`
		}{}).Token
	}
	registered, err := (&runner.Service{}).Register(t.Context(), &runnerv1.RegisterRequest{
		Name:  "org-gpu-runner",
		Token: registrationToken(fmt.Sprintf("%s/%d/registration-token", orgGroupsURL, orgGroup.ID), writeToken),
	})
	require.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunner{ID: registered.Runner.Id, OwnerID: 3, GroupID: orgGroup.ID})
	assert.Equal(t, registrationToken("/api/v1/orgs/org3/actions/runners/registration-token", writeToken), registrationToken(orgGroupsURL+"/0/registration-token", writeToken))
	MakeRequest(t, NewRequestf(t, "POST", "%s/%d/registration-token", orgGroupsURL, global.ID).AddTokenAuth(writeToken), http.StatusNotFound)
	MakeRequest(t, NewRequest(t, "POST", orgGroupsURL+"/org-gpu/registration-token").AddTokenAuth(writeToken), http.StatusNotFound) // not the regular token of ID 0
	adminWriteToken := getUserToken(t, "user1", auth_model.AccessTokenScopeWriteAdmin)
	assert.NotEmpty(t, registrationToken(fmt.Sprintf("%s/%d/registration-token", adminGroupsURL, global.ID), adminWriteToken))

	for _, opts := range []api.CreateActionRunnerGroupOption{{Name: "bad", Runners: []int64{34349}}, {Name: "bad", Runners: []int64{999999}}} {
		MakeRequest(t, NewRequestWithJSON(t, "POST", orgGroupsURL, opts).AddTokenAuth(writeToken), http.StatusNotFound)
	}
	foreignRepo := api.CreateActionRunnerGroupOption{Name: "bad", SelectedRepositoryIDs: []int64{1}}
	MakeRequest(t, NewRequestWithJSON(t, "POST", orgGroupsURL, foreignRepo).AddTokenAuth(writeToken), http.StatusForbidden)
	unittest.AssertNotExistsBean(t, &actions_model.ActionRunnerGroup{Name: "bad"})
	orgRepoURL := fmt.Sprintf("%s/%d/repositories/", orgGroupsURL, orgGroup.ID)
	MakeRequest(t, NewRequest(t, "PUT", orgRepoURL+"1").AddTokenAuth(writeToken), http.StatusForbidden)
	MakeRequest(t, NewRequest(t, "PUT", orgRepoURL+"3").AddTokenAuth(getUserToken(t, "user4", auth_model.AccessTokenScopeWriteOrganization)), http.StatusForbidden)
	MakeRequest(t, NewRequest(t, "GET", orgGroupsURL+"/0/repositories").AddTokenAuth(writeToken), http.StatusNotFound)
	MakeRequest(t, NewRequestf(t, "DELETE", "%s/%d", orgGroupsURL, global.ID).AddTokenAuth(writeToken), http.StatusNotFound)
	MakeRequest(t, NewRequestf(t, "DELETE", "%s/%d", adminGroupsURL, orgGroup.ID).AddTokenAuth(adminWriteToken), http.StatusNotFound)

	for _, scope := range []struct {
		groupsURL, token string
		runnerID         int64
	}{
		{orgGroupsURL, writeToken, 34347},
		{adminGroupsURL, adminWriteToken, 34349},
	} {
		req := NewRequestWithJSON(t, "POST", scope.groupsURL, api.CreateActionRunnerGroupOption{
			Name: "api", SelectedRepositoryIDs: []int64{3}, Runners: []int64{scope.runnerID},
		}).AddTokenAuth(scope.token)
		group := DecodeJSON(t, MakeRequest(t, req, http.StatusCreated), &api.ActionRunnerGroup{})
		assert.Equal(t, api.RunnerGroupVisibilitySelected, group.Visibility)
		groupURL := fmt.Sprintf("%s/%d", scope.groupsURL, group.ID)

		runnerURL := fmt.Sprintf("%s/runners/%d", groupURL, scope.runnerID)
		MakeRequest(t, NewRequest(t, "DELETE", runnerURL).AddTokenAuth(scope.token), http.StatusNoContent)
		MakeRequest(t, NewRequest(t, "DELETE", runnerURL).AddTokenAuth(scope.token), http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "PUT", runnerURL).AddTokenAuth(scope.token), http.StatusNoContent)
		assert.Equal(t, map[int64]int64{scope.runnerID: group.ID}, groupRunners(scope.groupsURL, scope.token, group.ID))

		reposURL := groupURL + "/repositories"
		groupRepos := func(query string) (ids []int64) {
			res := DecodeJSON(t, MakeRequest(t, NewRequest(t, "GET", reposURL+query).AddTokenAuth(scope.token), http.StatusOK), &api.ActionRunnerGroupRepositoriesResponse{})
			assert.EqualValues(t, 2, res.TotalCount)
			for _, repo := range res.Entries {
				ids = append(ids, repo.ID)
			}
			return ids
		}
		MakeRequest(t, NewRequest(t, "PUT", reposURL+"/5").AddTokenAuth(scope.token), http.StatusNoContent)
		assert.Equal(t, []int64{5}, groupRepos("?page=2&limit=1"))
		MakeRequest(t, NewRequestWithJSON(t, "PUT", reposURL, api.SetActionRunnerGroupRepositoriesOption{SelectedRepositoryIDs: []int64{3, 32}}).AddTokenAuth(scope.token), http.StatusNoContent)
		assert.ElementsMatch(t, []int64{3, 32}, groupRepos(""))
		MakeRequest(t, NewRequest(t, "DELETE", reposURL+"/32").AddTokenAuth(scope.token), http.StatusNoContent)

		MakeRequest(t, NewRequestWithJSON(t, "PATCH", groupURL, api.EditActionRunnerGroupOption{Visibility: api.RunnerGroupVisibilitySelected}).AddTokenAuth(scope.token), http.StatusOK)
		unittest.AssertCount(t, &actions_model.ActionRunnerAccess{GroupID: group.ID}, 1)
		req = NewRequestWithJSON(t, "PATCH", groupURL, api.EditActionRunnerGroupOption{Visibility: api.RunnerGroupVisibilityAll}).AddTokenAuth(scope.token)
		assert.Equal(t, api.RunnerGroupVisibilityAll, DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.ActionRunnerGroup{}).Visibility)
		unittest.AssertNotExistsBean(t, &actions_model.ActionRunnerAccess{GroupID: group.ID})

		MakeRequest(t, NewRequest(t, "DELETE", groupURL).AddTokenAuth(scope.token), http.StatusBadRequest)
		MakeRequest(t, NewRequestWithJSON(t, "PUT", groupURL+"/runners", api.SetActionRunnerGroupRunnersOption{Runners: []int64{}}).AddTokenAuth(scope.token), http.StatusNoContent)
		MakeRequest(t, NewRequest(t, "DELETE", groupURL).AddTokenAuth(scope.token), http.StatusNoContent)
		MakeRequest(t, NewRequest(t, "GET", groupURL).AddTokenAuth(scope.token), http.StatusNotFound)
	}
}

func loginRepoAdmin(t *testing.T, repo *repo_model.Repository) *TestSession {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	require.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), repo, user, perm.AccessModeAdmin))
	return loginUser(t, user.Name)
}

func newRunnerUpdateRequest(t *testing.T, url string, disabled bool) *RequestWrapper {
	return NewRequestWithJSON(t, http.MethodPatch, url, api.EditActionRunnerOption{
		Disabled: &disabled,
	})
}

func testActionsRunnerAdmin(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	adminUsername := "user1"
	token := getUserToken(t, adminUsername, auth_model.AccessTokenScopeWriteAdmin)
	req := NewRequest(t, "POST", "/api/v1/admin/actions/runners/registration-token").AddTokenAuth(token)
	tokenResp := MakeRequest(t, req, http.StatusOK)
	registrationToken := DecodeJSON(t, tokenResp, &struct {
		Token string `json:"token"`
	}{})
	assert.NotEmpty(t, registrationToken.Token)

	req = NewRequest(t, "GET", "/api/v1/admin/actions/runners").AddTokenAuth(token)
	runnerListResp := MakeRequest(t, req, http.StatusOK)
	runnerList := DecodeJSON(t, runnerListResp, &api.ActionRunnersResponse{})

	idx := slices.IndexFunc(runnerList.Entries, func(e *api.ActionRunner) bool { return e.ID == 34349 })
	require.NotEqual(t, -1, idx)
	expectedRunner := runnerList.Entries[idx]
	assert.Equal(t, "runner_to_be_deleted", expectedRunner.Name)
	assert.False(t, expectedRunner.Disabled)
	assert.False(t, expectedRunner.Ephemeral)
	assert.Len(t, expectedRunner.Labels, 2)
	assert.Equal(t, "runner_to_be_deleted", expectedRunner.Labels[0].Name)
	assert.Equal(t, "linux", expectedRunner.Labels[1].Name)

	req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/admin/actions/runners/%d", expectedRunner.ID), true).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusOK)
	req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/admin/actions/runners/%d", expectedRunner.ID), true).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusOK)
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/admin/actions/runners/%d", expectedRunner.ID)).AddTokenAuth(token)
	runnerResp := MakeRequest(t, req, http.StatusOK)
	disabledRunner := DecodeJSON(t, runnerResp, &api.ActionRunner{})
	assert.True(t, disabledRunner.Disabled)

	req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/admin/actions/runners/%d", expectedRunner.ID), false).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusOK)
	req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/admin/actions/runners/%d", expectedRunner.ID), false).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusOK)

	// Verify all returned runners can be requested and deleted
	for _, runnerEntry := range runnerList.Entries {
		// Verify get the runner by id
		req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/admin/actions/runners/%d", runnerEntry.ID)).AddTokenAuth(token)
		runnerResp = MakeRequest(t, req, http.StatusOK)

		runner := DecodeJSON(t, runnerResp, &api.ActionRunner{})

		assert.Equal(t, runnerEntry.Name, runner.Name)
		assert.Equal(t, runnerEntry.ID, runner.ID)
		assert.Equal(t, runnerEntry.Disabled, runner.Disabled)
		assert.Equal(t, runnerEntry.Ephemeral, runner.Ephemeral)
		assert.ElementsMatch(t, runnerEntry.Labels, runner.Labels)

		req = NewRequest(t, "DELETE", fmt.Sprintf("/api/v1/admin/actions/runners/%d", runnerEntry.ID)).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)

		// Verify runner deletion
		req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/admin/actions/runners/%d", runnerEntry.ID)).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNotFound)
	}
}

func testActionsRunnerUser(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	userUsername := "user1"
	token := getUserToken(t, userUsername, auth_model.AccessTokenScopeWriteUser)
	req := NewRequest(t, "POST", "/api/v1/user/actions/runners/registration-token").AddTokenAuth(token)
	tokenResp := MakeRequest(t, req, http.StatusOK)
	registrationToken := DecodeJSON(t, tokenResp, &struct {
		Token string `json:"token"`
	}{})
	assert.NotEmpty(t, registrationToken.Token)

	req = NewRequest(t, "GET", "/api/v1/user/actions/runners").AddTokenAuth(token)
	runnerListResp := MakeRequest(t, req, http.StatusOK)
	runnerList := DecodeJSON(t, runnerListResp, &api.ActionRunnersResponse{})

	assert.Len(t, runnerList.Entries, 1)
	assert.Equal(t, "runner_to_be_deleted-user", runnerList.Entries[0].Name)
	assert.Equal(t, int64(34346), runnerList.Entries[0].ID)
	assert.False(t, runnerList.Entries[0].Disabled)
	assert.False(t, runnerList.Entries[0].Ephemeral)
	assert.Len(t, runnerList.Entries[0].Labels, 2)
	assert.Equal(t, "runner_to_be_deleted", runnerList.Entries[0].Labels[0].Name)
	assert.Equal(t, "linux", runnerList.Entries[0].Labels[1].Name)

	// Verify get the runner by id
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/user/actions/runners/%d", runnerList.Entries[0].ID)).AddTokenAuth(token)
	runnerResp := MakeRequest(t, req, http.StatusOK)

	runner := DecodeJSON(t, runnerResp, &api.ActionRunner{})

	assert.Equal(t, "runner_to_be_deleted-user", runner.Name)
	assert.Equal(t, int64(34346), runner.ID)
	assert.False(t, runner.Disabled)
	assert.False(t, runner.Ephemeral)
	assert.Len(t, runner.Labels, 2)
	assert.Equal(t, "runner_to_be_deleted", runner.Labels[0].Name)
	assert.Equal(t, "linux", runner.Labels[1].Name)

	req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/user/actions/runners/%d", runnerList.Entries[0].ID), true).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusOK)
	req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/user/actions/runners/%d", runnerList.Entries[0].ID), true).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusOK)
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/user/actions/runners/%d", runnerList.Entries[0].ID)).AddTokenAuth(token)
	runnerResp = MakeRequest(t, req, http.StatusOK)
	runner = DecodeJSON(t, runnerResp, &api.ActionRunner{})
	assert.True(t, runner.Disabled)

	req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/user/actions/runners/%d", runnerList.Entries[0].ID), false).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusOK)
	req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/user/actions/runners/%d", runnerList.Entries[0].ID), false).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusOK)

	// Verify delete the runner by id
	req = NewRequest(t, "DELETE", fmt.Sprintf("/api/v1/user/actions/runners/%d", runnerList.Entries[0].ID)).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusNoContent)

	// Verify runner deletion
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/user/actions/runners/%d", runnerList.Entries[0].ID)).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusNotFound)
}

func testActionsRunnerOwner(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("GetRunner", func(t *testing.T) {
		userUsername := "user2"
		token := getUserToken(t, userUsername, auth_model.AccessTokenScopeReadOrganization)
		// Verify get the runner by id with read scope
		req := NewRequest(t, "GET", fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", 34347)).AddTokenAuth(token)
		runnerResp := MakeRequest(t, req, http.StatusOK)

		runner := DecodeJSON(t, runnerResp, &api.ActionRunner{})

		assert.Equal(t, "runner_to_be_deleted-org", runner.Name)
		assert.Equal(t, int64(34347), runner.ID)
		assert.False(t, runner.Disabled)
		assert.False(t, runner.Ephemeral)
		assert.Len(t, runner.Labels, 2)
		assert.Equal(t, "runner_to_be_deleted", runner.Labels[0].Name)
		assert.Equal(t, "linux", runner.Labels[1].Name)
	})

	t.Run("Access", func(t *testing.T) {
		userUsername := "user2"
		token := getUserToken(t, userUsername, auth_model.AccessTokenScopeWriteOrganization)
		req := NewRequest(t, "POST", "/api/v1/orgs/org3/actions/runners/registration-token").AddTokenAuth(token)
		tokenResp := MakeRequest(t, req, http.StatusOK)
		registrationToken := DecodeJSON(t, tokenResp, &struct {
			Token string `json:"token"`
		}{})
		assert.NotEmpty(t, registrationToken.Token)

		req = NewRequest(t, "GET", "/api/v1/orgs/org3/actions/runners").AddTokenAuth(token)
		runnerListResp := MakeRequest(t, req, http.StatusOK)
		runnerList := DecodeJSON(t, runnerListResp, &api.ActionRunnersResponse{})

		idx := slices.IndexFunc(runnerList.Entries, func(e *api.ActionRunner) bool { return e.ID == 34347 })
		require.NotEqual(t, -1, idx)
		expectedRunner := runnerList.Entries[idx]

		require.NotNil(t, expectedRunner)
		assert.Equal(t, "runner_to_be_deleted-org", expectedRunner.Name)
		assert.Equal(t, int64(34347), expectedRunner.ID)
		assert.False(t, expectedRunner.Disabled)
		assert.False(t, expectedRunner.Ephemeral)
		assert.Len(t, expectedRunner.Labels, 2)
		assert.Equal(t, "runner_to_be_deleted", expectedRunner.Labels[0].Name)
		assert.Equal(t, "linux", expectedRunner.Labels[1].Name)

		// Verify get the runner by id
		req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", expectedRunner.ID)).AddTokenAuth(token)
		runnerResp := MakeRequest(t, req, http.StatusOK)

		runner := DecodeJSON(t, runnerResp, &api.ActionRunner{})

		assert.Equal(t, "runner_to_be_deleted-org", runner.Name)
		assert.Equal(t, int64(34347), runner.ID)
		assert.False(t, runner.Disabled)
		assert.False(t, runner.Ephemeral)
		assert.Len(t, runner.Labels, 2)
		assert.Equal(t, "runner_to_be_deleted", runner.Labels[0].Name)
		assert.Equal(t, "linux", runner.Labels[1].Name)

		req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", expectedRunner.ID), true).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusOK)
		req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", expectedRunner.ID), true).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusOK)
		req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", expectedRunner.ID)).AddTokenAuth(token)
		runnerResp = MakeRequest(t, req, http.StatusOK)
		runner = DecodeJSON(t, runnerResp, &api.ActionRunner{})
		assert.True(t, runner.Disabled)

		req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", expectedRunner.ID), false).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusOK)
		req = newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", expectedRunner.ID), false).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusOK)

		// Verify delete the runner by id
		req = NewRequest(t, "DELETE", fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", expectedRunner.ID)).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)

		// Verify runner deletion
		req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", expectedRunner.ID)).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNotFound)
	})

	t.Run("DeleteReadScopeForbidden", func(t *testing.T) {
		userUsername := "user2"
		token := getUserToken(t, userUsername, auth_model.AccessTokenScopeReadOrganization)

		// Verify delete the runner by id is forbidden with read scope
		req := NewRequest(t, "DELETE", fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", 34347)).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("DisableReadScopeForbidden", func(t *testing.T) {
		userUsername := "user2"
		token := getUserToken(t, userUsername, auth_model.AccessTokenScopeReadOrganization)

		req := newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", 34347), true).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("UpdateReadScopeForbidden", func(t *testing.T) {
		userUsername := "user2"
		token := getUserToken(t, userUsername, auth_model.AccessTokenScopeReadOrganization)

		req := newRunnerUpdateRequest(t, fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", 34347), false).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("GetRepoScopeForbidden", func(t *testing.T) {
		userUsername := "user2"
		token := getUserToken(t, userUsername, auth_model.AccessTokenScopeReadRepository)
		// Verify get the runner by id with read scope
		req := NewRequest(t, "GET", fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", 34347)).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("GetAdminRunner", func(t *testing.T) {
		userUsername := "user2"
		token := getUserToken(t, userUsername, auth_model.AccessTokenScopeReadOrganization)
		// Verify get a runner by id of different entity is not found
		// runner.EditableInContext(ownerID, repoID) false
		req := NewRequest(t, "GET", fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", 34349)).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNotFound)
	})

	t.Run("DeleteAdminRunner", func(t *testing.T) {
		userUsername := "user2"
		token := getUserToken(t, userUsername, auth_model.AccessTokenScopeWriteOrganization)
		// Verify delete a runner by id of different entity is not found
		// runner.EditableInContext(ownerID, repoID) false
		req := NewRequest(t, "DELETE", fmt.Sprintf("/api/v1/orgs/org3/actions/runners/%d", 34349)).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNotFound)
	})
}

func testActionsRunnerRepo(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	session := loginRepoAdmin(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1}))
	readToken := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadRepository)
	writeToken := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	runnerURL := func(id int64) string { return fmt.Sprintf("/api/v1/repos/user2/repo1/actions/runners/%d", id) }

	t.Run("Forbidden", func(t *testing.T) {
		MakeRequest(t, NewRequest(t, "DELETE", runnerURL(34348)).AddTokenAuth(readToken), http.StatusForbidden)
		MakeRequest(t, newRunnerUpdateRequest(t, runnerURL(34348), true).AddTokenAuth(readToken), http.StatusForbidden)
		orgToken := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadOrganization)
		MakeRequest(t, NewRequest(t, "GET", runnerURL(34348)).AddTokenAuth(orgToken), http.StatusForbidden)
	})

	t.Run("NotFound", func(t *testing.T) {
		MakeRequest(t, NewRequest(t, "GET", runnerURL(34349)).AddTokenAuth(readToken), http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "DELETE", runnerURL(34349)).AddTokenAuth(writeToken), http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "DELETE", runnerURL(4384797347934)).AddTokenAuth(writeToken), http.StatusNotFound)
	})

	t.Run("Access", func(t *testing.T) {
		req := NewRequest(t, "POST", "/api/v1/repos/user2/repo1/actions/runners/registration-token").AddTokenAuth(writeToken)
		assert.NotEmpty(t, DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &struct {
			Token string `json:"token"`
		}{}).Token)

		req = NewRequest(t, "GET", "/api/v1/repos/user2/repo1/actions/runners").AddTokenAuth(readToken)
		runnerList := DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.ActionRunnersResponse{})
		require.Len(t, runnerList.Entries, 1)
		runner := runnerList.Entries[0]
		assert.Equal(t, "runner_to_be_deleted-repo1", runner.Name)
		assert.Equal(t, int64(34348), runner.ID)
		assert.False(t, runner.Disabled)
		assert.False(t, runner.Ephemeral)
		assert.Len(t, runner.Labels, 2)
		assert.Equal(t, "runner_to_be_deleted", runner.Labels[0].Name)
		assert.Equal(t, "linux", runner.Labels[1].Name)

		req = NewRequest(t, "GET", runnerURL(runner.ID)).AddTokenAuth(readToken)
		assert.Equal(t, runner, DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.ActionRunner{}))

		req = newRunnerUpdateRequest(t, runnerURL(runner.ID), true).AddTokenAuth(writeToken)
		assert.True(t, DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.ActionRunner{}).Disabled)

		MakeRequest(t, NewRequest(t, "DELETE", runnerURL(runner.ID)).AddTokenAuth(writeToken), http.StatusNoContent)
		MakeRequest(t, NewRequest(t, "GET", runnerURL(runner.ID)).AddTokenAuth(readToken), http.StatusNotFound)
	})
}

func runnerIDs(resp *api.ActionRunnersResponse) []int64 {
	ids := make([]int64, len(resp.Entries))
	for i, r := range resp.Entries {
		ids[i] = r.ID
	}
	return ids
}

func testActionsRunnerAvailableAndReadOnly(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("UserAvailableIncludesGlobal", func(t *testing.T) {
		token := getUserToken(t, "user1", auth_model.AccessTokenScopeReadUser)

		resp := MakeRequest(t, NewRequest(t, "GET", "/api/v1/user/actions/runners").AddTokenAuth(token), http.StatusOK)
		owned := DecodeJSON(t, resp, &api.ActionRunnersResponse{})
		assert.ElementsMatch(t, []int64{34346}, runnerIDs(owned))

		resp = MakeRequest(t, NewRequest(t, "GET", "/api/v1/user/actions/runners?available=true").AddTokenAuth(token), http.StatusOK)
		avail := DecodeJSON(t, resp, &api.ActionRunnersResponse{})
		assert.ElementsMatch(t, []int64{34346, 34349}, runnerIDs(avail))
	})

	t.Run("OrgMemberReadOnlyAndAvailable", func(t *testing.T) {
		// user4 is a non-owner member of org3
		readToken := getUserToken(t, "user4", auth_model.AccessTokenScopeReadOrganization)
		writeToken := getUserToken(t, "user4", auth_model.AccessTokenScopeWriteOrganization)
		outsiderToken := getUserToken(t, "user5", auth_model.AccessTokenScopeReadOrganization)

		MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org3/actions/runners"), http.StatusUnauthorized)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org3/actions/runners?available=true").AddTokenAuth(outsiderToken), http.StatusForbidden)

		resp := MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org3/actions/runners").AddTokenAuth(readToken), http.StatusOK)
		owned := DecodeJSON(t, resp, &api.ActionRunnersResponse{})
		assert.ElementsMatch(t, []int64{34347, 34350}, runnerIDs(owned))

		resp = MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org3/actions/runners?available=true").AddTokenAuth(readToken), http.StatusOK)
		avail := DecodeJSON(t, resp, &api.ActionRunnersResponse{})
		assert.ElementsMatch(t, []int64{34347, 34350, 34349}, runnerIDs(avail))

		resp = MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org3/actions/runners/34347").AddTokenAuth(readToken), http.StatusOK)
		runner := DecodeJSON(t, resp, &api.ActionRunner{})
		assert.Equal(t, int64(34347), runner.ID)

		MakeRequest(t, NewRequest(t, "POST", "/api/v1/orgs/org3/actions/runners/registration-token").AddTokenAuth(writeToken), http.StatusForbidden)
		MakeRequest(t, newRunnerUpdateRequest(t, "/api/v1/orgs/org3/actions/runners/34347", true).AddTokenAuth(writeToken), http.StatusForbidden)
		MakeRequest(t, NewRequest(t, "DELETE", "/api/v1/orgs/org3/actions/runners/34347").AddTokenAuth(writeToken), http.StatusForbidden)
	})

	t.Run("RepoReaderReadOnlyAndAvailable", func(t *testing.T) {
		readToken := getUserToken(t, "user4", auth_model.AccessTokenScopeReadRepository)
		writeToken := getUserToken(t, "user4", auth_model.AccessTokenScopeWriteRepository)
		outsiderToken := getUserToken(t, "user5", auth_model.AccessTokenScopeReadRepository)

		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1/actions/runners"), http.StatusUnauthorized)

		resp := MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1/actions/runners").AddTokenAuth(readToken), http.StatusOK)
		owned := DecodeJSON(t, resp, &api.ActionRunnersResponse{})
		assert.ElementsMatch(t, []int64{34348}, runnerIDs(owned))

		resp = MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1/actions/runners?available=true").AddTokenAuth(readToken), http.StatusOK)
		avail := DecodeJSON(t, resp, &api.ActionRunnersResponse{})
		assert.ElementsMatch(t, []int64{34348, 34349}, runnerIDs(avail))

		resp = MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1/actions/runners/34348").AddTokenAuth(readToken), http.StatusOK)
		runner := DecodeJSON(t, resp, &api.ActionRunner{})
		assert.Equal(t, int64(34348), runner.ID)

		MakeRequest(t, NewRequest(t, "POST", "/api/v1/repos/user2/repo1/actions/runners/registration-token").AddTokenAuth(writeToken), http.StatusForbidden)
		MakeRequest(t, newRunnerUpdateRequest(t, "/api/v1/repos/user2/repo1/actions/runners/34348", true).AddTokenAuth(writeToken), http.StatusForbidden)
		MakeRequest(t, NewRequest(t, "DELETE", "/api/v1/repos/user2/repo1/actions/runners/34348").AddTokenAuth(writeToken), http.StatusForbidden)

		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo3/actions/runners?available=true").AddTokenAuth(outsiderToken), http.StatusNotFound)
		resp = MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo3/actions/runners?available=true").AddTokenAuth(readToken), http.StatusOK)
		orgRepoAvail := DecodeJSON(t, resp, &api.ActionRunnersResponse{})
		assert.ElementsMatch(t, []int64{34347, 34350, 34349}, runnerIDs(orgRepoAvail))
	})
}
