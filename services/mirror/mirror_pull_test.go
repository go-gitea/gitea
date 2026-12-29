// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mirror

import (
	"context"
	"io"
	"strings"
	"testing"

	git_model "gitea.dev/models/git"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/lfs"
	"gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m, &unittest.TestOptions{SkipRepoFixtures: true})
}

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

// memoryLFSClient is an in-memory remote LFS store
type memoryLFSClient struct {
	objects map[string][]byte
}

func (c *memoryLFSClient) BatchSize() int { return 1 }

func (c *memoryLFSClient) Download(_ context.Context, _ string, objects []lfs.Pointer, callback lfs.DownloadCallback) error {
	for _, p := range objects {
		content, ok := c.objects[p.Oid]
		if !ok {
			return io.ErrUnexpectedEOF
		}
		if err := callback(p, io.NopCloser(strings.NewReader(string(content))), nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *memoryLFSClient) Upload(_ context.Context, objects []lfs.Pointer, callback lfs.UploadCallback) error {
	for _, p := range objects {
		content, err := callback(p, nil)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(content)
		_ = content.Close()
		if err != nil {
			return err
		}
		c.objects[p.Oid] = data
	}
	return nil
}

func TestMirrorLFSRequiresRepoAssociation(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	lfsStorage, err := storage.NewLocalStorage(t.Context(), &setting.Storage{Path: t.TempDir()})
	require.NoError(t, err)
	defer test.MockVariableValue(&storage.LFS, lfsStorage)()
	// the content store has an object that only repository 1 is linked to, repository 2 has a pointer file for it
	const content = "LFS test content"
	pointer, err := lfs.GeneratePointer(strings.NewReader(content))
	require.NoError(t, err)
	require.NoError(t, lfs.NewContentStore().Put(pointer, strings.NewReader(content)))
	_, err = git_model.NewLFSMetaObject(t.Context(), 1, pointer)
	require.NoError(t, err)

	source, err := git.ForceFastImportWithInit(t.Context(), t.TempDir(), []git.FastImportCommand{{
		Ref:   "refs/heads/main",
		Files: []git.FastImportFile{{Path: "file.bin", Content: pointer.StringContent()}},
	}})
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(t.Context(), source)
	require.NoError(t, err)
	defer gitRepo.Close()

	client := &memoryLFSClient{objects: map[string][]byte{}}
	repo2 := &repo_model.Repository{ID: 2, DefaultBranch: "main"}

	// a push mirror does not push it
	require.NoError(t, pushAllLFSObjects(t.Context(), 2, gitRepo, client))
	require.Empty(t, client.objects)

	// a pull mirror does not link it when the remote has other content
	require.NoError(t, client.Upload(t.Context(), []lfs.Pointer{pointer}, func(lfs.Pointer, error) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("bad test content")), nil
	}))
	require.ErrorIs(t, repository.StoreMissingLfsObjectsInRepository(t.Context(), repo2, gitRepo, client), lfs.ErrHashMismatch)
	_, err = git_model.GetLFSMetaObjectByOid(t.Context(), 2, pointer.Oid)
	require.ErrorIs(t, err, git_model.ErrLFSObjectNotExist)

	// repository 1 pushes it, and the content on the remote links it to repository 2
	require.NoError(t, pushAllLFSObjects(t.Context(), 1, gitRepo, client))
	require.NoError(t, repository.StoreMissingLfsObjectsInRepository(t.Context(), repo2, gitRepo, client))
	_, err = git_model.GetLFSMetaObjectByOid(t.Context(), 2, pointer.Oid)
	require.NoError(t, err)
}
