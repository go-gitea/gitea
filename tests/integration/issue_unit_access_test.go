// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIssueListsUnitAccess(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	issueIDs := func(resp *httptest.ResponseRecorder) (ids []int64) {
		for _, issue := range DecodeJSON(t, resp, []*api.Issue{}) {
			ids = append(ids, issue.ID)
		}
		return ids
	}

	t.Run("team with one unit of a private repository", func(t *testing.T) {
		// org3/repo3 contains issue 6 and pull request 12
		session := loginUser(t, "user4")
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadIssue)
		require.NoError(t, db.Insert(t.Context(), &issues_model.Milestone{RepoID: 3, Name: "repo3-milestone"}))
		_, err := db.Exec(t.Context(), "UPDATE repository SET num_milestones = 1 WHERE id = 3")
		require.NoError(t, err)
		_, err = db.Exec(t.Context(), "UPDATE team SET authorize = 0 WHERE id = 2")
		require.NoError(t, err)

		for _, unitType := range []unit.Type{unit.TypeIssues, unit.TypePullRequests, unit.TypeCode} {
			_, err := db.Exec(t.Context(), "UPDATE team_unit SET access_mode = CASE WHEN type = ? THEN 1 ELSE 0 END WHERE team_id = 2", unitType)
			require.NoError(t, err)
			canReadIssues, canReadPulls := unitType == unit.TypeIssues, unitType == unit.TypePullRequests

			for _, query := range []string{"", "&owner=org3", "&type=issues", "&type=pulls"} {
				req := NewRequest(t, "GET", "/api/v1/repos/issues/search?limit=50"+query).AddTokenAuth(token)
				apiIDs := issueIDs(MakeRequest(t, req, http.StatusOK))
				webIDs := issueIDs(session.MakeRequest(t, NewRequest(t, "GET", "/issues/search?limit=50"+query), http.StatusOK))
				assert.Equal(t, apiIDs, webIDs)
				assert.Equal(t, canReadIssues && query != "&type=pulls", slices.Contains(apiIDs, 6), "unit %v, query %q", unitType, query)
				assert.Equal(t, canReadPulls && query != "&type=issues", slices.Contains(apiIDs, 12), "unit %v, query %q", unitType, query)
			}

			for path, visible := range map[string]bool{"issues": canReadIssues, "pulls": canReadPulls, "milestones": canReadIssues || canReadPulls} {
				resp := session.MakeRequest(t, NewRequest(t, "GET", "/org/org3/"+path), http.StatusOK)
				title := map[string]string{"issues": "issue6", "pulls": "pull6", "milestones": "repo3-milestone"}[path]
				if visible {
					assert.Contains(t, resp.Body.String(), title, "unit %v, page %s", unitType, path)
				} else {
					assert.NotContains(t, resp.Body.String(), title, "unit %v, page %s", unitType, path)
				}
			}
		}
	})

	t.Run("disabled unit of a public repository", func(t *testing.T) {
		_, err := db.GetEngine(t.Context()).Where("repo_id = 1").Delete(&repo_model.RepoUnit{Type: unit.TypeIssues})
		require.NoError(t, err)
		for _, query := range []string{"", "&type=issues", "&owner=user2"} {
			ids := issueIDs(MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/issues/search?limit=50"+query), http.StatusOK))
			assert.NotContains(t, ids, int64(1), "query %q", query)
			assert.Equal(t, query != "&type=issues", slices.Contains(ids, 2), "query %q", query)
		}
	})
}
