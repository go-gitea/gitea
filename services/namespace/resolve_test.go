// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package namespace

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/cache"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm/contexts"
)

type queryCounter struct{ n atomic.Int64 }

func (q *queryCounter) BeforeProcess(c *contexts.ContextHook) (context.Context, error) {
	q.n.Add(1)
	return c.Ctx, nil
}

func (q *queryCounter) AfterProcess(*contexts.ContextHook) error { return nil }

func TestResolvePath(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	require.NoError(t, cache.Init())
	ForgetOwner("org3")
	require.NoError(t, organization.NewGroupRedirect(t.Context(), 3, 0, "oldplat", 1))

	for _, tc := range []struct {
		path, rewritten string
		match           *Match
	}{
		{"/org3/repo3", "/org3/repo3", nil},
		{"/org3/repo3/src/branch/master", "/org3/repo3/src/branch/master", nil},
		{"/org3/-/projects", "/org3/-/projects", nil},
		{"/org3/nosuch/repo3", "/org3/nosuch/repo3", nil},
		{"/user2/repo1", "/user2/repo1", nil},
		{"/explore/repos", "/explore/repos", nil},
		{"/-/admin", "/-/admin", nil},
		{"/org3/platform/Backend/repo3/src/branch/master", "/org3/repo3/src/branch/master", &Match{Prefix: "/org3/platform/Backend/repo3", GroupID: 2}},
		{"/ORG3/PLATFORM/backend/repo3", "/ORG3/repo3", &Match{Prefix: "/ORG3/PLATFORM/backend/repo3", GroupID: 2}},
		{"/org3/plat%66orm/repo3.git/info/refs", "/org3/repo3.git/info/refs", &Match{Prefix: "/org3/plat%66orm/repo3.git", GroupID: 1}},
		{"/org3/platform/repo3.wiki", "/org3/repo3.wiki", &Match{Prefix: "/org3/platform/repo3.wiki", GroupID: 1}},
		{"/org3/oldplat/Backend/repo3", "/org3/repo3", &Match{Prefix: "/org3/oldplat/Backend/repo3", GroupID: 2, ViaRedirect: true}},
		{"/org3/platform", "/org3/-/group/1", &Match{Prefix: "/org3/platform", GroupID: 1, IsGroup: true}},
		{"/org3/platform/Backend/-/settings", "/org3/-/group/2/settings", &Match{Prefix: "/org3/platform/Backend", GroupID: 2, IsGroup: true}},
		{"/org3/secret/-", "/org3/-/group/3", &Match{Prefix: "/org3/secret", GroupID: 3, IsGroup: true, Private: true}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rewritten, match, err := ResolvePath(t.Context(), tc.path)
			require.NoError(t, err)
			assert.Equal(t, tc.rewritten, rewritten)
			assert.Equal(t, tc.match, match)
		})
	}

	t.Run("CachedNoGroupsIsFree", func(t *testing.T) {
		counter := &queryCounter{}
		db.GetXORMEngineForTesting().AddHook(counter)
		_, _, err := ResolvePath(t.Context(), "/user2/repo1/issues") // fills the cache
		require.NoError(t, err)
		before := counter.n.Load()
		_, _, err = ResolvePath(t.Context(), "/user2/repo1/issues")
		require.NoError(t, err)
		assert.Equal(t, before, counter.n.Load())

		_, _, err = ResolvePath(t.Context(), "/org3/platform/Backend/repo3")
		require.NoError(t, err)
		assert.Equal(t, before+1, counter.n.Load(), "one candidate query for an owner with groups")
	})
}

func BenchmarkResolveOwnerPath(b *testing.B) {
	require.NoError(b, unittest.PrepareTestDatabase())
	require.NoError(b, cache.Init())
	ctx := b.Context()
	parentID, segments := int64(0), []string{"org3"}
	for i := range organization.GroupMaxDepth {
		g := &organization.Group{OwnerID: 3, ParentID: parentID, Name: fmt.Sprintf("deep%d", i), LowerName: fmt.Sprintf("deep%d", i)}
		require.NoError(b, db.Insert(ctx, g))
		parentID, segments = g.ID, append(segments, g.Name)
	}
	ForgetOwner("org3")
	for _, depth := range []int{1, organization.GroupMaxDepth} {
		path := "/" + strings.Join(segments[:depth+1], "/") + "/repo3/src/branch/master"
		b.Run(fmt.Sprintf("depth%d", depth), func(b *testing.B) {
			for b.Loop() {
				if _, m, err := ResolvePath(ctx, path); err != nil || m == nil {
					b.Fatal(m, err)
				}
			}
		})
	}
}
