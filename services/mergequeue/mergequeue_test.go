// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mergequeue

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/commitstatus"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/json"
	"gitea.dev/modules/private"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"
	actions_service "gitea.dev/services/actions"
	"gitea.dev/services/agit"
	notify_service "gitea.dev/services/notify"
	pull_service "gitea.dev/services/pull"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func queueWithPendingChecks(t *testing.T) *queueState {
	t.Helper()
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	const branch = "master"
	first := &pull_model.MergeQueueEntry{
		RepoID: repo.ID, BaseBranch: branch, PullID: 2, EnqueuerID: repo.OwnerID, BaseSHA: "base", GroupHeadSHA: strings.Repeat("a", 40),
		GroupRef: pull_model.MergeQueueGroupRef(branch, 3, "base"), ChecksStartedUnix: timeutil.TimeStampNow().AddDuration(-time.Hour),
	}
	next := &pull_model.MergeQueueEntry{
		RepoID: repo.ID, BaseBranch: branch, PullID: 5, EnqueuerID: repo.OwnerID, BaseSHA: first.GroupHeadSHA, GroupHeadSHA: strings.Repeat("b", 40),
		GroupRef: pull_model.MergeQueueGroupRef(branch, 5, first.GroupHeadSHA), ChecksStartedUnix: timeutil.TimeStampNow(),
	}
	require.NoError(t, db.Insert(ctx, first, next))
	entries, err := GetQueue(ctx, repo, branch)
	require.NoError(t, err)
	return &queueState{repo: repo, branch: branch, entries: entries, rule: &git_model.ProtectedBranch{}}
}

func setQueueCheck(t *testing.T, entry *QueueEntry, status commitstatus.CommitStatusState) {
	t.Helper()
	require.NoError(t, git_model.NewCommitStatus(t.Context(), git_model.NewCommitStatusOptions{
		Repo: entry.PullRequest.BaseRepo, Creator: entry.Enqueuer, SHA: git.MustIDFromString(entry.GroupHeadSHA),
		CommitStatus: &git_model.CommitStatus{Context: "ci", State: status},
	}))
}

func readyGroup(t *testing.T, state *queueState) []*QueueEntry {
	t.Helper()
	group, err := state.readyGroup(t.Context(), state.entries[0].BaseSHA)
	require.NoError(t, err)
	return group
}

func checkQueueStatus(t *testing.T, state *queueState, entry *QueueEntry, status commitstatus.CommitStatusState, want pull_model.MergeQueueEntryState) {
	t.Helper()
	setQueueCheck(t, entry, status)
	readyGroup(t, state)
	unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{ID: entry.ID, State: want})
}

func assertRemoved(t *testing.T, pr *issues_model.PullRequest, reason issues_model.MergeQueueRemovalReason) {
	t.Helper()
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueEntry{PullID: pr.ID})
	unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: pr.IssueID, Type: issues_model.CommentTypePRRemovedFromMergeQueue, Content: string(reason)})
}

func TestMergeQueueCheckRerunsAndHeadGreen(t *testing.T) {
	state := queueWithPendingChecks(t)
	first, next := state.entries[0], state.entries[1]
	state.rule.EnableStatusCheck = true
	state.rule.MergeQueue = git_model.MergeQueueConfig{GroupingStrategy: git_model.MergeQueueGroupingHeadGreen, MaxEntriesToMerge: 2, CheckResponseTimeoutMinutes: 180}

	checkQueueStatus(t, state, first, commitstatus.CommitStatusSuccess, pull_model.MergeQueueStateMergeable)
	checkQueueStatus(t, state, first, commitstatus.CommitStatusFailure, pull_model.MergeQueueStateUnmergeable)
	checkQueueStatus(t, state, first, commitstatus.CommitStatusSuccess, pull_model.MergeQueueStateMergeable)
	checkQueueStatus(t, state, first, commitstatus.CommitStatusPending, pull_model.MergeQueueStateAwaitingChecks)
	state.rule.MergeQueue.CheckResponseTimeoutMinutes = 30
	setQueueCheck(t, next, commitstatus.CommitStatusSuccess)
	assert.Len(t, readyGroup(t, state), 2)
	unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{ID: first.ID, State: pull_model.MergeQueueStateUnmergeable})
	state.rule.MergeQueue.MaxEntriesToMerge = 1
	readyGroup(t, state)
	assertRemoved(t, first.PullRequest, issues_model.MergeQueueRemovedChecksTimeout)
}

func TestMergeQueueAllGreen(t *testing.T) {
	state := queueWithPendingChecks(t)
	first, next := state.entries[0], state.entries[1]
	state.rule.MergeQueue = git_model.DefaultMergeQueueConfig()
	state.rule.MergeQueue.CheckResponseTimeoutMinutes = 180

	require.NoError(t, db.Insert(t.Context(), &actions_model.ActionScopedWorkflowSource{
		OwnerID: state.repo.OwnerID, SourceRepoID: state.repo.ID,
		WorkflowConfigs: map[string]*actions_model.ScopedWorkflowConfig{"ci.yaml": {Required: true, Patterns: []string{"ci"}}},
	}))
	checkQueueStatus(t, state, next, commitstatus.CommitStatusFailure, pull_model.MergeQueueStateUnmergeable)
	setQueueCheck(t, first, commitstatus.CommitStatusSuccess)
	assert.Equal(t, []*QueueEntry{first}, readyGroup(t, state))
	assertRemoved(t, next.PullRequest, issues_model.MergeQueueRemovedChecksFailed)
}

func queueWithRetries(t *testing.T) (*queueState, *QueueEntry, *actions_model.ActionRun) {
	t.Helper()
	state := queueWithPendingChecks(t)
	first := state.entries[0]
	state.rule.EnableStatusCheck = true
	state.rule.MergeQueue = git_model.DefaultMergeQueueConfig()
	state.rule.MergeQueue.CheckResponseTimeoutMinutes, state.rule.MergeQueue.FailedCheckRetries = 180, 1
	return state, first, insertQueueRun(t, state, first)
}

func insertQueueRun(t *testing.T, state *queueState, entry *QueueEntry) *actions_model.ActionRun {
	t.Helper()
	run := &actions_model.ActionRun{
		Title: "ci", RepoID: state.repo.ID, OwnerID: state.repo.OwnerID, WorkflowID: "ci.yml", TriggerUserID: entry.EnqueuerID,
		Ref: entry.GroupRef, CommitSHA: entry.GroupHeadSHA, Event: webhook_module.HookEventMergeGroup, TriggerEvent: string(webhook_module.HookEventMergeGroup),
		EventPayload: `{"action":"checks_requested"}`, WorkflowRepoID: state.repo.ID, WorkflowCommitSHA: entry.GroupHeadSHA,
	}
	require.NoError(t, actions_service.PrepareRunAndInsert(t.Context(), []byte("on: merge_group\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo\n  b:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo\n"), run, nil))
	return run
}

