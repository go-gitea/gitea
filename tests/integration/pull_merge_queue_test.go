// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/commitstatus"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/private"
	"gitea.dev/modules/queue"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"
	"gitea.dev/services/forms"
	"gitea.dev/services/mergequeue"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mergeQueueAPI(t *testing.T, method, path string, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	return MakeRequest(t, NewRequestWithJSON(t, method, "/api/v1/repos/user2/repo1"+path, body).AddBasicAuth("user2"), status)
}

func protectMergeQueue(t *testing.T) {
	t.Helper()
	mergeQueueAPI(t, "POST", "/branch_protections", api.CreateBranchProtectionOption{
		RuleName: "master", RequireMergeQueue: true, BlockAdminMergeOverride: true,
		EnableStatusCheck: true, StatusCheckContexts: []string{"ci"},
		MergeQueue: &api.BranchProtectionMergeQueueOption{MaxEntriesToBuild: new(0)},
	}, http.StatusCreated)
}

func setMergeQueueStatus(t *testing.T, sha string, state commitstatus.CommitStatusState) {
	t.Helper()
	mergeQueueAPI(t, "POST", "/statuses/"+sha, api.CreateStatusOption{State: state, Context: "ci"}, http.StatusCreated)
}

func flushMergeQueue(t *testing.T) {
	t.Helper()
	for _, worker := range queue.GetManager().ManagedQueues() {
		if worker.GetName() == "merge_queue" {
			require.NoError(t, worker.FlushWithContext(t.Context(), 5*time.Second))
			return
		}
	}
	t.Fatal("merge queue worker not found")
}

func seedMergeQueueGroup(t *testing.T, repo *repo_model.Repository, entry *pull_model.MergeQueueEntry, index int64, baseSHA string) {
	t.Helper()
	entry.BaseSHA, entry.GroupHeadSHA = baseSHA, entry.HeadSHA
	entry.GroupRef = pull_model.MergeQueueGroupRef(entry.BaseBranch, index, baseSHA)
	entry.State, entry.ChecksStartedUnix = pull_model.MergeQueueStateAwaitingChecks, timeutil.TimeStampNow()
	require.NoError(t, git.UpdateRef(t.Context(), repo, entry.GroupRef, entry.HeadSHA))
}

func insertMergeQueueGroup(t *testing.T, repo *repo_model.Repository, pr *issues_model.PullRequest, baseSHA string) *pull_model.MergeQueueEntry {
	t.Helper()
	headSHA, err := git.GetFullCommitID(t.Context(), repo, pr.GetGitHeadRefName())
	require.NoError(t, err)
	entry := &pull_model.MergeQueueEntry{RepoID: repo.ID, PullID: pr.ID, EnqueuerID: repo.OwnerID, BaseBranch: pr.BaseBranch, HeadSHA: headSHA}
	seedMergeQueueGroup(t, repo, entry, pr.Index, baseSHA)
	require.NoError(t, db.Insert(t.Context(), entry))
	return entry
}

func prepareMergeQueueRepo(t *testing.T) *repo_model.Repository {
	t.Helper()
	require.NoError(t, unittest.LoadFixtures())
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	require.NoError(t, unittest.SyncDirs(filepath.Join(setting.GetGiteaTestSourceRoot(), "tests/gitea-repositories-meta", repo.GitRepoLocation()), gitrepo.RepoLocalPath(repo)))
	return repo
}

func createEmptyCommit(t *testing.T, repo *repo_model.Repository, parent string) string {
	t.Helper()
	require.NoError(t, repo.LoadOwner(t.Context()))
	stdout, _, err := gitcmd.NewCommand("commit-tree").AddOptionValues("-p", parent).AddOptionValues("-m", "empty").AddDynamicArguments(parent + "^{tree}").
		WithEnv(repo_module.PushingEnvironment(repo.Owner, repo)).WithRepo(repo).RunStdString(t.Context())
	require.NoError(t, err)
	return strings.TrimSpace(stdout)
}

