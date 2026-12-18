// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"strings"
	"testing"
	"time"

	"gitea.dev/modules/git/gitcmd"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunAutoMaintenance(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, InitRepositoryLocal(t.Context(), dir, true, Sha1ObjectFormat.Name(), "main"))
	repo, err := OpenRepositoryLocal(t.Context(), dir)
	require.NoError(t, err)
	defer repo.Close()
	run := func(cmd *gitcmd.Command) string {
		stdout, _, err := cmd.WithRepo(repo).RunStdString(t.Context())
		require.NoError(t, err)
		return strings.TrimSpace(stdout)
	}
	packs := func() string {
		_, after, _ := strings.Cut(run(gitcmd.NewCommand("count-objects", "-v")), "packs: ")
		return strings.Fields(after)[0]
	}
	treeID := run(gitcmd.NewCommand("mktree").WithStdinBytes(""))
	commit := func(message string, parents ...string) string {
		cmd := gitcmd.NewCommand("commit-tree", "-m").AddDynamicArguments(message, treeID)
		for _, parent := range parents {
			cmd.AddOptionValues("-p", parent)
		}
		commitID := run(cmd)
		run(gitcmd.NewCommand("update-ref", "refs/heads/main").AddDynamicArguments(commitID))
		run(gitcmd.NewCommand("repack", "-q")) // adds a pack of the new objects
		return commitID
	}

	commit("b", commit("a"))
	run(gitcmd.NewCommand("config", "maintenance.strategy", "gc"))
	run(gitcmd.NewCommand("config", "gc.autoPackLimit", "1"))
	require.Equal(t, "2", packs())

	run(gitcmd.NewCommand("config", "receive.autogc", "false"))
	require.NoError(t, RunAutoMaintenance(t.Context(), repo))
	require.Equal(t, "2", packs())

	run(gitcmd.NewCommand("config", "--unset", "receive.autogc"))
	require.NoError(t, RunAutoMaintenance(t.Context(), repo))
	assert.Eventually(t, func() bool { return packs() == "1" }, 10*time.Second, 20*time.Millisecond) // the maintenance detaches
}
