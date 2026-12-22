// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/timeutil"
	"gitea.dev/tests"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFindRunnersSortByStatus verifies that sorting by status ranks runners by
// their computed status (active, then idle, then offline) instead of interleaving
// idle runners with active ones by raw last_online, and that a disabled runner
// sinks to the bottom of its status group rather than mixing with enabled runners.
//
// It lives in tests/integration rather than a unit test because the status rank is
// a database-evaluated CASE expression; unit tests only run against SQLite, so the
// expression must be exercised against MySQL/PostgreSQL/MSSQL in CI to catch dialect
// differences.
func TestFindRunnersSortByStatus(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	ctx := t.Context()

	const ownerID = 1001
	now := time.Now()
	// An idle runner that went online most recently would sort before an active
	// runner when ordering by last_online alone; the status rank must override that.
	insert := func(name string, lastOnline, lastActive time.Time, disabled bool) {
		require.NoError(t, db.Insert(ctx, &actions_model.ActionRunner{
			Name:       name,
			UUID:       "STATUS-SORT-" + name,
			TokenHash:  "status-sort-token-" + name,
			OwnerID:    ownerID,
			LastOnline: timeutil.TimeStamp(lastOnline.Unix()),
			LastActive: timeutil.TimeStamp(lastActive.Unix()),
			IsDisabled: disabled,
		}))
	}
	// Each disabled runner has the most recent last_online within its status group,
	// so it would sort first in that group if the disabled flag were ignored; the
	// last_active value keeps it in the intended group (offline<idle<active).
	insert("active", now.Add(-8*time.Second), now.Add(-5*time.Second), false)
	insert("active-disabled", now, now.Add(-2*time.Second), true)
	insert("idle", now.Add(-30*time.Second), now.Add(-20*time.Second), false)
	insert("idle-disabled", now, now.Add(-20*time.Second), true)
	insert("offline", now.Add(-3*time.Minute), now.Add(-3*time.Minute), false)
	insert("offline-disabled", now.Add(-90*time.Second), now.Add(-90*time.Second), true)

	names := func(runners []*actions_model.ActionRunner) []string {
		out := make([]string, len(runners))
		for i, r := range runners {
			out[i] = r.Name
		}
		return out
	}

	// Active group first, then idle, then offline; within each group enabled before disabled.
	runners, err := db.Find[actions_model.ActionRunner](ctx, actions_model.FindRunnerOptions{OwnerID: ownerID, Sort: "online"})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"active", "active-disabled",
		"idle", "idle-disabled",
		"offline", "offline-disabled",
	}, names(runners))

	// The descending status sort reverses the group order but still keeps disabled
	// runners at the bottom of their group.
	runners, err = db.Find[actions_model.ActionRunner](ctx, actions_model.FindRunnerOptions{OwnerID: ownerID, Sort: "offline"})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"offline", "offline-disabled",
		"idle", "idle-disabled",
		"active", "active-disabled",
	}, names(runners))
}

// TestFindRunnersPaginationNoDuplicates verifies that the unique id tiebreaker in
// FindRunnerOptions.ToOrders keeps pagination deterministic when the primary sort
// key (last_online) is tied for every runner. It is an integration test so the
// ordering is validated against every supported database, not only SQLite.
func TestFindRunnersPaginationNoDuplicates(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	ctx := t.Context()

	// Create several runners that all share the same last_online value so the
	// primary sort key (last_online) is tied for all of them.
	const ownerID = 1000
	const count = 6
	for i := range count {
		require.NoError(t, db.Insert(ctx, &actions_model.ActionRunner{
			Name:       "paginated-runner",
			UUID:       fmt.Sprintf("PAGINATE-TEST-0000-0000-00000000000%d", i),
			TokenHash:  fmt.Sprintf("paginate-test-token-hash-%d", i),
			OwnerID:    ownerID,
			RepoID:     0,
			LastOnline: 42,
		}))
	}

	// Page through the runners and ensure every id is returned exactly once.
	seen := make(map[int64]int)
	const pageSize = 2
	for page := 1; ; page++ {
		runners, err := db.Find[actions_model.ActionRunner](ctx, actions_model.FindRunnerOptions{
			ListOptions: db.ListOptions{Page: page, PageSize: pageSize},
			OwnerID:     ownerID,
		})
		require.NoError(t, err)
		if len(runners) == 0 {
			break
		}
		for _, r := range runners {
			seen[r.ID]++
		}
	}

	assert.Len(t, seen, count, "each runner should be returned exactly once across all pages")
	for id, n := range seen {
		assert.Equal(t, 1, n, "runner %d appeared on %d pages", id, n)
	}
}

