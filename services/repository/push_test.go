// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitrepo"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm/contexts"
)

// maxSQLArgsHook records the largest number of arguments of any statement while enabled.
type maxSQLArgsHook struct {
	enabled atomic.Bool
	maxArgs atomic.Int64
}

func (h *maxSQLArgsHook) BeforeProcess(c *contexts.ContextHook) (context.Context, error) {
	if h.enabled.Load() {
		n := int64(len(c.Args))
		for {
			cur := h.maxArgs.Load()
			if n <= cur || h.maxArgs.CompareAndSwap(cur, n) {
				break
			}
		}
	}
	return c.Ctx, nil
}

func (*maxSQLArgsHook) AfterProcess(*contexts.ContextHook) error { return nil }

var sqlArgsHook = &maxSQLArgsHook{}

var addSQLArgsHook = sync.OnceFunc(func() { unittest.GetXORMEngine().AddHook(sqlArgsHook) })

func updateRefsStdin(t *testing.T, repoPath, input string) {
	cmd := exec.CommandContext(context.Background(), "git", "update-ref", "--stdin")
	cmd.Dir = repoPath
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// TestPushUpdateAddTagsManyTags checks that no single statement exceeds MSSQL's limit of 2100 parameters, which
// SQLite (the unit-test database) would not reject by itself.
func TestPushUpdateAddTagsManyTags(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	addSQLArgsHook()
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	pusher := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	repoPath := gitrepo.RepoLocalPath(repo)

	const total = 300
	tags := make([]string, 0, total)
	var createRefs, deleteRefs strings.Builder
	for i := range total {
		tag := fmt.Sprintf("bulk-tag-%d", i)
		tags = append(tags, tag)
		fmt.Fprintf(&createRefs, "create refs/tags/%s 65f1bf27bc3bf70f64657658635e66094edbcb4d\n", tag)
		fmt.Fprintf(&deleteRefs, "delete refs/tags/%s\n", tag)
	}
	updateRefsStdin(t, repoPath, createRefs.String())
	t.Cleanup(func() { updateRefsStdin(t, repoPath, deleteRefs.String()) })

	gitRepo, err := git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer gitRepo.Close()

	sqlArgsHook.maxArgs.Store(0)
	sqlArgsHook.enabled.Store(true)
	defer sqlArgsHook.enabled.Store(false)

	require.NoError(t, pushUpdateAddTags(ctx, repo, gitRepo, pusher, tags))
	assert.LessOrEqual(t, sqlArgsHook.maxArgs.Load(), int64(2100))
	assert.Equal(t, total, unittest.GetCount(t, &repo_model.Release{}, "repo_id = 1 AND lower_tag_name LIKE 'bulk-tag-%'"))

	require.NoError(t, repo_model.PushUpdateDeleteTags(ctx, repo, tags))
	assert.LessOrEqual(t, sqlArgsHook.maxArgs.Load(), int64(2100))
	unittest.AssertNotExistsBean(t, &repo_model.Release{}, "repo_id = 1 AND lower_tag_name LIKE 'bulk-tag-%'")
}