// setRunJob sets a job of the run's latest attempt and posts its status the way Actions does.
func setRunJob(t *testing.T, entry *QueueEntry, run *actions_model.ActionRun, name string, status actions_model.Status, state commitstatus.CommitStatusState) {
	t.Helper()
	run = unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRun{ID: run.ID})
	job := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJob{RunID: run.ID, RunAttemptID: run.LatestAttemptID, JobID: name})
	job.Status = status
	_, err := actions_model.UpdateRunJob(t.Context(), job, nil, "status")
	require.NoError(t, err)
	require.NoError(t, run.LoadRepo(t.Context()))
	require.NoError(t, git_model.NewCommitStatus(t.Context(), git_model.NewCommitStatusOptions{
		Repo: entry.PullRequest.BaseRepo, Creator: user_model.NewActionsUser(), SHA: git.MustIDFromString(entry.GroupHeadSHA),
		CommitStatus: &git_model.CommitStatus{Context: "ci / " + name, State: state, TargetURL: fmt.Sprintf("%s/jobs/%d", run.Link(), job.ID)},
	}))
}

func TestMergeQueueRetriesFailedChecks(t *testing.T) {
	defer test.MockVariableValue(&actions_service.EmitJobsIfReadyByRun, func(int64) error { return nil })()
	state, first, run := queueWithRetries(t)
	awaiting := func() *pull_model.MergeQueueEntry {
		return unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{ID: first.ID, State: pull_model.MergeQueueStateAwaitingChecks})
	}

	// a run still going is rerun once it finishes
	setRunJob(t, first, run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
	setRunJob(t, first, run, "b", actions_model.StatusRunning, commitstatus.CommitStatusPending)
	readyGroup(t, state)
	awaiting()
	unittest.AssertCount(t, &actions_model.ActionRunAttempt{RunID: run.ID}, 1)

	setRunJob(t, first, run, "b", actions_model.StatusSuccess, commitstatus.CommitStatusSuccess)
	readyGroup(t, state)
	retried := awaiting()
	assert.Greater(t, retried.ChecksStartedUnix, timeutil.TimeStampNow().AddDuration(-time.Minute))
	run = unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRun{ID: run.ID})
	assert.EqualValues(t, 2, unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunAttempt{ID: run.LatestAttemptID}).Attempt)

	// the first attempt's failure, before the rerun posts its status, waits for it
	readyGroup(t, state)
	awaiting()
	unittest.AssertCount(t, &actions_model.ActionRunAttempt{RunID: run.ID}, 2)

	// out of retries
	setRunJob(t, first, run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
	readyGroup(t, state)
	assertRemoved(t, first.PullRequest, issues_model.MergeQueueRemovedChecksFailed)
}

