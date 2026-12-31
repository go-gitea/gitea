// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"net/http"
	"testing"

	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	test_module "gitea.dev/modules/test"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSearchCandidatesBots(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test_module.MockVariableValue(&setting.UI.MembersPagingNum, 50)()

	require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 4, Type: user_model.UserTypeBot}, "type"))
	require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 5, Type: user_model.UserTypeBot, IsActive: false}, "type", "is_active"))

	for _, tc := range []struct {
		name, query  string
		want, absent []string
	}{
		{"default", "q=user4", nil, []string{"user4"}},
		{"bots", "q=user4&bots=true", []string{"user4"}, nil},
		{"individual", "q=user2&bots=true", []string{"user2"}, nil},
		{"inactive bot", "q=user5&bots=true", nil, []string{"user5"}},
		{"organization excluded", "q=limited_org36&bots=true", nil, []string{"limited_org36"}},
		{"organizations and bots", "q=limited_org36&bots=true&orgs=true", []string{"limited_org36"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, resp := contexttest.MockContext(t, "/user/search_candidates?"+tc.query)
			contexttest.LoadUser(t, ctx, 2)
			SearchCandidates(ctx)
			require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
			var body struct {
				Data []struct {
					Login string `json:"login"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
			var logins []string
			for _, u := range body.Data {
				logins = append(logins, u.Login)
			}
			for _, w := range tc.want {
				assert.Contains(t, logins, w)
			}
			for _, a := range tc.absent {
				assert.NotContains(t, logins, a)
			}
		})
	}
}
