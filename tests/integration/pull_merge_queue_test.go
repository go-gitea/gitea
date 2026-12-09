// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	activities_model "gitea.dev/models/activities"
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

func flushQueue(t *testing.T, name string) {
	t.Helper()
	for _, worker := range queue.GetManager().ManagedQueues() {
		if worker.GetName() == name {
			require.NoError(t, worker.FlushWithContext(t.Context(), 5*time.Second))
			return
		}
	}
	t.Fatalf("queue %s not found", name)
}

func flushMergeQueue(t *testing.T) {
	t.Helper()
	flushQueue(t, "merge_queue")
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
	backMerge := func(patterns string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return mergeQueueAPI(t, "PATCH", "/branch_protections/master", api.EditBranchProtectionOption{
			MergeQueue: &api.BranchProtectionMergeQueueOption{BackMergeBranchPatterns: &patterns},
		}, status)
	}
	backMerge("backmerge/[", http.StatusUnprocessableEntity)
	assert.Equal(t, "backmerge/**", DecodeJSON(t, backMerge("backmerge/**", http.StatusOK), &api.BranchProtection{}).MergeQueue.BackMergeBranchPatterns)
	backMerge("", http.StatusOK)
	retries := func(n, status int) *httptest.ResponseRecorder {
		t.Helper()
		return mergeQueueAPI(t, "PATCH", "/branch_protections/master", api.EditBranchProtectionOption{
			MergeQueue: &api.BranchProtectionMergeQueueOption{FailedCheckRetries: &n},
		}, status)
	}
	retries(6, http.StatusUnprocessableEntity)
	assert.Equal(t, 1, DecodeJSON(t, retries(1, http.StatusOK), &api.BranchProtection{}).MergeQueue.FailedCheckRetries)
	headSHA, err := git.GetFullCommitID(ctx, repo, pr.GetGitHeadRefName())
	require.NoError(t, err)
	baseSHA, err := git.GetBranchCommitID(ctx, repo, pr.BaseBranch)
	require.NoError(t, err)
	setMergeQueueStatus(t, headSHA, commitstatus.CommitStatusSuccess)

	const pullURL = "/pulls/3"
	mergeQueueAPI(t, "POST", pullURL+"/merge", forms.MergePullRequestForm{Do: "merge", HeadCommitID: pr.MergeBase}, http.StatusConflict)
	mergeQueueAPI(t, "POST", pullURL+"/merge-queue", api.AddToMergeQueueOption{}, http.StatusCreated)
	mergeQueueAPI(t, "POST", "/merge-queue-landings/999", api.SubmitMergeQueueLandingOption{Skip: true}, http.StatusNotFound)
	jumped := DecodeJSON(t, mergeQueueAPI(t, "POST", pullURL+"/merge-queue", api.AddToMergeQueueOption{Jump: true}, http.StatusOK), &api.MergeQueueEntry{})
	assert.True(t, jumped.Jump)
	assert.Equal(t, jumped, DecodeJSON(t, mergeQueueAPI(t, "GET", pullURL+"/merge-queue", nil, http.StatusOK), &api.MergeQueueEntry{}))
	mergeQueueAPI(t, "DELETE", "/merge-queue/master", nil, http.StatusNoContent)
	mergeQueueAPI(t, "GET", pullURL+"/merge-queue", nil, http.StatusNotFound)
	assert.True(t, DecodeJSON(t, mergeQueueAPI(t, "POST", pullURL+"/merge-queue", api.AddToMergeQueueOption{Jump: true}, http.StatusCreated), &api.MergeQueueEntry{}).Jump)
	mergeQueueAPI(t, "DELETE", pullURL+"/merge-queue", nil, http.StatusNoContent)
	mergeQueueAPI(t, "POST", pullURL+"/merge", forms.MergePullRequestForm{Do: "merge", HeadCommitID: headSHA}, http.StatusCreated)
	flushMergeQueue(t)

	entry := unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{PullID: pr.ID})
	seedMergeQueueGroup(t, repo, entry, pr.Index, baseSHA)
	require.NoError(t, pull_model.UpdateMergeQueueEntry(ctx, entry))
	setMergeQueueStatus(t, entry.GroupHeadSHA, commitstatus.CommitStatusSuccess)
	flushMergeQueue(t)

	merged, err := git.GetBranchCommitID(ctx, repo, pr.BaseBranch)
	require.NoError(t, err)
	assert.Equal(t, entry.GroupHeadSHA, merged)
	mergedPull := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pr.ID, HasMerged: true})
	assert.Equal(t, baseSHA, mergedPull.MergedBaseCommitID)
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueEntry{PullID: pr.ID})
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
	rebuilt := next.HeadSHA // stands in for the group rebuilt on a test-neutral base move
	preReceive(git.RefNameFromBranch(first.BaseBranch), baseSHA, rebuilt, predecessor.ID, http.StatusForbidden)
	landing := &pull_model.MergeQueueLanding{RepoID: repo.ID, BaseBranch: "master", EntryIDs: []int64{first.ID}, TargetBaseSHA: baseSHA, CandidateSHA: rebuilt}
	require.NoError(t, pull_model.InsertMergeQueueLanding(ctx, landing))
	preReceive(git.RefNameFromBranch(first.BaseBranch), baseSHA, rebuilt, predecessor.ID, http.StatusForbidden) // prepared, but not yet approved
	predecessor.MergedCommitID = rebuilt
	require.NoError(t, predecessor.UpdateCols(ctx, "merged_commit_id"))
	preReceive(git.RefNameFromBranch(first.BaseBranch), baseSHA, rebuilt, predecessor.ID, http.StatusForbidden) // the rebuild differs in files that are not test-neutral
	mergeQueueAPI(t, "PATCH", "/branch_protections/master", api.EditBranchProtectionOption{
		MergeQueue: &api.BranchProtectionMergeQueueOption{TestNeutralFilePatterns: new("**")},
	}, http.StatusOK)
	preReceive(git.RefNameFromBranch(first.BaseBranch), baseSHA, rebuilt, predecessor.ID, http.StatusOK)
	otherBase, err := git.GetFullCommitID(ctx, repo, rebuilt+"^") // an ancestor, so only the landing check rejects it
	require.NoError(t, err)
	assert.Contains(t, preReceive(git.RefNameFromBranch(first.BaseBranch), otherBase, rebuilt, predecessor.ID, http.StatusForbidden).Body.String(), "requires pull requests to be merged through the merge queue")
	assert.Contains(t, preReceive("refs/merge-queue-landing", git.ObjectFormatFromName(repo.ObjectFormatName).EmptyObjectID().String(), rebuilt, 0, http.StatusForbidden).Body.String(), "reserved for the merge queue")
	assert.Contains(t, preReceive(git.RefName(landing.RefPrefix()+"group-1"), git.ObjectFormatFromName(repo.ObjectFormatName).EmptyObjectID().String(), rebuilt, 0, http.StatusForbidden).Body.String(), "reserved for the merge queue")
	landing.CandidateSHA, landing.Outcome, landing.LandingSHA, landing.Workflow = otherBase, pull_model.MergeQueueLandingCommit, rebuilt, "version.yml" // a landing commit on the candidate
	require.NoError(t, pull_model.UpdateMergeQueueLandingCols(ctx, landing, "candidate_sha", "outcome", "landing_sha", "workflow"))
	predecessor.MergedCommitID = otherBase
	require.NoError(t, predecessor.UpdateCols(ctx, "merged_commit_id"))
	preReceive(git.RefNameFromBranch(first.BaseBranch), baseSHA, otherBase, predecessor.ID, http.StatusForbidden) // not without its landing commit
	preReceive(git.RefNameFromBranch(first.BaseBranch), baseSHA, rebuilt, predecessor.ID, http.StatusForbidden)   // nor after the rule dropped its workflow
	mergeQueueAPI(t, "PATCH", "/branch_protections/master", api.EditBranchProtectionOption{
		MergeQueue: &api.BranchProtectionMergeQueueOption{TestNeutralFilePatterns: new("package.json"), LandingWorkflow: new("version.yml")},
	}, http.StatusOK)
	preReceive(git.RefNameFromBranch(first.BaseBranch), baseSHA, rebuilt, predecessor.ID, http.StatusForbidden) // nor once its files are no longer test-neutral
	mergeQueueAPI(t, "PATCH", "/branch_protections/master", api.EditBranchProtectionOption{
		MergeQueue: &api.BranchProtectionMergeQueueOption{TestNeutralFilePatterns: new("**")},
	}, http.StatusOK)
	preReceive(git.RefNameFromBranch(first.BaseBranch), baseSHA, rebuilt, predecessor.ID, http.StatusOK)

	// the landing's tags pass tag protection, which the enqueuer could not
	mergeQueueAPI(t, "POST", "/tag_protections", api.CreateTagProtectionOption{NamePattern: "v*", WhitelistUsernames: []string{"user4"}}, http.StatusCreated)
	emptySHA := git.ObjectFormatFromName(repo.ObjectFormatName).EmptyObjectID().String()
	tag := git.RefNameFromTag("v9.9.9")
	preReceive(tag, emptySHA, rebuilt, predecessor.ID, http.StatusForbidden)
	landing.Tags = []string{"v9.9.9"}
	require.NoError(t, pull_model.UpdateMergeQueueLandingCols(ctx, landing, "tags"))
	require.NoError(t, git.UpdateRef(ctx, repo, landing.RefPrefix()+"tags/v9.9.9", rebuilt))
	preReceive(tag, emptySHA, rebuilt, predecessor.ID, http.StatusForbidden) // the rule allows no landing tags
	mergeQueueAPI(t, "PATCH", "/branch_protections/master", api.EditBranchProtectionOption{
		MergeQueue: &api.BranchProtectionMergeQueueOption{LandingTagPatterns: new("v*")},
	}, http.StatusOK)
	preReceive(tag, emptySHA, otherBase, predecessor.ID, http.StatusForbidden) // not the staged tag
	preReceive(tag, emptySHA, rebuilt, predecessor.ID, http.StatusOK)
	rule, err := git_model.GetFirstMatchProtectedBranchRule(ctx, repo.ID, "master")
	require.NoError(t, err)
	setRequireMergeQueue := func(require bool) {
		t.Helper()
		rule.RequireMergeQueue = require
		_, err := db.GetEngine(ctx).ID(rule.ID).Cols("config").Update(rule)
		assert.NoError(t, err)
	}
	setRequireMergeQueue(false)
	preReceive(tag, emptySHA, rebuilt, predecessor.ID, http.StatusForbidden) // nor once the branch no longer requires the queue
	setRequireMergeQueue(true)
	mergeQueueAPI(t, "PATCH", "/branch_protections/master", api.EditBranchProtectionOption{
		MergeQueue: &api.BranchProtectionMergeQueueOption{TestNeutralFilePatterns: new(""), LandingWorkflow: new("")},
	}, http.StatusOK)
	preReceive(tag, emptySHA, rebuilt, predecessor.ID, http.StatusForbidden) // nor after the rule dropped its workflow
	require.NoError(t, git.RemoveRef(ctx, repo, landing.RefPrefix()+"tags/v9.9.9"))
	require.NoError(t, pull_model.DeleteMergeQueueLanding(ctx, landing.ID))
	predecessor.MergedCommitID = ""
	require.NoError(t, predecessor.UpdateCols(ctx, "merged_commit_id"))
	_, err = db.GetEngine(ctx).Where("issue_id = ?", predecessor.IssueID).Delete(new(activities_model.Notification))
	require.NoError(t, err)
	setMergeQueueStatus(t, first.GroupHeadSHA, commitstatus.CommitStatusFailure)
	flushMergeQueue(t)
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueEntry{ID: first.ID})
	flushQueue(t, "notification-service")
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: predecessor.IssueID})
	for _, userID := range []int64{issue.PosterID, first.EnqueuerID} { // author and enqueuer hear about the failure
		unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{UserID: userID, IssueID: issue.ID, Status: activities_model.NotificationStatusUnread})
	}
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