func TestMergeQueueDoesNotRetryOtherFailures(t *testing.T) {
	defer test.MockVariableValue(&actions_service.EmitJobsIfReadyByRun, func(int64) error { return nil })()

	t.Run("external status", func(t *testing.T) {
		state, first, run := queueWithRetries(t)
		setRunJob(t, first, run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
		setRunJob(t, first, run, "b", actions_model.StatusSuccess, commitstatus.CommitStatusSuccess)
		setQueueCheck(t, first, commitstatus.CommitStatusFailure)
		readyGroup(t, state)
		assertRemoved(t, first.PullRequest, issues_model.MergeQueueRemovedChecksFailed)
		unittest.AssertCount(t, &actions_model.ActionRunAttempt{RunID: run.ID}, 1)
	})

	t.Run("covered by a later candidate", func(t *testing.T) {
		state, first, run := queueWithRetries(t)
		next := state.entries[1]
		state.rule.MergeQueue.GroupingStrategy, state.rule.MergeQueue.MaxEntriesToMerge = git_model.MergeQueueGroupingHeadGreen, 2
		setRunJob(t, first, run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
		setRunJob(t, first, run, "b", actions_model.StatusSuccess, commitstatus.CommitStatusSuccess)
		assert.Empty(t, readyGroup(t, state))
		setQueueCheck(t, next, commitstatus.CommitStatusSuccess)
		assert.Len(t, readyGroup(t, state), 2)
		unittest.AssertCount(t, &actions_model.ActionRunAttempt{RunID: run.ID}, 1)
	})

	t.Run("deleted run", func(t *testing.T) {
		state, first, run := queueWithRetries(t)
		setRunJob(t, first, run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
		setRunJob(t, first, run, "b", actions_model.StatusSuccess, commitstatus.CommitStatusSuccess)
		_, err := db.DeleteByID[actions_model.ActionRun](t.Context(), run.ID)
		require.NoError(t, err)
		readyGroup(t, state)
		assertRemoved(t, first.PullRequest, issues_model.MergeQueueRemovedChecksFailed)
	})

	t.Run("inactive enqueuer", func(t *testing.T) {
		state, first, run := queueWithRetries(t)
		setRunJob(t, first, run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
		setRunJob(t, first, run, "b", actions_model.StatusSuccess, commitstatus.CommitStatusSuccess)
		first.Enqueuer.IsActive = false
		readyGroup(t, state)
		assertRemoved(t, first.PullRequest, issues_model.MergeQueueRemovedNotMergeable)
		unittest.AssertCount(t, &actions_model.ActionRunAttempt{RunID: run.ID}, 1)
	})

	t.Run("actions disabled", func(t *testing.T) {
		state, first, run := queueWithRetries(t)
		setRunJob(t, first, run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
		setRunJob(t, first, run, "b", actions_model.StatusSuccess, commitstatus.CommitStatusSuccess)
		_, err := db.DeleteByBean(t.Context(), &repo_model.RepoUnit{RepoID: state.repo.ID, Type: unit.TypeActions})
		require.NoError(t, err)
		state.repo.Units = nil
		readyGroup(t, state)
		assertRemoved(t, first.PullRequest, issues_model.MergeQueueRemovedChecksFailed)
	})

	t.Run("rerun fails to start", func(t *testing.T) {
		defer test.MockVariableValue(&rerunWorkflowRunJobs, func(context.Context, *repo_model.Repository, *actions_model.ActionRun, *user_model.User, []*actions_model.ActionRunJob) (*actions_model.ActionRunAttempt, error) {
			return nil, errors.New("reusable workflow source is gone")
		})()
		state, first, run := queueWithRetries(t)
		setRunJob(t, first, run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
		setRunJob(t, first, run, "b", actions_model.StatusSuccess, commitstatus.CommitStatusSuccess)
		readyGroup(t, state)
		assertRemoved(t, first.PullRequest, issues_model.MergeQueueRemovedChecksFailed)
	})

	t.Run("later rerun fails to start", func(t *testing.T) {
		defer test.MockVariableValue(&rerunWorkflowRunJobs, func(context.Context, *repo_model.Repository, *actions_model.ActionRun, *user_model.User, []*actions_model.ActionRunJob) (*actions_model.ActionRunAttempt, error) {
			return nil, errors.New("reusable workflow source is gone")
		})()
		state, first, _ := queueWithRetries(t)
		next := state.entries[1]
		state.rule.MergeQueue.GroupingStrategy, state.rule.MergeQueue.MaxEntriesToMerge = git_model.MergeQueueGroupingHeadGreen, 2
		setQueueCheck(t, first, commitstatus.CommitStatusFailure)
		run := insertQueueRun(t, state, next)
		setRunJob(t, next, run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
		setRunJob(t, next, run, "b", actions_model.StatusSuccess, commitstatus.CommitStatusSuccess)
		readyGroup(t, state)
		assertRemoved(t, first.PullRequest, issues_model.MergeQueueRemovedChecksFailed)
		unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{ID: next.ID, State: pull_model.MergeQueueStateQueued})
	})

	t.Run("earlier rerun fails to start", func(t *testing.T) {
		state, first, firstRun := queueWithRetries(t)
		defer test.MockVariableValue(&rerunWorkflowRunJobs, func(ctx context.Context, repo *repo_model.Repository, run *actions_model.ActionRun, doer *user_model.User, jobs []*actions_model.ActionRunJob) (*actions_model.ActionRunAttempt, error) {
			if run.ID == firstRun.ID {
				return nil, errors.New("reusable workflow source is gone")
			}
			return actions_service.RerunWorkflowRunJobs(ctx, repo, run, doer, jobs)
		})()
		next := state.entries[1]
		nextRun := insertQueueRun(t, state, next)
		for _, c := range []struct {
			entry *QueueEntry
			run   *actions_model.ActionRun
		}{{first, firstRun}, {next, nextRun}} {
			setRunJob(t, c.entry, c.run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
			setRunJob(t, c.entry, c.run, "b", actions_model.StatusSuccess, commitstatus.CommitStatusSuccess)
		}
		readyGroup(t, state)
		assertRemoved(t, first.PullRequest, issues_model.MergeQueueRemovedChecksFailed)
		unittest.AssertCount(t, &actions_model.ActionRunAttempt{RunID: nextRun.ID}, 1) // the removal rebuilds it instead
	})

	t.Run("rerun fails after it started", func(t *testing.T) {
		defer test.MockVariableValue(&rerunWorkflowRunJobs, func(ctx context.Context, repo *repo_model.Repository, run *actions_model.ActionRun, doer *user_model.User, jobs []*actions_model.ActionRunJob) (*actions_model.ActionRunAttempt, error) {
			attempt, err := actions_service.RerunWorkflowRunJobs(ctx, repo, run, doer, jobs)
			require.NoError(t, err)
			return attempt, errors.New("failed after the commit")
		})()
		state, first, run := queueWithRetries(t)
		setRunJob(t, first, run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
		setRunJob(t, first, run, "b", actions_model.StatusSuccess, commitstatus.CommitStatusSuccess)
		readyGroup(t, state)
		entry := unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{ID: first.ID, State: pull_model.MergeQueueStateAwaitingChecks})
		assert.Greater(t, entry.ChecksStartedUnix, timeutil.TimeStampNow().AddDuration(-time.Minute))

		state.rule.MergeQueue.CheckResponseTimeoutMinutes = 30 // the checks started an hour before the retry
		readyGroup(t, state)
		unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{ID: first.ID, State: pull_model.MergeQueueStateAwaitingChecks})
	})

	t.Run("rerun refused", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Actions.MaxRerunAttempts, 1)()
		state, first, run := queueWithRetries(t)
		setRunJob(t, first, run, "a", actions_model.StatusFailure, commitstatus.CommitStatusFailure)
		setRunJob(t, first, run, "b", actions_model.StatusSuccess, commitstatus.CommitStatusSuccess)
		readyGroup(t, state)
		assertRemoved(t, first.PullRequest, issues_model.MergeQueueRemovedChecksFailed)
	})
}

func prepareQueuePulls(t *testing.T, branch string, minEntries int) (*git_model.ProtectedBranch, *issues_model.PullRequest, *issues_model.PullRequest) {
	t.Helper()
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	rule := &git_model.ProtectedBranch{
		Repo: repo, RepoID: repo.ID, RuleName: branch,
		ProtectedBranchConfig: git_model.ProtectedBranchConfig{RequireMergeQueue: true, MergeQueue: git_model.DefaultMergeQueueConfig()},
	}
	rule.MergeQueue.MinEntriesToMerge = minEntries
	require.NoError(t, db.Insert(ctx, rule))
	first := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	next := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 5})
	for _, pr := range []*issues_model.PullRequest{first, next} {
		pr.BaseRepo, pr.BaseBranch = repo, branch
		require.NoError(t, pr.UpdateCols(ctx, "base_branch"))
	}
	return rule, first, next
}

func enqueuePull(t *testing.T, pr *issues_model.PullRequest, jump bool) *pull_model.MergeQueueEntry {
	t.Helper()
	entry, _, err := Enqueue(t.Context(), pr.BaseRepo.MustOwner(t.Context()), pr, jump, "")
	require.NoError(t, err)
	return entry
}

func TestProcessQueueBuildFailuresAndDisabledPulls(t *testing.T) {
	ctx := t.Context()
	const branch = "queue-build-failures"
	rule, emptyPR, conflictingPR := prepareQueuePulls(t, branch, 1)
	repo := rule.Repo
	require.NoError(t, git.ForceFastImport(ctx, repo, []git.FastImportCommit{{
		Ref: git.BranchPrefix + branch, Parent: git.BranchPrefix + emptyPR.HeadBranch,
		Files: []git.FastImportFile{{Path: "File-WoW", Content: "conflicting change"}},
	}}))
	defer func() { require.NoError(t, git.RemoveRef(ctx, repo, git.BranchPrefix+branch)) }()
	enqueuePull(t, emptyPR, false)
	enqueuePull(t, conflictingPR, false)

	t.Run("temporary repository unavailable", func(t *testing.T) {
		defer test.MockVariableValue(&setting.AppDataPath, filepath.Join(t.TempDir(), "missing"))()
		require.ErrorIs(t, processQueue(ctx, repo.ID, branch), fs.ErrNotExist)
		unittest.AssertCount(t, &pull_model.MergeQueueEntry{BaseBranch: branch, State: pull_model.MergeQueueStateQueued}, 2)
	})
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	assertRemoved(t, emptyPR, issues_model.MergeQueueRemovedNotMergeable)
	assertRemoved(t, conflictingPR, issues_model.MergeQueueRemovedConflict)

	base, err := git.GetBranchCommitID(ctx, repo, branch)
	require.NoError(t, err)
	entry := enqueuePull(t, conflictingPR, false)
	entry.BaseSHA, entry.GroupHeadSHA, entry.GroupRef = base, entry.HeadSHA, pull_model.MergeQueueGroupRef(branch, conflictingPR.Index, base)
	require.NoError(t, git.UpdateRef(ctx, repo, entry.GroupRef, entry.HeadSHA))
	require.NoError(t, pull_model.UpdateMergeQueueEntry(ctx, entry))
	require.NoError(t, repo_service.UpdateRepositoryUnits(ctx, repo, nil, []unit.Type{unit.TypePullRequests}))
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	assert.False(t, git.IsReferenceExist(ctx, repo, entry.GroupRef))
	assertRemoved(t, conflictingPR, issues_model.MergeQueueRemovedNotMergeable)
}

type mergeQueueEvents struct {
	notify_service.NullNotifier
	branch string
	log    []string
}

func (events *mergeQueueEvents) PullRequestMergeQueueChanged(_ctx context.Context, _doer *user_model.User, pr *issues_model.PullRequest, action api.HookIssueAction, reason issues_model.MergeQueueRemovalReason) {
	if pr.BaseBranch == events.branch && action == api.HookIssueDequeued {
		events.log = append(events.log, fmt.Sprintf("%d %s merged=%t closed=%t", pr.ID, reason, pr.HasMerged, pr.Issue.IsClosed))
	}
}

func (events *mergeQueueEvents) MergeGroupChanged(_ctx context.Context, _doer *user_model.User, _repo *repo_model.Repository, entry *pull_model.MergeQueueEntry, action api.HookMergeGroupAction, reason string) {
	if entry.BaseBranch == events.branch && action == api.HookMergeGroupDestroyed {
		events.log = append(events.log, fmt.Sprintf("%d %s", entry.PullID, reason))
	}
}

func failPushesWithConnectionError(t *testing.T, repo *repo_model.Repository) func() {
	t.Helper()
	hooks := t.TempDir()
	require.NoError(t, git.ManagedConfigSet(t.Context(), repo, "core.hooksPath", hooks))
	require.NoError(t, os.WriteFile(filepath.Join(hooks, "pre-receive"), []byte("#!/bin/sh\necho 'Gitea: "+private.InternalServerConnectionError+"' >&2\nexit 1\n"), 0o755))
	return func() {
		require.NoError(t, gitcmd.NewCommand("config", "--unset", "core.hooksPath").WithRepo(repo).RunWithStderr(t.Context()))
	}
}

func TestProcessQueueRestoresInterruptedMerge(t *testing.T) {
	defer test.MockVariableValue(&setting.Repository.PullRequest.DefaultDeleteBranchAfterMerge, false)()
	ctx := t.Context()
	const branch = "queue-recovery"
	rule, regularPR, priorityPR := prepareQueuePulls(t, branch, 3)
	repo := rule.Repo
	owner := repo.MustOwner(ctx)
	require.NoError(t, git.CreateBranch(ctx, repo, branch, repo.DefaultBranch))
	defer func() { require.NoError(t, git.RemoveRef(ctx, repo, git.BranchPrefix+branch)) }()
	require.NoError(t, pull_model.ScheduleAutoMerge(ctx, owner, regularPR.ID, repo_model.MergeStyleMerge, "", false))
	defer timeutil.MockSet(time.Now())()
	enqueuePull(t, priorityPR, true)
	queued := enqueuePull(t, regularPR, false)
	unittest.AssertNotExistsBean(t, &pull_model.AutoMerge{PullID: regularPR.ID})
	_, _, err := Enqueue(ctx, owner, regularPR, false, "")
	require.ErrorIs(t, err, pull_model.ErrAlreadyInMergeQueue)
	assert.Equal(t, queued.ID, enqueuePull(t, regularPR, true).ID)
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	entries, err := pull_model.GetMergeQueueEntries(ctx, repo.ID, branch)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	assert.Equal(t, queued.ID, entries[0].ID)
	for i, entry := range entries {
		position, err := pull_model.GetMergeQueuePosition(ctx, entry)
		require.NoError(t, err)
		assert.Equal(t, i+1, position)
	}

	events := &mergeQueueEvents{branch: branch}
	notify_service.RegisterNotifier(events)
	defer func() { events.branch = "" }()
	defer failPushesWithConnectionError(t, repo)()
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	_, err = db.GetEngine(ctx).ID(entries[1].ID).Cols("created_unix").Update(&pull_model.MergeQueueEntry{CreatedUnix: timeutil.TimeStampNow().AddDuration(-time.Hour)})
	require.NoError(t, err)
	require.ErrorContains(t, processQueue(ctx, repo.ID, branch), private.InternalServerConnectionError)
	for _, entry := range entries {
		unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{ID: entry.ID, State: pull_model.MergeQueueStateMergeable})
		pr := &issues_model.PullRequest{ID: entry.PullID, MergedCommitID: entry.GroupHeadSHA, MergerID: owner.ID, MergedUnix: timeutil.TimeStampNow()}
		require.NoError(t, pr.UpdateCols(ctx, "merged_commit_id", "merger_id", "merged_unix"))
	}
	require.NoError(t, git.UpdateRef(ctx, repo, git.BranchPrefix+branch, entries[1].GroupHeadSHA))
	require.NoError(t, git_model.DeleteProtectedBranch(ctx, repo, rule.ID))
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	assert.Equal(t, []string{"2 merged", "2 merged merged=true closed=true", "5 merged", "5 merged merged=true closed=true"}, events.log)
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueEntry{BaseBranch: branch})
	for _, entry := range entries {
		assert.False(t, git.IsReferenceExist(ctx, repo, entry.GroupRef))
	}
}

