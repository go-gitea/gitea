// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git_test

import (
	"testing"

	git_model "gitea.dev/models/git"
	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/assert"
)

func TestIsUserAllowed(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	checkAllowed := func(pt *git_model.ProtectedTag, userID int64, check assert.BoolAssertionFunc) {
		for _, op := range []git_model.TagOperation{git_model.TagOperationCreate, git_model.TagOperationDelete} {
			allowed, err := git_model.IsUserAllowedModifyTag(t.Context(), pt, op, userID, false)
			assert.NoError(t, err)
			check(t, allowed)
		}
	}
	checkAllowed(&git_model.ProtectedTag{}, 1, assert.False)

	pt := &git_model.ProtectedTag{ProtectedTagConfig: git_model.ProtectedTagConfig{
		AllowlistUserIDs:       []int64{1},
		DeleteAllowlistUserIDs: []int64{1},
	}}
	checkAllowed(pt, 1, assert.True)
	checkAllowed(pt, 2, assert.False)

	pt = &git_model.ProtectedTag{ProtectedTagConfig: git_model.ProtectedTagConfig{
		AllowlistTeamIDs:       []int64{1},
		DeleteAllowlistTeamIDs: []int64{1},
	}}
	checkAllowed(pt, 1, assert.False)
	checkAllowed(pt, 2, assert.True)

	pt = &git_model.ProtectedTag{ProtectedTagConfig: git_model.ProtectedTagConfig{
		AllowlistUserIDs:       []int64{1},
		AllowlistTeamIDs:       []int64{1},
		DeleteAllowlistUserIDs: []int64{1},
		DeleteAllowlistTeamIDs: []int64{1},
	}}
	checkAllowed(pt, 1, assert.True)
	checkAllowed(pt, 2, assert.True)
}

func TestIsUserAllowedCreateAndDeleteSeparately(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	check := func(pt *git_model.ProtectedTag, op git_model.TagOperation, userID int64, canWrite, expected bool) {
		allowed, err := git_model.IsUserAllowedModifyTag(t.Context(), pt, op, userID, canWrite)
		assert.NoError(t, err)
		assert.Equal(t, expected, allowed, "op %d user %d write %v", op, userID, canWrite)
	}

	pt := &git_model.ProtectedTag{ProtectedTagConfig: git_model.ProtectedTagConfig{
		AllowlistUserIDs:       []int64{1},
		DeleteAllowlistUserIDs: []int64{2},
	}}
	check(pt, git_model.TagOperationCreate, 1, false, true)
	check(pt, git_model.TagOperationDelete, 1, false, false)
	check(pt, git_model.TagOperationCreate, 2, false, false)
	check(pt, git_model.TagOperationDelete, 2, false, true)

	// team 1 contains user 2
	pt = &git_model.ProtectedTag{ProtectedTagConfig: git_model.ProtectedTagConfig{DeleteAllowlistTeamIDs: []int64{1}}}
	check(pt, git_model.TagOperationCreate, 2, false, false)
	check(pt, git_model.TagOperationDelete, 2, false, true)

	pt = &git_model.ProtectedTag{ProtectedTagConfig: git_model.ProtectedTagConfig{AllowCreateWriters: true}}
	check(pt, git_model.TagOperationCreate, 5, true, true)
	check(pt, git_model.TagOperationCreate, 5, false, false)
	check(pt, git_model.TagOperationDelete, 5, true, false)

	pt = &git_model.ProtectedTag{ProtectedTagConfig: git_model.ProtectedTagConfig{AllowDeleteWriters: true}}
	check(pt, git_model.TagOperationDelete, 5, true, true)
	check(pt, git_model.TagOperationDelete, 5, false, false)
	check(pt, git_model.TagOperationCreate, 5, true, false)
}

func TestIsUserAllowedToControlTag(t *testing.T) {
	cases := []struct {
		name    string
		userid  int64
		allowed bool
	}{
		{
			name:    "test",
			userid:  1,
			allowed: true,
		},
		{
			name:    "test",
			userid:  3,
			allowed: true,
		},
		{
			name:    "gitea",
			userid:  1,
			allowed: true,
		},
		{
			name:    "gitea",
			userid:  3,
			allowed: false,
		},
		{
			name:    "test-gitea",
			userid:  1,
			allowed: true,
		},
		{
			name:    "test-gitea",
			userid:  3,
			allowed: false,
		},
		{
			name:    "gitea-test",
			userid:  1,
			allowed: true,
		},
		{
			name:    "gitea-test",
			userid:  3,
			allowed: true,
		},
		{
			name:    "v-1",
			userid:  1,
			allowed: false,
		},
		{
			name:    "v-1",
			userid:  2,
			allowed: true,
		},
		{
			name:    "release",
			userid:  1,
			allowed: false,
		},
	}

	for _, tc := range []struct {
		name     string
		patterns []string
	}{
		{"Glob", []string{`*gitea`, `v-*`, "release"}},
		{"Regex", []string{`/gitea\z/`, `/\Av-/`, "/release/"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			protectedTags := []*git_model.ProtectedTag{
				{
					NamePattern:        tc.patterns[0],
					ProtectedTagConfig: git_model.ProtectedTagConfig{AllowlistUserIDs: []int64{1}},
				},
				{
					NamePattern:        tc.patterns[1],
					ProtectedTagConfig: git_model.ProtectedTagConfig{AllowlistUserIDs: []int64{2}},
				},
				{
					NamePattern: tc.patterns[2],
				},
			}

			// the delete allowlists mirror the create ones, so both operations give the same answers
			deleteProtectedTags := make([]*git_model.ProtectedTag, len(protectedTags))
			for i, pt := range protectedTags {
				deleteProtectedTags[i] = &git_model.ProtectedTag{NamePattern: pt.NamePattern, ProtectedTagConfig: git_model.ProtectedTagConfig{
					DeleteAllowlistUserIDs: pt.AllowlistUserIDs,
				}}
			}

			for n, c := range cases {
				isAllowed, err := git_model.IsUserAllowedToCreateTag(t.Context(), protectedTags, c.name, c.userid, false)
				assert.NoError(t, err)
				assert.Equal(t, c.allowed, isAllowed, "case %d: error should match", n)
				isAllowed, err = git_model.IsUserAllowedToDeleteTag(t.Context(), deleteProtectedTags, c.name, c.userid, false)
				assert.NoError(t, err)
				assert.Equal(t, c.allowed, isAllowed, "case %d: delete should match", n)
			}
		})
	}
}