func TestPullMergeQueueTestNeutralBaseMove(t *testing.T) {
	defer tests.PrintCurrentTest(t)()
	ctx := t.Context()
	repo := prepareMergeQueueRepo(t)
	require.NoError(t, git.ManagedConfigSet(ctx, repo, "core.hooksPath", t.TempDir())) // TestPullMergeQueueInvalidationAndBranchProtection covers the hook
	defer func() {
		require.NoError(t, gitcmd.NewCommand("config", "--unset", "core.hooksPath").WithRepo(repo).RunWithStderr(ctx))
	}()
	mergeQueueAPI(t, "POST", "/branch_protections", api.CreateBranchProtectionOption{
		RuleName: "master", RequireMergeQueue: true, EnableStatusCheck: true, StatusCheckContexts: []string{"ci"},
		MergeQueue: &api.BranchProtectionMergeQueueOption{TestNeutralFilePatterns: new("**/package.json;package.json"), MaxEntriesToMerge: new(1)},
	}, http.StatusCreated)
	second := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: repo.ID, Index: 5})
	second.BaseBranch = "master"
	require.NoError(t, second.UpdateCols(ctx, "base_branch"))
	_, err := repo_module.SyncRepoBranches(ctx, repo.ID, repo.OwnerID)
	require.NoError(t, err)
	var pulls []*issues_model.PullRequest
	for _, index := range []int64{3, 5} {
		pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: repo.ID, Index: index})
		headSHA, err := git.GetFullCommitID(ctx, repo, pr.GetGitHeadRefName())
		require.NoError(t, err)
		setMergeQueueStatus(t, headSHA, commitstatus.CommitStatusSuccess)
		mergeQueueAPI(t, "POST", fmt.Sprintf("/pulls/%d/merge-queue", index), api.AddToMergeQueueOption{}, http.StatusCreated)
		pulls = append(pulls, pr)
	}
	flushMergeQueue(t)
	entries := func() []*pull_model.MergeQueueEntry {
		t.Helper()
		var entries []*pull_model.MergeQueueEntry
		for _, pr := range pulls {
			entries = append(entries, unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{PullID: pr.ID}))
		}
		return entries
	}

	run := func(cmd *gitcmd.Command) string {
		t.Helper()
		env := append(os.Environ(), "GIT_AUTHOR_NAME=Queue Test", "GIT_AUTHOR_EMAIL=queue@example.com", "GIT_COMMITTER_NAME=Queue Test", "GIT_COMMITTER_EMAIL=queue@example.com")
		stdout, _, err := cmd.WithRepo(repo).WithEnv(env).RunStdString(ctx)
		require.NoError(t, err)
		return strings.TrimSpace(stdout)
	}
	pushBase := func(path, content string) string { // a direct push by a user who bypasses the queue
		t.Helper()
		blob := run(gitcmd.NewCommand("hash-object", "-w", "--stdin").WithStdinBytes(content))
		var listing strings.Builder
		for line := range strings.Lines(run(gitcmd.NewCommand("ls-tree", "master"))) {
			if !strings.HasSuffix(strings.TrimSpace(line), "\t"+path) {
				listing.WriteString(strings.TrimSpace(line) + "\n")
			}
		}
		listing.WriteString("100644 blob " + blob + "\t" + path + "\n")
		tree := run(gitcmd.NewCommand("mktree").WithStdinBytes(listing.String()))
		commit := run(gitcmd.NewCommand("commit-tree").AddDynamicArguments(tree).AddArguments("-p").AddDynamicArguments("master").AddArguments("-m", "direct push"))
		require.NoError(t, git.UpdateRef(ctx, repo, "refs/heads/master", commit))
		require.NoError(t, mergequeue.CheckAllQueues(ctx))
		flushMergeQueue(t)
		return commit
	}

	built := entries()
	moved := pushBase("other.txt", "not test-neutral")
	tested := entries()
	assert.Equal(t, moved, tested[0].BaseSHA)
	assert.NotEqual(t, built[0].GroupHeadSHA, tested[0].GroupHeadSHA)
	assert.Equal(t, tested[0].GroupHeadSHA, tested[1].BaseSHA)

	pushBase("package.json", `{"version":"1.0.1"}`)
	bump := pushBase("package.json", `{"version":"1.0.2"}`)
	assert.Equal(t, tested, entries()) // the tested groups are kept

	for _, entry := range tested {
		setMergeQueueStatus(t, entry.GroupHeadSHA, commitstatus.CommitStatusSuccess)
	}
	flushMergeQueue(t)
	require.NoError(t, mergequeue.CheckAllQueues(ctx)) // the queue's own push schedules the next pass through the disabled hook
	flushMergeQueue(t)
	landed, err := git.GetBranchCommitID(ctx, repo, "master")
	require.NoError(t, err)
	first := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pulls[0].ID, HasMerged: true})
	last := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pulls[1].ID, HasMerged: true})
	assert.Equal(t, bump, first.MergedBaseCommitID)
	assert.Equal(t, first.MergedCommitID, last.MergedBaseCommitID) // carried across the first landing, which it does not descend from
	assert.Equal(t, landed, last.MergedCommitID)
	assert.Equal(t, "package.json", run(gitcmd.NewCommand("diff-tree", "-r", "--name-only").AddDynamicArguments(tested[1].GroupHeadSHA, landed)))
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueEntry{RepoID: repo.ID})
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueLanding{RepoID: repo.ID})
	assert.Empty(t, run(gitcmd.NewCommand("for-each-ref").AddDynamicArguments("refs/merge-queue-landing/")))

	leftover := &pull_model.MergeQueueLanding{RepoID: repo.ID, BaseBranch: "master", EntryIDs: []int64{tested[0].ID}, TargetBaseSHA: landed}
	require.NoError(t, pull_model.InsertMergeQueueLanding(ctx, leftover))
	require.NoError(t, git.UpdateRef(ctx, repo, leftover.RefPrefix()+"group-1", landed))
	require.NoError(t, mergequeue.CheckAllQueues(ctx))
	flushMergeQueue(t)
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueLanding{ID: leftover.ID})
	assert.Empty(t, run(gitcmd.NewCommand("for-each-ref").AddDynamicArguments("refs/merge-queue-landing/")))
}