func TestProcessQueueDropsEntryChangingProtectedFiles(t *testing.T) {
	ctx := t.Context()
	const branch = "queue-protected-files"
	rule, _, pr := prepareQueuePulls(t, branch, 1)
	repo := rule.Repo
	require.NoError(t, git.CreateBranch(ctx, repo, branch, repo.DefaultBranch))
	defer func() { require.NoError(t, git.RemoveRef(ctx, repo, git.BranchPrefix+branch)) }()
	enqueuePull(t, pr, false)
	require.NoError(t, processQueue(ctx, repo.ID, branch))

	defer failPushesWithConnectionError(t, repo)()
	rule.ProtectedFilePatterns = "file-wow"
	_, err := db.GetEngine(ctx).ID(rule.ID).Cols("config").Update(rule)
	require.NoError(t, err)
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	assertRemoved(t, pr, issues_model.MergeQueueRemovedNotMergeable)
}

func TestProcessQueueMissingHeads(t *testing.T) {
	ctx := t.Context()
	rule, missingRepo, missingRef := prepareQueuePulls(t, "master", 1)
	repo := rule.Repo
	enqueuePull(t, missingRepo, false)
	entry := enqueuePull(t, missingRef, false)
	t.Run("queued head rejects rename, update and AGit update", func(t *testing.T) {
		doer := repo.MustOwner(ctx)
		_, err := repo_service.RenameBranch(ctx, repo, doer, missingRepo.HeadBranch, "new-head")
		require.ErrorIs(t, err, issues_model.ErrQueuedPullHead)
		require.ErrorIs(t, pull_service.Update(missingRepo, doer, "", false), issues_model.ErrQueuedPullHead)
		missingRepo.Flow, missingRepo.HeadBranch = issues_model.PullRequestFlowAGit, doer.LowerName+"/topic"
		require.NoError(t, missingRepo.UpdateCols(ctx, "flow", "head_branch"))
		gitRepo, err := git.OpenRepository(ctx, repo)
		require.NoError(t, err)
		defer gitRepo.Close()
		results, err := agit.ProcReceive(ctx, repo, gitRepo, access_model.Permission{}, &agit.ProcReceiveOptions{
			OldCommitIDs: []string{""}, NewCommitIDs: []string{missingRepo.MergeBase}, RefFullNames: []git.RefName{"refs/for/master/topic"}, Doer: doer,
		})
		require.NoError(t, err)
		assert.Contains(t, results[0].Err, "merge queue")
	})
	missingRepo.HeadRepoID = unittest.NonexistentID
	require.NoError(t, missingRepo.UpdateCols(ctx, "head_repo_id"))
	require.NoError(t, git.RemoveRef(ctx, repo, missingRef.GetGitHeadRefName()))
	defer func() { require.NoError(t, git.UpdateRef(ctx, repo, missingRef.GetGitHeadRefName(), entry.HeadSHA)) }()
	require.NoError(t, processQueue(ctx, repo.ID, missingRepo.BaseBranch))
	assertRemoved(t, missingRepo, issues_model.MergeQueueRemovedHeadChanged)
	assertRemoved(t, missingRef, issues_model.MergeQueueRemovedHeadChanged)
}