// TestRunnerListPage renders the admin runner list, the sort and search SQL depends on the database
func TestRunnerListPage(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	ctx := t.Context()
	require.NoError(t, db.DeleteAllRecords("action_runner"))

	group := &actions_model.ActionRunnerGroup{Name: "gpu", LowerName: "gpu"}
	require.NoError(t, db.Insert(ctx, group))
	for i, r := range []*actions_model.ActionRunner{
		{Name: "Sort-global", Version: "v0.2.11", GroupID: group.ID, LastOnline: 30, Ephemeral: true},
		{Name: "Sort-repo", Version: "v0.2.9", RepoID: 1, LastOnline: 10},
		{Name: "Sort-org", Version: "v0.10.0", OwnerID: 3, LastOnline: 40},
		{Name: "Sort-user", Version: "dev", OwnerID: 2, LastOnline: 20},
		{Name: "orphan", OwnerID: 999999},
	} {
		r.UUID, r.TokenHash = fmt.Sprintf("list-page-%d", i), fmt.Sprintf("list-page-%d", i)
		require.NoError(t, actions_model.CreateRunner(ctx, r))
	}

	session := loginUser(t, "user1")
	const listURL = "/-/admin/actions/runners"
	names := func(query string) []string {
		resp := session.MakeRequest(t, NewRequest(t, "GET", listURL+query), http.StatusOK)
		return NewHTMLParser(t, resp.Body).Find("tbody tr td:nth-child(2) a").Map(func(_ int, s *goquery.Selection) string { return s.Text() })
	}

	filtered := func(query string) []string { return names("?sort=oldest&" + query) }
	assert.Equal(t, []string{"Sort-global"}, filtered("type=system-global"))
	assert.Equal(t, []string{"Sort-org"}, filtered("type=organization"))
	assert.Equal(t, []string{"Sort-user"}, filtered("type=individual"))
	assert.Equal(t, []string{"Sort-repo"}, filtered("type=repository"))
	assert.Equal(t, []string{"orphan"}, filtered("status=never_connected"))
	assert.Empty(t, filtered("disabled=true"))
	assert.Len(t, filtered("disabled=false&status=invalid"), 5)

	// every status filter must return exactly the runners displayed with that status
	now := timeutil.TimeStampNow()
	for name, ts := range map[string][2]timeutil.TimeStamp{
		"active": {now + 3600, now + 3600}, "idle": {now + 3600, 0}, "offline": {now - 3600, now - 3600}, "stale": {now - 8*24*3600, 0},
	} {
		r := &actions_model.ActionRunner{Name: "status-" + name, UUID: name, TokenHash: name, LastOnline: ts[0], LastActive: ts[1]}
		require.NoError(t, actions_model.CreateRunner(ctx, r))
		assert.Equal(t, name, r.StatusName())
		assert.Equal(t, []string{r.Name}, filtered("q=status-&status="+name))
		require.NoError(t, actions_model.DeleteRunner(ctx, r.ID))
	}

	assert.Len(t, names(""), 5, "a runner of a missing owner must not break the page")
	for sort, expected := range map[string][]string{
		"version_asc":      {"Sort-user", "Sort-repo", "Sort-global", "Sort-org"},
		"version_desc":     {"Sort-org", "Sort-global", "Sort-repo", "Sort-user"},
		"type_asc":         {"Sort-user", "Sort-org", "Sort-repo", "Sort-global"},
		"type_desc":        {"Sort-global", "Sort-repo", "Sort-org", "Sort-user"},
		"group_asc":        {"Sort-repo", "Sort-org", "Sort-user", "Sort-global"},
		"group_desc":       {"Sort-global", "Sort-repo", "Sort-org", "Sort-user"},
		"last_online_asc":  {"Sort-repo", "Sort-user", "Sort-global", "Sort-org"},
		"last_online_desc": {"Sort-org", "Sort-global", "Sort-user", "Sort-repo"},
	} {
		assert.Equal(t, expected, names("?q=sORT-&sort="+sort), sort)
	}

	runner := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunner{Name: "Sort-global"})
	resp := session.MakeRequest(t, NewRequestf(t, "GET", "%s/%d", listURL, runner.ID), http.StatusOK)
	info := NewHTMLParser(t, resp.Body).Find(".runner-basic-info").Text()
	assert.Contains(t, info, "v0.2.11")
	assert.Contains(t, info, "gpu")
	assert.Contains(t, info, "Ephemeral")
}
