// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mirror

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.dev/modules/git/gitcmd"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_checkRecoverableSyncError(t *testing.T) {
	cases := []struct {
		recoverable bool
		message     string
	}{
		// A race condition in http git-fetch where certain refs were listed on the remote and are no longer there, would exit status 128
		{true, "fatal: remote error: upload-pack: not our ref 988881adc9fc3655077dc2d4d757d480b5ea0e11"},
		// A race condition where a local gc/prune removes a named ref during a git-fetch  would exit status 1
		{true, "cannot lock ref 'refs/pull/123456/merge': unable to resolve reference 'refs/pull/134153/merge'"},
		// A race condition in http git-fetch where named refs were listed on the remote and are no longer there
		{true, "error: cannot lock ref 'refs/remotes/origin/foo': unable to resolve reference 'refs/remotes/origin/foo': reference broken"},
		// A race condition in http git-fetch where named refs were force-pushed during the update, would exit status 128
		{true, "error: cannot lock ref 'refs/pull/123456/merge': is at 988881adc9fc3655077dc2d4d757d480b5ea0e11 but expected 7f894307ffc9553edbd0b671cab829786866f7b2"},
		// A race condition with other local git operations, such as git-maintenance, would exit status 128 (well, "Unable" the "U" is uppercase)
		{true, "fatal: Unable to create '/data/gitea-repositories/foo-org/bar-repo.git/./objects/info/commit-graphs/commit-graph-chain.lock': File exists."},
		// Missing or unauthorized credentials, would exit status 128
		{false, "fatal: Authentication failed for 'https://example.com/foo-does-not-exist/bar.git/'"},
		// A non-existent remote repository, would exit status 128
		{false, "fatal: Could not read from remote repository."},
		// A non-functioning proxy, would exit status 128
		{false, "fatal: unable to access 'https://example.com/foo-does-not-exist/bar.git/': Failed to connect to configured-https-proxy port 1080 after 0 ms: Couldn't connect to server"},
	}

	for _, c := range cases {
		assert.Equal(t, c.recoverable, checkRecoverableSyncError(c.message), "test case: %s", c.message)
	}
}

func TestMirrorFetchCommandExcludesPullRefs(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	upstreamDir := filepath.Join(dir, "upstream.git")
	destDir := filepath.Join(dir, "dest.git")
	require.NoError(t, gitcmd.NewCommand("init", "--bare").AddDynamicArguments(upstreamDir).RunWithStderr(ctx))
	_, _, err := gitcmd.NewCommand("fast-import").WithDir(upstreamDir).WithStdinBytes([]byte(strings.TrimSpace(`
commit refs/heads/main
committer User <user@example.com> 1714310400 +0000
data 12
First commit
M 100644 inline file1.txt
data 12
Hello from 1

commit refs/pull/7/head
committer User <user@example.com> 1714310400 +0000
data 12
First commit
M 100644 inline file1.txt
data 12
Hello from 1
`))).RunStdString(ctx)
	require.NoError(t, err)
	require.NoError(t, gitcmd.NewCommand("init", "--bare").AddDynamicArguments(destDir).RunWithStderr(ctx))
	require.NoError(t, gitcmd.NewCommand("remote", "add", "--mirror=fetch", "origin").AddDynamicArguments(upstreamDir).WithDir(destDir).RunWithStderr(ctx))
	require.NoError(t, newMirrorFetchCommand("origin", true, time.Minute).WithDir(destDir).RunWithStderr(ctx))
	refs, _, err := gitcmd.NewCommand("for-each-ref", "--format=%(refname)").WithDir(destDir).RunStdString(ctx)
	require.NoError(t, err)
	assert.Contains(t, refs, "refs/heads/main")
	assert.NotContains(t, refs, "refs/pull/")
}