func TestProcessQueueLandsCarriedGroup(t *testing.T) {
	defer test.MockVariableValue(&setting.Repository.PullRequest.DefaultDeleteBranchAfterMerge, false)()
	ctx := t.Context()
	const branch = "queue-carry"
	rule, first, next := prepareQueuePulls(t, branch, 1)
	repo := rule.Repo
	rule.MergeQueue.TestNeutralFilePatterns = "package.json"
	updateRule := func() {
		t.Helper()
		_, err := db.GetEngine(ctx).ID(rule.ID).Cols("config").Update(rule)
		require.NoError(t, err)
	}
	updateRule()
	require.NoError(t, git.CreateBranch(ctx, repo, branch, repo.DefaultBranch))
	defer func() { require.NoError(t, git.RemoveRef(ctx, repo, git.BranchPrefix+branch)) }()
	enqueuePull(t, first, false)
	enqueuePull(t, next, false)
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // builds both

	run := func(cmd *gitcmd.Command) string {
		t.Helper()
		env := append(os.Environ(), "GIT_AUTHOR_NAME=Queue Test", "GIT_AUTHOR_EMAIL=queue@example.com", "GIT_COMMITTER_NAME=Queue Test", "GIT_COMMITTER_EMAIL=queue@example.com")
		stdout, _, err := cmd.WithRepo(repo).WithEnv(env).RunStdString(ctx)
		require.NoError(t, err)
		return strings.TrimSpace(stdout)
	}
	blob := run(gitcmd.NewCommand("hash-object", "-w", "--stdin").WithStdinBytes(`{"version":"1.0.1"}`))
	listing := run(gitcmd.NewCommand("ls-tree").AddDynamicArguments(branch)) + "\n100644 blob " + blob + "\tpackage.json\n"
	tree := run(gitcmd.NewCommand("mktree").WithStdinBytes(listing))
	bump := run(gitcmd.NewCommand("commit-tree").AddDynamicArguments(tree).AddArguments("-p").AddDynamicArguments(branch).AddArguments("-m", "version commit"))
	require.NoError(t, git.UpdateRef(ctx, repo, git.BranchPrefix+branch, bump))
	entries, err := pull_model.GetMergeQueueEntries(ctx, repo.ID, branch)
	require.NoError(t, err)
	require.Len(t, entries, 2)

	require.NoError(t, processQueue(ctx, repo.ID, branch)) // rebuilds without publishing
	landing := unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{RepoID: repo.ID, BaseBranch: branch, TargetBaseSHA: bump})
	require.Len(t, landing.Builds, 2)
	for _, entry := range entries {
		unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{ID: entry.ID, GroupHeadSHA: entry.GroupHeadSHA}) // the tested groups are kept
	}

	rule.MergeQueue.MergeMethod = repo_model.MergeStyleRebaseMerge
	updateRule()
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // a landing rebuilt with another method is replaced
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueLanding{ID: landing.ID})
	landing = unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{RepoID: repo.ID, BaseBranch: branch, MergeMethod: string(repo_model.MergeStyleRebaseMerge)})

	rule.MergeQueue.BackMergeBranchPatterns = first.HeadBranch
	updateRule()
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // so is one whose pull request now lands as a back-merge
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueLanding{ID: landing.ID})
	landing = unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{RepoID: repo.ID, BaseBranch: branch})
	assert.Equal(t, []string{string(repo_model.MergeStyleMerge), string(repo_model.MergeStyleRebaseMerge)}, []string{landing.Builds[0].Method, landing.Builds[1].Method})

	events := &mergeQueueEvents{branch: branch}
	notify_service.RegisterNotifier(events)
	defer func() { events.branch = "" }()
	restoreHooks := failPushesWithConnectionError(t, repo)
	require.ErrorContains(t, processQueue(ctx, repo.ID, branch), private.InternalServerConnectionError)
	restoreHooks()
	unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{ID: landing.ID, CandidateSHA: landing.CandidateSHA}) // kept for a retry

	// the push landed, but the pass stopped before its bookkeeping
	for i, entry := range entries {
		pr := &issues_model.PullRequest{ID: entry.PullID, MergedCommitID: landing.Builds[i].HeadSHA, MergerID: repo.OwnerID, MergedUnix: timeutil.TimeStampNow()}
		require.NoError(t, pr.UpdateCols(ctx, "merged_commit_id", "merger_id", "merged_unix"))
	}
	require.NoError(t, git.UpdateRef(ctx, repo, git.BranchPrefix+branch, landing.CandidateSHA))
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	assert.Contains(t, events.log, fmt.Sprintf("%d merged merged=true closed=true", first.ID))
	assert.Contains(t, events.log, fmt.Sprintf("%d merged merged=true closed=true", next.ID))
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueEntry{BaseBranch: branch})
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueLanding{ID: landing.ID})
	assert.Empty(t, run(gitcmd.NewCommand("for-each-ref").AddDynamicArguments(landing.RefPrefix())))
}