func TestPullMergeQueue(t *testing.T) {
	defer tests.PrintCurrentTest(t)()
	ctx := t.Context()
	repo := prepareMergeQueueRepo(t)
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: repo.ID, Index: 3})
	require.NoError(t, git.ManagedConfigSet(ctx, repo, "core.hooksPath", t.TempDir()))
	defer func() {
		require.NoError(t, gitcmd.NewCommand("config", "--unset", "core.hooksPath").WithRepo(repo).RunWithStderr(ctx))
	}()
	protectMergeQueue(t)
	headSHA, err := git.GetFullCommitID(ctx, repo, pr.GetGitHeadRefName())
	require.NoError(t, err)
	baseSHA, err := git.GetBranchCommitID(ctx, repo, pr.BaseBranch)
	require.NoError(t, err)
	setMergeQueueStatus(t, headSHA, commitstatus.CommitStatusSuccess)

	const pullURL = "/pulls/3"
	mergeQueueAPI(t, "POST", pullURL+"/merge", forms.MergePullRequestForm{Do: "merge", HeadCommitID: pr.MergeBase}, http.StatusConflict)
	mergeQueueAPI(t, "POST", pullURL+"/merge-queue", api.AddToMergeQueueOption{}, http.StatusCreated)
	jumped := DecodeJSON(t, mergeQueueAPI(t, "POST", pullURL+"/merge-queue", api.AddToMergeQueueOption{Jump: true}, http.StatusOK), &api.MergeQueueEntry{})
	assert.True(t, jumped.Jump)
	assert.Equal(t, jumped, DecodeJSON(t, mergeQueueAPI(t, "GET", pullURL+"/merge-queue", nil, http.StatusOK), &api.MergeQueueEntry{}))
	mergeQueueAPI(t, "DELETE", "/merge-queue/master", nil, http.StatusNoContent)
	mergeQueueAPI(t, "GET", pullURL+"/merge-queue", nil, http.StatusNotFound)
	assert.True(t, DecodeJSON(t, mergeQueueAPI(t, "POST", pullURL+"/merge-queue", api.AddToMergeQueueOption{Jump: true}, http.StatusCreated), &api.MergeQueueEntry{}).Jump)
	mergeQueueAPI(t, "DELETE", pullURL+"/merge-queue", nil, http.StatusNoContent)
	mergeQueueAPI(t, "POST", pullURL+"/merge", forms.MergePullRequestForm{Do: "merge", HeadCommitID: headSHA, DeleteBranchAfterMerge: new(false)}, http.StatusCreated)
	flushMergeQueue(t)

	entry := unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{PullID: pr.ID})
	assert.True(t, DecodeJSON(t, mergeQueueAPI(t, "GET", "/issues/3", nil, http.StatusOK), &api.Issue{}).PullRequest.InMergeQueue)
	pulls := NewHTMLParser(t, MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/pulls"), http.StatusOK).Body)
	assert.Equal(t, 1, pulls.Find("#issue-list .octicon-git-merge-queue").Length())
	seedMergeQueueGroup(t, repo, entry, pr.Index, baseSHA)
	require.NoError(t, pull_model.UpdateMergeQueueEntry(ctx, entry))
	setMergeQueueStatus(t, entry.GroupHeadSHA, commitstatus.CommitStatusSuccess)
	require.NoError(t, git.UpdateRef(ctx, repo, entry.GroupRef, createEmptyCommit(t, repo, entry.GroupHeadSHA))) // only the checked commit may be merged
	flushMergeQueue(t)

	merged, err := git.GetBranchCommitID(ctx, repo, pr.BaseBranch)
	require.NoError(t, err)
	assert.Equal(t, entry.GroupHeadSHA, merged)
	mergedPR := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pr.ID, HasMerged: true})
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueEntry{PullID: pr.ID})
	assert.True(t, git.IsBranchExist(ctx, repo, pr.HeadBranch))

	for commentType, ago := range map[issues_model.CommentType]timeutil.TimeStamp{issues_model.CommentTypePRAddedToMergeQueue: 90, issues_model.CommentTypePRRemovedFromMergeQueue: 200} {
		_, err = db.GetEngine(ctx).Where("issue_id = ? AND type = ?", pr.IssueID, commentType).
			Cols("created_unix").NoAutoTime().Update(&issues_model.Comment{CreatedUnix: mergedPR.MergedUnix - ago})
		require.NoError(t, err)
	}
	queueStats := func() string {
		page := NewHTMLParser(t, MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/queue/master"), http.StatusOK).Body)
		return strings.Join(strings.Fields(page.Find(".flex-container").Text()), " ")
	}
	assert.Contains(t, queueStats(), "Estimated time to merge 1m 30s 30 day merge count 1")
	_, err = db.GetEngine(ctx).NoAutoTime().Insert(&issues_model.Comment{Type: issues_model.CommentTypePRRemovedFromMergeQueue, IssueID: pr.IssueID, CreatedUnix: mergedPR.MergedUnix - 30})
	require.NoError(t, err)
	assert.Contains(t, queueStats(), "30 day merge count 0")
}

