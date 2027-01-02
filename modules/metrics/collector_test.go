// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package metrics

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m, &unittest.TestOptions{
		FixtureFiles: []string{
			"user.yml",
		},
	})
}

func gatherRunnerMetrics(t *testing.T) map[string]float64 {
	t.Helper()
	reg := prometheus.NewPedanticRegistry()
	require.NoError(t, reg.Register(NewCollector()))

	rec := httptest.NewRecorder()
	promhttp.HandlerFor(reg, promhttp.HandlerOpts{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	samples := make(map[string]float64)
	for line := range strings.SplitSeq(rec.Body.String(), "\n") {
		if !strings.HasPrefix(line, "gitea_actions_runner") {
			continue
		}
		key, rawVal, ok := strings.Cut(line, " ")
		require.True(t, ok, "malformed metric line: %q", line)
		var val float64
		_, err := fmt.Sscanf(rawVal, "%f", &val)
		require.NoError(t, err, "malformed metric value in %q", line)
		samples[key] = val
	}
	return samples
}

func TestCollectorActionsRunners(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	now := time.Now().Truncate(time.Second)
	recentOnline := timeutil.TimeStamp(now.Add(-5 * time.Second).Unix())
	recentActive := timeutil.TimeStamp(now.Add(-2 * time.Second).Unix())
	staleActive := timeutil.TimeStamp(now.Add(-30 * time.Second).Unix())
	staleOnline := timeutil.TimeStamp(now.Add(-5 * time.Minute).Unix())

	bot := &user_model.User{Name: "runner-bot", LowerName: "runner-bot", Email: "runner-bot@example.com", Type: user_model.UserTypeBot}
	require.NoError(t, db.Insert(ctx, bot))

	runners := []*actions_model.ActionRunner{
		{
			UUID:       "00000000-0000-0000-0000-000000000001",
			TokenHash:  "hash-1",
			Name:       "global-active",
			Version:    "0.2.11",
			LastOnline: recentOnline,
			LastActive: recentActive,
		},
		{
			UUID:       "00000000-0000-0000-0000-000000000002",
			TokenHash:  "hash-2",
			Name:       "org-idle",
			Version:    "0.2.10",
			OwnerID:    3, // org3 in user.yml
			LastOnline: recentOnline,
			LastActive: staleActive,
		},
		{
			UUID:       "00000000-0000-0000-0000-000000000003",
			TokenHash:  "hash-3",
			Name:       "user-offline-disabled",
			Version:    "0.2.9",
			OwnerID:    1, // user1 in user.yml
			IsDisabled: true,
			LastOnline: staleOnline,
		},
		{
			UUID:      "00000000-0000-0000-0000-000000000004",
			TokenHash: "hash-4",
			Name:      "repo-never-seen",
			Version:   "0.2.8",
			RepoID:    1,
		},
		{
			UUID:       "00000000-0000-0000-0000-000000000005",
			TokenHash:  "hash-5",
			Name:       "ephemeral-active",
			Version:    "0.2.11",
			Ephemeral:  true,
			LastOnline: recentOnline,
			LastActive: recentActive,
		},
		{
			UUID:       "00000000-0000-0000-0000-000000000006",
			TokenHash:  "hash-6",
			Name:       "deleted-runner",
			Version:    "0.2.7",
			LastOnline: recentOnline,
			LastActive: recentActive,
		},
		{
			UUID:       "00000000-0000-0000-0000-000000000007",
			TokenHash:  "hash-7",
			Name:       "bot-idle",
			Version:    "0.2.11",
			OwnerID:    bot.ID,
			LastOnline: recentOnline,
			LastActive: staleActive,
		},
	}
	for _, r := range runners {
		require.NoError(t, db.Insert(ctx, r))
	}
	require.NoError(t, actions_model.DeleteRunner(ctx, runners[5].ID))

	t.Run("actions disabled omits runner metrics", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Actions.Enabled, false)()
		defer test.MockVariableValue(&setting.Metrics.EnabledActionsRunners, true)()

		assert.Empty(t, gatherRunnerMetrics(t))
	})

	t.Run("default aggregate only", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Actions.Enabled, true)()
		defer test.MockVariableValue(&setting.Metrics.EnabledActionsRunners, false)()

		want := map[string]float64{
			`gitea_actions_runners{disabled="false",status="active"}`:  2,
			`gitea_actions_runners{disabled="false",status="idle"}`:    2,
			`gitea_actions_runners{disabled="false",status="offline"}`: 1,
			`gitea_actions_runners{disabled="true",status="active"}`:   0,
			`gitea_actions_runners{disabled="true",status="idle"}`:     0,
			`gitea_actions_runners{disabled="true",status="offline"}`:  1,
		}
		assert.Equal(t, want, gatherRunnerMetrics(t))
	})

	t.Run("per-runner metrics exclude ephemeral and deleted", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Actions.Enabled, true)()
		defer test.MockVariableValue(&setting.Metrics.EnabledActionsRunners, true)()
		defer test.MockVariableValue(&db.DefaultMaxInSize, 1)() // owners must be loaded in chunks

		want := map[string]float64{
			`gitea_actions_runners{disabled="false",status="active"}`:  2,
			`gitea_actions_runners{disabled="false",status="idle"}`:    2,
			`gitea_actions_runners{disabled="false",status="offline"}`: 1,
			`gitea_actions_runners{disabled="true",status="active"}`:   0,
			`gitea_actions_runners{disabled="true",status="idle"}`:     0,
			`gitea_actions_runners{disabled="true",status="offline"}`:  1,

			fmt.Sprintf(`gitea_actions_runner_info{id="%d",name="global-active",scope="global",version="0.2.11"}`, runners[0].ID):      1,
			fmt.Sprintf(`gitea_actions_runner_info{id="%d",name="org-idle",scope="org",version="0.2.10"}`, runners[1].ID):              1,
			fmt.Sprintf(`gitea_actions_runner_info{id="%d",name="user-offline-disabled",scope="user",version="0.2.9"}`, runners[2].ID): 1,
			fmt.Sprintf(`gitea_actions_runner_info{id="%d",name="repo-never-seen",scope="repo",version="0.2.8"}`, runners[3].ID):       1,
			fmt.Sprintf(`gitea_actions_runner_info{id="%d",name="bot-idle",scope="user",version="0.2.11"}`, runners[6].ID):             1,

			fmt.Sprintf(`gitea_actions_runner_online{id="%d"}`, runners[0].ID): 1,
			fmt.Sprintf(`gitea_actions_runner_online{id="%d"}`, runners[1].ID): 1,
			fmt.Sprintf(`gitea_actions_runner_online{id="%d"}`, runners[2].ID): 0,
			fmt.Sprintf(`gitea_actions_runner_online{id="%d"}`, runners[3].ID): 0,
			fmt.Sprintf(`gitea_actions_runner_online{id="%d"}`, runners[6].ID): 1,

			fmt.Sprintf(`gitea_actions_runner_busy{id="%d"}`, runners[0].ID): 1,
			fmt.Sprintf(`gitea_actions_runner_busy{id="%d"}`, runners[1].ID): 0,
			fmt.Sprintf(`gitea_actions_runner_busy{id="%d"}`, runners[2].ID): 0,
			fmt.Sprintf(`gitea_actions_runner_busy{id="%d"}`, runners[3].ID): 0,
			fmt.Sprintf(`gitea_actions_runner_busy{id="%d"}`, runners[6].ID): 0,

			fmt.Sprintf(`gitea_actions_runner_disabled{id="%d"}`, runners[0].ID): 0,
			fmt.Sprintf(`gitea_actions_runner_disabled{id="%d"}`, runners[1].ID): 0,
			fmt.Sprintf(`gitea_actions_runner_disabled{id="%d"}`, runners[2].ID): 1,
			fmt.Sprintf(`gitea_actions_runner_disabled{id="%d"}`, runners[3].ID): 0,
			fmt.Sprintf(`gitea_actions_runner_disabled{id="%d"}`, runners[6].ID): 0,

			fmt.Sprintf(`gitea_actions_runner_last_online_timestamp_seconds{id="%d"}`, runners[0].ID): float64(recentOnline),
			fmt.Sprintf(`gitea_actions_runner_last_online_timestamp_seconds{id="%d"}`, runners[1].ID): float64(recentOnline),
			fmt.Sprintf(`gitea_actions_runner_last_online_timestamp_seconds{id="%d"}`, runners[2].ID): float64(staleOnline),
			fmt.Sprintf(`gitea_actions_runner_last_online_timestamp_seconds{id="%d"}`, runners[6].ID): float64(recentOnline),
		}
		assert.Equal(t, want, gatherRunnerMetrics(t))
	})
}