func TestProcessQueueBackMerge(t *testing.T) {
	defer test.MockVariableValue(&setting.Repository.PullRequest.DefaultDeleteBranchAfterMerge, false)()
	ctx := t.Context()
	const branch = "queue-back-merge"
	rule, backMerge, ordinary := prepareQueuePulls(t, branch, 1)
	repo := rule.Repo
	updateRule := func() {
		t.Helper()
		_, err := db.GetEngine(ctx).ID(rule.ID).Cols("config").Update(rule)
		require.NoError(t, err)
	}
	parents := func() []string {
		t.Helper()
		entry := unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{PullID: backMerge.ID})
		require.True(t, entry.IsBuilt())
		stdout, _, err := gitcmd.NewCommand("rev-list", "--parents", "-n", "1").AddDynamicArguments(entry.GroupHeadSHA).WithRepo(repo).RunStdString(ctx)
		require.NoError(t, err)
		return strings.Fields(stdout)[1:]
	}
	rule.MergeQueue.MergeMethod, rule.EnableStatusCheck, rule.StatusCheckContexts = repo_model.MergeStyleSquash, true, []string{"ci"} // keeps the builds queued
	updateRule()
	require.NoError(t, git.ForceFastImport(ctx, repo, []git.FastImportCommit{{ // a base the head doesn't contain
		Ref: git.BranchPrefix + branch, Parent: git.BranchPrefix + repo.DefaultBranch,
		Files: []git.FastImportFile{{Path: "back-merge-base.txt", Content: "base"}},
	}}))
	defer func() { require.NoError(t, git.RemoveRef(ctx, repo, git.BranchPrefix+branch)) }()
	enqueuePull(t, backMerge, false)
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	require.Len(t, parents(), 1)

	rule.MergeQueue.BackMergeBranchPatterns, rule.RequiredApprovals = backMerge.HeadBranch, 1
	updateRule()
	enqueuePull(t, ordinary, false)
	require.NoError(t, processQueue(ctx, repo.ID, branch))                 // rebuilds the squash built before the pull request became a back-merge
	assertRemoved(t, ordinary, issues_model.MergeQueueRemovedNotMergeable) // lacks the required approval
	entry := unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{PullID: backMerge.ID})
	assert.Equal(t, []string{entry.BaseSHA, entry.HeadSHA}, parents())

	rule.MergeQueue.BackMergeBranchPatterns, rule.RequiredApprovals = "", 0
	updateRule()
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // and squashes it again once it no longer is one
	require.Len(t, parents(), 1)

	rule.MergeQueue.MergeMethod, rule.MergeQueue.BackMergeBranchPatterns = repo_model.MergeStyleRebaseMerge, backMerge.HeadBranch
	updateRule()
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	require.Equal(t, entry.HeadSHA, parents()[1])
	rule.MergeQueue.BackMergeBranchPatterns = ""
	updateRule()
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // a rebase-merge rebases the head, which a back-merge kept
	assert.NotEqual(t, entry.HeadSHA, parents()[1])

	// as it does a head that contains the base through a merge, like a back-merge branch
	run := func(cmd *gitcmd.Command) string {
		t.Helper()
		env := append(os.Environ(), "GIT_AUTHOR_NAME=Queue Test", "GIT_AUTHOR_EMAIL=queue@example.com", "GIT_COMMITTER_NAME=Queue Test", "GIT_COMMITTER_EMAIL=queue@example.com")
		stdout, _, err := cmd.WithRepo(repo).WithEnv(env).RunStdString(ctx)
		require.NoError(t, err)
		return strings.TrimSpace(stdout)
	}
	tree := run(gitcmd.NewCommand("rev-parse").AddDynamicArguments(entry.GroupHeadSHA + "^{tree}")) // the back-merge build merged the head into the base
	head := run(gitcmd.NewCommand("commit-tree").AddDynamicArguments(tree).AddArguments("-p").AddDynamicArguments(entry.HeadSHA).
		AddArguments("-p").AddDynamicArguments(entry.BaseSHA).AddArguments("-m", "merge the base"))
	for _, ref := range []string{backMerge.GetGitHeadRefName(), git.BranchPrefix + backMerge.HeadBranch} {
		require.NoError(t, git.UpdateRef(ctx, repo, ref, head))
		defer func() { require.NoError(t, git.UpdateRef(ctx, repo, ref, entry.HeadSHA)) }()
	}
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // drops the entry for its changed head
	rule.MergeQueue.BackMergeBranchPatterns = backMerge.HeadBranch
	updateRule()
	enqueuePull(t, backMerge, false)
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	require.Equal(t, head, parents()[1])
	rule.MergeQueue.BackMergeBranchPatterns = ""
	updateRule()
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	assert.NotEqual(t, head, parents()[1])
}

