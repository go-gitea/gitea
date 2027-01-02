// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package code

import (
	"context"
	"testing"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/indexer/code/bleve"
	"gitea.dev/modules/indexer/code/internal"

	_ "gitea.dev/models"
	_ "gitea.dev/models/actions"
	_ "gitea.dev/models/activities"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) { unittest.MainTest(m) }

func TestIndexRepository(t *testing.T) {
	unittest.PrepareTestEnv(t)
	idx := bleve.NewIndexer(t.TempDir())
	_, err := idx.Init(t.Context())
	require.NoError(t, err)
	defer idx.Close()
	require.NoError(t, index(t.Context(), idx, 1))
	var indexer internal.Indexer = idx
	previousIndexer := globalIndexer.Load()
	defer globalIndexer.Store(previousIndexer)
	globalIndexer.Store(&indexer)
	total, results, _, err := PerformSearch(t.Context(), &SearchOptions{Terms: []string{"Description"}, Paginator: &db.ListOptions{Page: 1, PageSize: 1}})
	require.NoError(t, err)
	assert.Positive(t, total)
	require.Len(t, results, 1)
	assert.Equal(t, []*ResultFragment{{StartLine: 2, Content: "\nDescription for repo1", Matches: []MatchRange{{Start: 1, End: 12}}}}, BuildResultFragments(results[0].Content, results[0].ContentMatches))
	require.NoError(t, idx.Delete(t.Context(), 1))
	total, _, _, err = idx.Search(t.Context(), &internal.SearchOptions{Terms: []string{"Description"}, Paginator: &db.ListOptions{Page: 1, PageSize: 1}})
	require.NoError(t, err)
	assert.Zero(t, total)
}

type countingCodeIndexer struct {
	internal.Indexer
	calls int
}

func (idx *countingCodeIndexer) Index(ctx context.Context, repo *repo_model.Repository, sha string, changes *internal.RepoChanges) error {
	idx.calls++
	return idx.Indexer.Index(ctx, repo, sha, changes)
}

func TestIndexRepositorySkipsUnchangedRevision(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	idx := bleve.NewIndexer(t.TempDir())
	_, err := idx.Init(ctx)
	require.NoError(t, err)
	defer idx.Close()
	counted := &countingCodeIndexer{Indexer: idx}
	require.NoError(t, index(ctx, counted, repo.ID))
	require.Equal(t, 1, counted.calls)
	search := func(term string) int64 {
		t.Helper()
		total, _, _, err := idx.Search(ctx, &internal.SearchOptions{RepoIDs: []int64{repo.ID}, Terms: []string{term}, Paginator: &db.ListOptions{Page: 1, PageSize: 10}})
		require.NoError(t, err)
		return total
	}
	require.Positive(t, search("Description"))
	for range 5 {
		require.NoError(t, index(ctx, counted, repo.ID))
	}
	require.Equal(t, 1, counted.calls, "same indexed revision must not invoke backend again")
	sha, err := getDefaultBranchSha(ctx, repo)
	require.NoError(t, err)
	// Modify one file in a descendant commit and delete the original README.
	require.NoError(t, git.ForceFastImport(ctx, repo, []git.FastImportCommit{{Ref: "refs/heads/" + repo.DefaultBranch, Parent: sha, Message: "update search fixture", Files: []git.FastImportFile{{Path: "new.txt", Content: "unique-index-revision-token"}, {Path: "README.md", Content: "updated readme content"}}}}))
	require.NoError(t, index(ctx, counted, repo.ID))
	require.Equal(t, 2, counted.calls)
	require.Positive(t, search("unique-index-revision-token"))
	require.Zero(t, search("Description"))
	require.NoError(t, index(ctx, counted, repo.ID))
	require.Equal(t, 2, counted.calls)
	sha, err = getDefaultBranchSha(ctx, repo)
	require.NoError(t, err)
	// Fast-import a descendant that removes new.txt.
	require.NoError(t, gitcmd.NewCommand("fast-import").WithRepo(repo).WithStdinBytes([]byte("commit refs/heads/"+repo.DefaultBranch+"\ncommitter Gitea <gitea@example.com> 1500000000 +0000\ndata 6\ndelete\nfrom "+sha+"\nD new.txt\ndone\n")).RunWithStderr(ctx))
	require.NoError(t, index(ctx, counted, repo.ID))
	require.Equal(t, 3, counted.calls)
	require.Zero(t, search("unique-index-revision-token"))
	// Rebuild clears the persisted revision, so it must not hit the fast path.
	require.NoError(t, idx.Delete(ctx, repo.ID))
	_, err = db.GetEngine(ctx).Where("repo_id=? AND indexer_type=?", repo.ID, repo_model.RepoIndexerTypeCode).Delete(new(repo_model.RepoIndexerStatus))
	require.NoError(t, err)
	require.NoError(t, index(ctx, counted, repo.ID))
	require.Equal(t, 4, counted.calls)
	require.Positive(t, search("updated readme content"))
}

func BenchmarkIndexRepositoryUnchanged(b *testing.B) {
	unittest.PrepareTestEnv(b)
	idx := bleve.NewIndexer(b.TempDir())
	_, err := idx.Init(b.Context())
	require.NoError(b, err)
	defer idx.Close()
	require.NoError(b, index(b.Context(), idx, 1))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		require.NoError(b, index(b.Context(), idx, 1))
	}
}