func TestPullMergeQueueInvalidationAndBranchProtection(t *testing.T) {
	defer test.MockVariableValue(&setting.Repository.PullRequest.MergeQueueBranchPrefix, "custom-queue/")()
	defer tests.PrintCurrentTest(t)()
	ctx := t.Context()
	repo := prepareMergeQueueRepo(t)
	baseSHA, err := git.GetBranchCommitID(ctx, repo, "master")
	require.NoError(t, err)
	protectMergeQueue(t)

	predecessor := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: repo.ID, Index: 5})
	predecessor.BaseBranch = "master"
	require.NoError(t, predecessor.UpdateCols(ctx, "base_branch"))
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: repo.ID, Index: 3})
	first := insertMergeQueueGroup(t, repo, predecessor, baseSHA)
	next := insertMergeQueueGroup(t, repo, pr, first.GroupHeadSHA)

	_, err = repo_module.SyncRepoBranches(ctx, repo.ID, repo.OwnerID)
	require.NoError(t, err)
	branch := git.RefName(next.GroupRef).BranchName()
	unittest.AssertNotExistsBean(t, &git_model.Branch{RepoID: repo.ID, Name: branch})
	mergeQueueAPI(t, "PATCH", "/branches/feature/1", api.RenameBranchRepoOption{Name: branch}, http.StatusForbidden)
	mergeQueueAPI(t, "DELETE", "/branches/"+branch, nil, http.StatusForbidden)
	preReceive := func(ref git.RefName, oldSHA, newSHA string, pullID int64, status int) *httptest.ResponseRecorder {
		t.Helper()
		return MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/internal/hook/pre-receive/user2/repo1", private.HookOptions{
			UserID: repo.OwnerID, PullRequestID: pullID, RefFullNames: []git.RefName{ref}, OldCommitIDs: []string{oldSHA}, NewCommitIDs: []string{newSHA},
		}).SetHeader("X-Gitea-Internal-Auth", "Bearer "+setting.InternalToken), status)
	}
	assert.Contains(t, preReceive(git.RefName(next.GroupRef), next.GroupHeadSHA, git.ObjectFormatFromName(repo.ObjectFormatName).EmptyObjectID().String(), 0, http.StatusForbidden).Body.String(), "reserved for the merge queue")
	assert.Contains(t, preReceive(git.RefNameFromBranch(pr.HeadBranch), next.HeadSHA, baseSHA, 0, http.StatusForbidden).Body.String(), "dequeue the associated pull request")
	mergeQueueAPI(t, "PATCH", "/pulls/3", api.EditPullRequestOption{Base: "feature/1"}, http.StatusUnprocessableEntity)

	first.State = pull_model.MergeQueueStateMergeable
	require.NoError(t, pull_model.UpdateMergeQueueEntry(ctx, first))
	preReceive(git.RefNameFromBranch(first.BaseBranch), baseSHA, first.GroupHeadSHA, predecessor.ID, http.StatusOK)
	setMergeQueueStatus(t, first.GroupHeadSHA, commitstatus.CommitStatusFailure)
	flushMergeQueue(t)
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueEntry{ID: first.ID})
	assert.False(t, git.IsReferenceExist(ctx, repo, next.GroupRef))
	unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{ID: next.ID, State: pull_model.MergeQueueStateQueued})

	seedMergeQueueGroup(t, repo, next, pr.Index, baseSHA)
	require.NoError(t, pull_model.UpdateMergeQueueEntry(ctx, next))
	mergeQueueAPI(t, "PATCH", "/branches/master", api.RenameBranchRepoOption{Name: "renamed"}, http.StatusNoContent)
	flushMergeQueue(t)
	entries := DecodeJSON(t, mergeQueueAPI(t, "GET", "/merge-queue/renamed", nil, http.StatusOK), []api.MergeQueueEntry{})
	require.Len(t, entries, 1)
	assert.Equal(t, api.MergeQueueStateQueued, entries[0].State)
	assert.Empty(t, entries[0].MergeGroupHeadRef)
	assert.False(t, git.IsReferenceExist(ctx, repo, next.GroupRef))

	require.NoError(t, git.DeleteBranch(ctx, repo, "renamed", true))
	require.NoError(t, mergequeue.CheckAllQueues(ctx))
	flushMergeQueue(t)
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueEntry{ID: next.ID})
}