// prepareLandingWorkflowQueue queues a pull request on a branch whose rule asks the landing workflow, with hooks off.
func prepareLandingWorkflowQueue(t *testing.T, branch string) (*git_model.ProtectedBranch, *issues_model.PullRequest, *pull_model.MergeQueueEntry) {
	t.Helper()
	ctx := t.Context()
	t.Cleanup(test.MockVariableValue(&setting.Repository.PullRequest.DefaultDeleteBranchAfterMerge, false))
	t.Cleanup(test.MockVariableValue(&actions_service.EmitJobsIfReadyByRun, func(int64) error { return nil })) // cancelling a landing run emits nothing here
	rule, pr, _ := prepareQueuePulls(t, branch, 1)
	repo := rule.Repo
	rule.MergeQueue.TestNeutralFilePatterns = "package.json"
	rule.MergeQueue.LandingWorkflow = "version.yml"
	rule.MergeQueue.LandingTagPatterns = "v*"
	_, err := db.GetEngine(ctx).ID(rule.ID).Cols("config").Update(rule)
	require.NoError(t, err)
	run := func(cmd *gitcmd.Command) string {
		t.Helper()
		env := append(os.Environ(), "GIT_AUTHOR_NAME=Queue Test", "GIT_AUTHOR_EMAIL=queue@example.com", "GIT_COMMITTER_NAME=Queue Test", "GIT_COMMITTER_EMAIL=queue@example.com")
		stdout, _, err := cmd.WithRepo(repo).WithEnv(env).RunStdString(ctx)
		require.NoError(t, err)
		return strings.TrimSpace(stdout)
	}
	blob := run(gitcmd.NewCommand("hash-object", "-w", "--stdin").WithStdinBytes(`{"version":"1.0.0"}`))
	listing := run(gitcmd.NewCommand("ls-tree").AddDynamicArguments(repo.DefaultBranch)) + "\n100755 blob " + blob + "\tpackage.json\n"
	tree := run(gitcmd.NewCommand("mktree").WithStdinBytes(listing))
	base := run(gitcmd.NewCommand("commit-tree").AddDynamicArguments(tree).AddArguments("-p").AddDynamicArguments(repo.DefaultBranch).AddArguments("-m", "add an executable package.json"))
	require.NoError(t, git.UpdateRef(ctx, repo, git.BranchPrefix+branch, base))
	t.Cleanup(func() { require.NoError(t, git.RemoveRef(context.Background(), repo, git.BranchPrefix+branch)) })
	require.NoError(t, git.ManagedConfigSet(ctx, repo, "core.hooksPath", t.TempDir()))
	t.Cleanup(func() {
		require.NoError(t, gitcmd.NewCommand("config", "--unset", "core.hooksPath").WithRepo(repo).RunWithStderr(context.Background()))
	})
	enqueuePull(t, pr, false)
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // builds
	entry := unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{PullID: pr.ID})
	require.True(t, entry.IsBuilt())
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // prepares the landing on the tested group
	unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{BaseBranch: branch, CandidateSHA: entry.GroupHeadSHA})
	return rule, pr, entry
}

func TestProcessQueueLandingWorkflowCommit(t *testing.T) {
	ctx := t.Context()
	const branch = "queue-landing-commit"
	rule, pr, entry := prepareLandingWorkflowQueue(t, branch)
	repo := rule.Repo
	landing := unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{BaseBranch: branch})
	run := &actions_model.ActionRun{Index: 9001, RepoID: repo.ID, OwnerID: repo.OwnerID, WorkflowID: "version.yml", Event: webhook_module.HookEventMergeGroup, Status: actions_model.StatusRunning}
	require.NoError(t, db.Insert(ctx, run))
	attempt := &actions_model.ActionRunAttempt{RepoID: repo.ID, RunID: run.ID, Attempt: 1, Status: actions_model.StatusRunning}
	require.NoError(t, db.Insert(ctx, attempt))
	job := &actions_model.ActionRunJob{RunID: run.ID, RunAttemptID: attempt.ID, RepoID: repo.ID, Name: "version", Status: actions_model.StatusRunning}
	require.NoError(t, db.Insert(ctx, job))
	task := &actions_model.ActionTask{JobID: job.ID, RepoID: repo.ID, Status: actions_model.StatusRunning}
	require.NoError(t, db.Insert(ctx, task))
	landing.Outcome, landing.RunID, landing.Workflow, landing.Attempt = pull_model.MergeQueueLandingPending, job.RunID, "version.yml", 1
	landing.DeadlineUnix = timeutil.TimeStampNow().AddDuration(-time.Minute)
	require.NoError(t, pull_model.UpdateMergeQueueLandingCols(ctx, landing, "outcome", "run_id", "workflow", "attempt", "deadline_unix"))

	bump := &api.SubmitMergeQueueLandingOption{
		Message: "ci: version commit",
		Files:   []*api.MergeQueueLandingFile{{Path: "package.json", Content: `{"version":"1.0.1"}`}},
		Tags:    []*api.MergeQueueLandingTag{{Name: "v1.0.1", Message: "release"}},
	}
	reader := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	require.ErrorIs(t, SubmitLanding(ctx, reader, repo, landing.ID, bump), util.ErrPermissionDenied)
	require.ErrorIs(t, SubmitLanding(ctx, user_model.NewActionsUserWithTaskID(47), repo, landing.ID, bump), util.ErrPermissionDenied) // another run's task
	runner := user_model.NewActionsUserWithTaskID(task.ID)
	require.ErrorIs(t, SubmitLanding(ctx, runner, repo, landing.ID, bump), util.ErrInvalidArgument) // too late
	landing.DeadlineUnix = timeutil.TimeStampNow().AddDuration(time.Hour)
	require.NoError(t, pull_model.UpdateMergeQueueLandingCols(ctx, landing, "deadline_unix"))
	for _, invalid := range []*api.SubmitMergeQueueLandingOption{
		{Message: "readme", Files: []*api.MergeQueueLandingFile{{Path: "README.md", Content: "1.0.1"}}}, // not test-neutral
		{Message: "null", Files: []*api.MergeQueueLandingFile{nil}},
		{Message: "unchanged", Files: []*api.MergeQueueLandingFile{{Path: "package.json", Content: `{"version":"1.0.0"}`}}, Tags: bump.Tags},
		{Message: "nested", Files: bump.Files, Tags: []*api.MergeQueueLandingTag{{Name: "v1"}, {Name: "v1/a"}}},
	} {
		require.ErrorIs(t, SubmitLanding(ctx, runner, repo, landing.ID, invalid), util.ErrInvalidArgument, invalid.Message)
	}
	require.NoError(t, SubmitLanding(ctx, runner, repo, landing.ID, bump))
	require.NoError(t, SubmitLanding(ctx, runner, repo, landing.ID, bump)) // a retry after a lost response
	require.ErrorIs(t, SubmitLanding(ctx, runner, repo, landing.ID, &api.SubmitMergeQueueLandingOption{Skip: true}), util.ErrAlreadyExist)
	require.ErrorIs(t, SubmitLanding(ctx, runner, repo, landing.ID, &api.SubmitMergeQueueLandingOption{Skip: true, Tags: bump.Tags}), util.ErrInvalidArgument)
	landing = unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{ID: landing.ID, Outcome: pull_model.MergeQueueLandingCommit})
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // waits for the run to succeed
	unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{ID: entry.ID})
	attempt.Status = actions_model.StatusSuccess
	require.NoError(t, actions_model.UpdateRunAttempt(ctx, attempt, "status"))
	rerun := &actions_model.ActionRunAttempt{RepoID: repo.ID, RunID: run.ID, Attempt: 2, Status: actions_model.StatusRunning}
	require.NoError(t, db.Insert(ctx, rerun))
	run.LatestAttemptID = rerun.ID // a rerun after the result changes nothing
	_, err := db.GetEngine(ctx).ID(run.ID).Cols("latest_attempt_id").Update(run)
	require.NoError(t, err)
	mode, _, runErr := gitcmd.NewCommand("ls-tree").AddDynamicArguments(landing.LandingSHA, "package.json").WithRepo(repo).RunStdString(ctx)
	require.NoError(t, runErr)
	assert.True(t, strings.HasPrefix(mode, "100755 "), mode) // keeps the file executable

	require.NoError(t, processQueue(ctx, repo.ID, branch))
	head, err := git.GetBranchCommitID(ctx, repo, branch)
	require.NoError(t, err)
	assert.Equal(t, landing.LandingSHA, head)
	parent, err := git.GetFullCommitID(ctx, repo, head+"^")
	require.NoError(t, err)
	assert.Equal(t, entry.GroupHeadSHA, parent)
	tagged, err := git.GetFullCommitID(ctx, repo, "v1.0.1^{commit}")
	require.NoError(t, err)
	assert.Equal(t, head, tagged)
	unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pr.ID, HasMerged: true, MergedCommitID: entry.GroupHeadSHA})
	require.NoError(t, git.RemoveRef(ctx, repo, git.TagPrefix+"v1.0.1"))

	require.NoError(t, processQueue(ctx, repo.ID, branch)) // retires the finished landing
	unittest.AssertNotExistsBean(t, &pull_model.MergeQueueLanding{ID: landing.ID})
}

func TestProcessQueueLandingWorkflowFails(t *testing.T) {
	ctx := t.Context()
	const branch = "queue-landing-fails"
	rule, pr, entry := prepareLandingWorkflowQueue(t, branch)
	repo := rule.Repo
	landing := unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{BaseBranch: branch})
	setLanding := func(cols ...string) {
		t.Helper()
		require.NoError(t, pull_model.UpdateMergeQueueLandingCols(ctx, landing, cols...))
	}
	run := &actions_model.ActionRun{Index: 9001, RepoID: repo.ID, OwnerID: repo.OwnerID, WorkflowID: "version.yml", Event: webhook_module.HookEventMergeGroup, Status: actions_model.StatusSuccess}
	require.NoError(t, db.Insert(ctx, run))
	attempt := &actions_model.ActionRunAttempt{RepoID: repo.ID, RunID: run.ID, Attempt: 1, Status: actions_model.StatusSuccess, Stopped: timeutil.TimeStampNow()}
	require.NoError(t, db.Insert(ctx, attempt))
	landing.Outcome, landing.RunID, landing.RunAttemptID, landing.Workflow, landing.Attempt = pull_model.MergeQueueLandingSkip, run.ID, attempt.ID, "version.yml", 1
	landing.DeadlineUnix = attempt.Stopped - 1
	setLanding("outcome", "run_id", "run_attempt_id", "workflow", "attempt", "deadline_unix")
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // the run submitted in time, but finished late
	unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{ID: landing.ID, Outcome: pull_model.MergeQueueLandingPrepared, FailureReason: "the landing workflow timed out"})

	// a dispatch interrupted before recording its run leaves the run for the next pass to adopt
	landing.Outcome, landing.Attempt = pull_model.MergeQueueLandingDispatching, 2
	setLanding("outcome", "attempt")
	payload, err := json.Marshal(&api.MergeGroupPayload{Action: api.HookMergeGroupLandingRequested, MergeGroup: &api.MergeGroup{LandingID: landing.ID, LandingAttempt: 2}})
	require.NoError(t, err)
	orphan := &actions_model.ActionRun{
		Index: 9002, RepoID: repo.ID, OwnerID: repo.OwnerID, WorkflowID: "version.yml", Event: webhook_module.HookEventMergeGroup, EventPayload: string(payload),
		Ref: landing.Builds[0].Ref, CommitSHA: landing.CandidateSHA, Status: actions_model.StatusRunning,
	}
	require.NoError(t, db.Insert(ctx, orphan))
	require.NoError(t, processQueue(ctx, repo.ID, branch))
	landing = unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{ID: landing.ID, Outcome: pull_model.MergeQueueLandingPending, RunID: orphan.ID, Attempt: 2})
	landing.DeadlineUnix = timeutil.TimeStampNow().AddDuration(-time.Minute)
	setLanding("deadline_unix")
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // times out; the still running run is never adopted again
	unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{ID: landing.ID, Outcome: pull_model.MergeQueueLandingPrepared, Attempt: 2})

	rule.MergeQueue.LandingWorkflow = "replacement.yml"
	_, err = db.GetEngine(ctx).ID(rule.ID).Cols("config").Update(rule)
	require.NoError(t, err)
	require.NoError(t, processQueue(ctx, repo.ID, branch)) // the new workflow gets every attempt
	unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{ID: landing.ID, Outcome: pull_model.MergeQueueLandingPrepared, Attempt: 0})
	for range maxLandingAttempts { // the branch has no replacement.yml, so every attempt fails to start
		require.NoError(t, processQueue(ctx, repo.ID, branch))
	}
	unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueLanding{BaseBranch: branch, Outcome: pull_model.MergeQueueLandingFailed, Attempt: maxLandingAttempts})
	unittest.AssertExistsAndLoadBean(t, &pull_model.MergeQueueEntry{ID: entry.ID}) // never dequeued for it

	require.NoError(t, processQueue(ctx, repo.ID, branch))
	head, err := git.GetBranchCommitID(ctx, repo, branch)
	require.NoError(t, err)
	assert.Equal(t, entry.GroupHeadSHA, head)
	unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pr.ID, HasMerged: true})
	comment := unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: pr.IssueID, Type: issues_model.CommentTypeComment, PosterID: user_model.ActionsUserID})
	assert.Contains(t, comment.Content, "without a landing commit")
}
