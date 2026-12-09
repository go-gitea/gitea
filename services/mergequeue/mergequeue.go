// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mergequeue

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/commitstatus"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/private"
	"gitea.dev/modules/process"
	"gitea.dev/modules/queue"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	notify_service "gitea.dev/services/notify"
	pull_service "gitea.dev/services/pull"
	repo_service "gitea.dev/services/repository"

	"xorm.io/builder"
)

var branchQueue atomic.Pointer[queue.WorkerPoolQueue[pull_model.MergeQueueBranch]]

func Init() error {
	if ref := pull_model.MergeQueueRefPrefix() + "main"; !git.IsValidRefPattern(ref) {
		return fmt.Errorf("invalid [repository.pull-request] MERGE_QUEUE_BRANCH_PREFIX, %q is not a valid ref", ref)
	}
	notify_service.RegisterNotifier(&notifier{})
	pull_service.ScheduleMergeQueue = addToQueue
	pull_service.RemoveStackMergeQueueEntry = func(ctx context.Context, entry *pull_model.MergeQueueEntry, doer *user_model.User) error {
		repo, err := repo_model.GetRepositoryByID(ctx, entry.RepoID)
		if err != nil {
			return err
		}
		return removeEntry(ctx, repo, entry, nil, doer, issues_model.MergeQueueRemovedByUser)
	}
	worker := queue.CreateUniqueQueue(graceful.GetManager().ShutdownContext(), "merge_queue", handleBranches)
	if worker == nil {
		return errors.New("unable to create merge_queue queue")
	}
	branchQueue.Store(worker)
	go graceful.GetManager().RunWithCancel(worker)
	return nil
}

func CheckAllQueues(ctx context.Context) error {
	landings, err := pull_model.GetMergeQueueLandingBranches(ctx) // an interrupted pass can leave one on an emptied queue
	if err != nil {
		return err
	}
	for _, branch := range landings {
		addToQueue(branch.RepoID, branch.Branch)
	}
	return scheduleQueues(ctx, builder.NewCond())
}

func scheduleQueues(ctx context.Context, cond builder.Cond) error {
	branches, err := pull_model.GetMergeQueueBranches(ctx, cond)
	if err != nil {
		return err
	}
	for _, branch := range branches {
		addToQueue(branch.RepoID, branch.Branch)
	}
	return nil
}

func addToQueue(repoID int64, branch string) {
	worker := branchQueue.Load()
	if worker == nil {
		return
	}
	if err := worker.Push(pull_model.MergeQueueBranch{RepoID: repoID, Branch: branch}); err != nil && !errors.Is(err, queue.ErrAlreadyInQueue) {
		log.Error("Unable to push merge queue of repo %d branch %s: %v", repoID, branch, err)
	}
}

func handleBranches(items ...pull_model.MergeQueueBranch) []pull_model.MergeQueueBranch {
	for _, item := range items {
		handleBranch(item)
	}
	return nil
}

func handleBranch(item pull_model.MergeQueueBranch) {
	ctx, _, finished := process.GetManager().AddContext(graceful.GetManager().HammerContext(), fmt.Sprintf("merge queue of repo %d branch %s", item.RepoID, item.Branch))
	defer finished()
	err := globallock.LockAndDo(ctx, pull_model.MergeQueueLockKey(item.RepoID, item.Branch), func(ctx context.Context) error {
		return processQueue(ctx, item.RepoID, item.Branch)
	})
	if err != nil {
		log.Error("Merge queue of repo %d branch %s: %v", item.RepoID, item.Branch, err)
	}
}

type queueState struct {
	repo    *repo_model.Repository
	gitRepo *git.Repository
	rule    *git_model.ProtectedBranch
	branch  string
	entries []*QueueEntry
	landing *pull_model.MergeQueueLanding // left by an interrupted pass
}

func processQueue(ctx context.Context, repoID int64, branch string) error {
	rows, err := pull_model.GetMergeQueueEntries(ctx, repoID, branch)
	if err != nil {
		return err
	}
	landing, err := pull_model.GetMergeQueueLanding(ctx, repoID, branch)
	if err != nil || (len(rows) == 0 && landing == nil) {
		return err
	}
	repo, err := repo_model.GetRepositoryByID(ctx, repoID)
	if err != nil {
		return err
	}
	rule, err := git_model.GetFirstMatchProtectedBranchRule(ctx, repoID, branch)
	if err != nil {
		return err
	}
	gitRepo, closer, err := git.RepositoryFromContextOrOpen(ctx, repo)
	if err != nil {
		return err
	}
	defer closer.Close()
	entries, err := loadEntries(ctx, rows, repo)
	if err != nil {
		return err
	}
	if err := repo.LoadUnits(ctx); err != nil {
		return err
	}
	state := &queueState{repo: repo, gitRepo: gitRepo, rule: rule, branch: branch, entries: entries, landing: landing}
	if err := state.dropStaleEntries(ctx); err != nil { // completes a landing that reached the base
		return err
	}
	if landing != nil && !slices.ContainsFunc(state.entries, func(entry *QueueEntry) bool { return landing.Contains(entry.ID) }) {
		if !state.retireLanding(ctx, landing) {
			return nil // CheckAllQueues retries, as a new landing needs the row gone
		}
		state.landing = nil
	}
	if len(state.entries) == 0 {
		return nil
	}
	base, err := gitRepo.GetBranchCommitID(ctx, branch)
	if git.IsErrNotExist(err) {
		return state.removeEntries(ctx, issues_model.MergeQueueRemovedBaseDeleted, state.entries...)
	} else if err != nil {
		return err
	}
	if merged, err := state.mergeReadyEntries(ctx, base); err != nil || merged {
		return err // the base push schedules the next queue pass
	}
	return state.buildEntries(ctx, base)
}

func (s *queueState) dropStaleEntries(ctx context.Context) error {
	disabled := s.rule == nil || !s.rule.RequireMergeQueue || !s.repo.AllowsPulls(ctx)
	live := s.entries[:0]
	for _, entry := range s.entries {
		if err := entry.RestoreInterruptedMerge(ctx); err != nil {
			return err
		}
		pr := entry.PullRequest
		var reason issues_model.MergeQueueRemovalReason
		switch {
		case pr == nil:
			reason = issues_model.MergeQueueRemovedClosed
		case pr.HasMerged:
			landed := pr.MergedCommitID == entry.GroupHeadSHA
			if s.landing != nil && s.landing.Landed(entry.ID, pr.MergedCommitID) {
				landed = true
				if err := s.noteLandedWithoutCommit(ctx, entry); err != nil {
					return err // only database errors, which stall every queue pass anyway
				}
			}
			reason = util.Iif(landed, issues_model.MergeQueueRemovedMerged, issues_model.MergeQueueRemovedAlreadyMerged)
		case disabled:
			reason = issues_model.MergeQueueRemovedNotMergeable
		case entry.StackOperationID != 0:
			stale, err := entry.StackStaleReason(ctx)
			if err != nil {
				return err
			} else if reason = stale; reason == "" {
				live = append(live, entry)
				continue
			}
		case pr.BaseBranch != s.branch:
			reason = issues_model.MergeQueueRemovedBaseChanged
		case pr.Issue.IsClosed:
			reason = issues_model.MergeQueueRemovedClosed
		default:
			if err := pr.LoadHeadRepo(ctx); err != nil {
				return err
			}
			reason = issues_model.MergeQueueRemovedHeadChanged
			if pr.HeadRepo == nil {
				break
			}
			head, err := s.gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
			if err != nil && !git.IsErrNotExist(err) {
				return err
			} else if err == nil && head == entry.HeadSHA {
				live = append(live, entry)
				continue
			}
		}
		if err := s.removeEntries(ctx, reason, entry); err != nil {
			return err
		}
	}
	s.entries = live
	return nil
}

// validateChain returns the built entries that still chain onto base. The first entry may also sit on an earlier base
// that differs only in test-neutral files, as its tests still hold; it is rebuilt on base when it lands.
func (s *queueState) validateChain(ctx context.Context, base string) ([]*QueueEntry, error) {
	for i, entry := range s.entries {
		valid := entry.IsBuilt() && entry.GroupRef == pull_model.MergeQueueGroupRef(s.branch, entry.PullRequest.Index, entry.BaseSHA)
		if valid && entry.StackOperationID == 0 {
			var err error
			if valid, err = s.builtWithMethod(ctx, entry); err != nil {
				return nil, err
			}
		}
		if valid && entry.BaseSHA != base {
			valid = false
			if i == 0 { // later entries must chain onto the tested group ahead of them
				var err error
				if valid, err = s.testNeutral(ctx, entry.BaseSHA, base); err != nil {
					return nil, err
				}
			}
		}
		if !valid {
			return s.entries[:i], s.invalidateFrom(ctx, i)
		}
		base = entry.GroupHeadSHA
	}
	return s.entries, nil
}

// builtWithMethod reports whether the entry was built the way it lands now, since its pull request may have become or
// stopped being a back-merge after it was built. A back-merge build merges the unchanged head into the base.
func (s *queueState) builtWithMethod(ctx context.Context, entry *QueueEntry) (bool, error) {
	backMerge, method := pull_service.IsBackMerge(s.rule, entry.PullRequest), s.rule.MergeQueue.MergeMethod
	if !backMerge && !slices.Contains([]repo_model.MergeStyle{repo_model.MergeStyleSquash, repo_model.MergeStyleRebase, repo_model.MergeStyleRebaseMerge}, method) {
		return true, nil
	}
	commit, err := s.gitRepo.GetCommit(ctx, entry.GroupHeadSHA)
	if err != nil {
		return false, err
	}
	if commit.ParentCount() != 2 {
		return !backMerge, nil
	}
	if second, err := commit.ParentID(1); err != nil || second.String() != entry.HeadSHA {
		return !backMerge, err
	}
	if backMerge || method != repo_model.MergeStyleRebaseMerge {
		return backMerge, nil
	}
	// rebase-merge keeps only a head that already contains the base in a linear history
	head, err := s.gitRepo.GetCommit(ctx, entry.HeadSHA)
	if err != nil {
		return false, err
	}
	if contains, err := head.HasPreviousCommit(ctx, s.gitRepo, git.MustIDFromString(entry.BaseSHA)); err != nil || !contains {
		return false, err
	}
	merges, _, err := gitcmd.NewCommand("rev-list", "--merges", "-n", "1").AddDynamicArguments(entry.BaseSHA + ".." + entry.HeadSHA).WithRepo(s.repo).RunStdString(ctx)
	return err == nil && strings.TrimSpace(merges) == "", err
}

func (s *queueState) readyGroup(ctx context.Context, base string) ([]*QueueEntry, error) {
	built, err := s.validateChain(ctx, base)
	if err != nil || len(built) == 0 {
		return nil, err
	}
	required, err := pull_service.EffectiveRequiredContexts(ctx, s.repo, s.rule)
	if err != nil {
		return nil, err
	}
	required = pull_service.MergeQueueRequiredContexts(required)
	cfg := s.rule.MergeQueue
	timeout := time.Duration(cfg.CheckResponseTimeoutMinutes) * time.Minute
	headGreen := cfg.GroupingStrategy == git_model.MergeQueueGroupingHeadGreen
	var ready int
	type plannedRerun struct {
		index int
		runs  []runRerun
	}
	var reruns []plannedRerun
	awaiting, advances := make([]bool, len(built)), make([]bool, len(built))
	reasons := make([]issues_model.MergeQueueRemovalReason, len(built))
	for i, entry := range built {
		state := commitstatus.CommitStatusSuccess
		var statuses []*git_model.CommitStatus
		if s.rule.EnableStatusCheck || len(required) > 0 {
			if statuses, err = pull_service.GetLatestPullCommitStatuses(ctx, s.repo.ID, entry.GroupHeadSHA); err != nil {
				return nil, err
			}
			state = pull_service.MergeRequiredContextsCommitStatus(statuses, required)
		}
		nextState := pull_model.MergeQueueStateAwaitingChecks
		var reason issues_model.MergeQueueRemovalReason
		canAdvance := headGreen || i == ready
		switch {
		case state.IsSuccess():
			nextState = pull_model.MergeQueueStateMergeable
			if canAdvance && (!headGreen || i < cfg.MaxEntriesToMerge) {
				ready = i + 1
			}
		case state.IsFailure() || state.IsError():
			retry, err := s.planCheckRetry(ctx, entry, statuses, required)
			if err != nil {
				return nil, err
			}
			switch {
			case !retry.wait:
				reason = retry.reason
			case entry.ChecksStartedUnix.AddDuration(timeout) <= timeutil.TimeStampNow():
				reason = issues_model.MergeQueueRemovedChecksTimeout
			case len(retry.reruns) > 0:
				reruns = append(reruns, plannedRerun{i, retry.reruns})
			}
		case entry.ChecksStartedUnix.AddDuration(timeout) <= timeutil.TimeStampNow():
			reason = issues_model.MergeQueueRemovedChecksTimeout
		}
		awaiting[i], advances[i], reasons[i] = nextState == pull_model.MergeQueueStateAwaitingChecks && reason == "", canAdvance, reason
		if reason != "" {
			nextState = pull_model.MergeQueueStateUnmergeable
		}
		if entry.State != nextState {
			entry.State = nextState
			if err := pull_model.UpdateMergeQueueEntry(ctx, entry.MergeQueueEntry); err != nil {
				return nil, err
			}
		}
	}
	firstFailure := func() (failedAt int, failureReason issues_model.MergeQueueRemovalReason) {
		for i, reason := range reasons {
			if reason != "" {
				if failureReason == "" && advances[i] {
					failedAt, failureReason = i, reason
				}
			} else if headGreen && i < cfg.MaxEntriesToMerge {
				failureReason = "" // with HEADGREEN, a later passing entry covers an earlier failure
			}
		}
		return failedAt, failureReason
	}
	failedAt, failureReason := firstFailure()
	group := built[:min(ready, cfg.MaxEntriesToMerge)]
	rerunFailed := false
	for _, rerun := range reruns {
		i := rerun.index
		switch {
		case i < len(group), failureReason != "" && i > failedAt: // it lands, or the removal rebuilds it
		case headGreen && slices.Contains(awaiting[i+1:max(i+1, min(len(built), cfg.MaxEntriesToMerge))], true): // a later candidate may cover it
		default:
			failed, err := s.rerunFailedChecks(ctx, built[i], rerun.runs)
			if err != nil {
				return nil, err
			}
			if failed {
				reasons[i], rerunFailed = issues_model.MergeQueueRemovedChecksFailed, true
			}
		}
	}
	if rerunFailed {
		failedAt, failureReason = firstFailure() // a candidate whose retry can't start no longer covers an earlier failure
	}
	if failureReason != "" {
		return group, s.dropEntry(ctx, failedAt, failureReason)
	}
	return group, nil
}

func (s *queueState) invalidateFrom(ctx context.Context, index int) error {
	for _, entry := range s.entries[index:] {
		if !entry.IsBuilt() {
			continue
		}
		destroyGroup(ctx, s.repo, entry.Enqueuer, entry.MergeQueueEntry, "invalidated")
		entry.State = pull_model.MergeQueueStateQueued
		entry.BaseSHA, entry.GroupHeadSHA, entry.GroupRef, entry.ChecksStartedUnix = "", "", "", 0
		if err := pull_model.UpdateMergeQueueEntry(ctx, entry.MergeQueueEntry); err != nil {
			return err
		}
	}
	return nil
}

func (s *queueState) dropEntry(ctx context.Context, index int, reason issues_model.MergeQueueRemovalReason) error {
	if err := s.removeEntries(ctx, reason, s.entries[index]); err != nil {
		return err
	}
	s.entries = slices.Delete(s.entries, index, index+1)
	if err := s.invalidateFrom(ctx, index); err != nil {
		return err
	}
	addToQueue(s.repo.ID, s.branch)
	return nil
}

func (s *queueState) mergeReadyEntries(ctx context.Context, base string) (bool, error) {
	group, err := s.readyGroup(ctx, base)
	if err != nil || len(group) == 0 {
		return false, err
	}
	landingWorkflow := s.rule.MergeQueue.LandingWorkflow != ""
	prepared := group[0].BaseSHA != base || landingWorkflow // lands through a landing
	if prepared {
		frozen, err := s.landingGroup(ctx, group, base)
		if err != nil {
			return false, err
		}
		if prepared = frozen != nil && s.largeEnough(frozen); prepared {
			group = frozen
		}
	}
	if !s.largeEnough(group) {
		return false, nil
	}
	for i, entry := range group {
		if blocked, err := entry.IsBlocked(ctx, s.gitRepo, s.rule); err != nil {
			return false, err
		} else if blocked {
			return false, s.dropEntry(ctx, i, issues_model.MergeQueueRemovedNotMergeable)
		}
	}
	if !prepared && (group[0].BaseSHA != base || landingWorkflow) {
		return false, s.prepareLanding(ctx, group, base) // a later pass lands it, with everything the preparation may have outlasted reloaded
	}
	var push *pull_service.MergeQueueLandingPush
	if prepared {
		if landingWorkflow {
			if decided, err := s.awaitLandingWorkflow(ctx, group); err != nil || !decided {
				return false, err
			}
		}
		var allowed bool
		if push, allowed, err = s.landingPush(ctx, group, base); err != nil {
			return false, err
		} else if !allowed {
			return false, s.failLandingAttempt(ctx, "the branch rule no longer allows the landing commit or its tags")
		}
	}
	if err := pull_service.MergeQueuePullRequests(ctx, group, push); err != nil {
		if rejected, ok := errors.AsType[*git.ErrPushRejected](err); ok && !strings.Contains(rejected.Message, private.InternalServerConnectionError) {
			if push != nil && s.landing.Outcome == pull_model.MergeQueueLandingCommit {
				log.Warn("Merge queue landing %d rejected: %v", s.landing.ID, err) // pull requests see no hook output
				return false, s.failLandingAttempt(ctx, "the branch rejected the landing commit or its tags")
			}
			last := len(group) - 1
			log.Warn("Merge queue push of %-v rejected: %v", group[last].PullRequest, err)
			return false, s.dropEntry(ctx, last, issues_model.MergeQueueRemovedNotMergeable)
		}
		return false, err
	}
	for _, entry := range group {
		if !entry.PullRequest.HasMerged {
			continue
		}
		if push != nil {
			if err := s.noteLandedWithoutCommit(ctx, entry); err != nil {
				return true, err // the next pass recovers the landed entry and comments again
			}
		}
		if err := s.removeEntries(ctx, issues_model.MergeQueueRemovedMerged, entry); err != nil {
			return true, err
		}
	}
	return true, nil
}

// largeEnough reports whether a group meets the minimum size, or waited long enough for it.
func (s *queueState) largeEnough(group []*QueueEntry) bool {
	cfg := s.rule.MergeQueue
	cutoff := timeutil.TimeStampNow().AddDuration(-time.Duration(cfg.MinEntriesToMergeWaitMinutes) * time.Minute)
	return len(group) >= cfg.MinEntriesToMerge || slices.ContainsFunc(group, func(entry *QueueEntry) bool {
		return entry.CreatedUnix <= cutoff
	})
}

func (s *queueState) buildEntries(ctx context.Context, base string) error {
	building, scheduled := 0, false
	for _, entry := range s.entries {
		if !entry.IsBuilt() {
			if building >= s.rule.MergeQueue.MaxEntriesToBuild {
				break
			}
			reason, err := entry.CreateMergeQueueCommit(ctx, s.gitRepo, s.rule, base)
			if err != nil {
				return err
			} else if reason != "" {
				if err := s.removeEntries(ctx, reason, entry); err != nil {
					return err
				}
				addToQueue(s.repo.ID, s.branch)
				continue
			}
			entry.State, entry.ChecksStartedUnix = pull_model.MergeQueueStateAwaitingChecks, timeutil.TimeStampNow()
			if err := pull_model.UpdateMergeQueueEntry(ctx, entry.MergeQueueEntry); err != nil {
				return err
			}
			notify_service.MergeGroupChanged(ctx, entry.Enqueuer, s.repo, entry.MergeQueueEntry, api.HookMergeGroupChecksRequested, "")
			scheduled = true
		}
		if entry.State == pull_model.MergeQueueStateAwaitingChecks { // passed entries free their build slot while waiting for the minimum group size
			building++
		}
		base = entry.GroupHeadSHA
	}
	if scheduled {
		addToQueue(s.repo.ID, s.branch)
	}
	return nil
}

func destroyGroup(ctx context.Context, repo *repo_model.Repository, doer *user_model.User, entry *pull_model.MergeQueueEntry, reason string) {
	if err := git.RemoveRef(ctx, repo, entry.GroupRef); err != nil {
		log.Error("RemoveRef %s: %v", entry.GroupRef, err)
	}
	notify_service.MergeGroupChanged(ctx, doer, repo, entry, api.HookMergeGroupDestroyed, reason)
}

func (s *queueState) removeEntries(ctx context.Context, reason issues_model.MergeQueueRemovalReason, entries ...*QueueEntry) error {
	for _, entry := range entries {
		if err := removeEntry(ctx, s.repo, entry.MergeQueueEntry, entry.PullRequest, entry.Enqueuer, reason); err != nil {
			return err
		}
	}
	return nil
}

func removeEntry(ctx context.Context, repo *repo_model.Repository, entry *pull_model.MergeQueueEntry, pr *issues_model.PullRequest, doer *user_model.User, reason issues_model.MergeQueueRemovalReason) error {
	pulls, err := entryPulls(ctx, entry, pr)
	if err != nil {
		return err
	}
	deleted, err := db.WithTx2(ctx, func(ctx context.Context) (bool, error) {
		deleted, err := pull_model.DeleteMergeQueueEntry(ctx, entry)
		if err != nil || !deleted || reason == issues_model.MergeQueueRemovedMerged || reason == issues_model.MergeQueueRemovedAlreadyMerged {
			return deleted, err
		}
		for _, pr := range pulls {
			if _, err := issues_model.CreatePullRequestComment(ctx, issues_model.CommentTypePRRemovedFromMergeQueue, pr, doer, string(reason)); err != nil {
				return false, err
			}
		}
		return true, nil
	})
	if err != nil || !deleted {
		return err
	}
	if entry.IsBuilt() {
		destroyGroup(ctx, repo, doer, entry, util.Iif(reason == issues_model.MergeQueueRemovedMerged, "merged", "dequeued"))
	}
	for _, pr := range pulls {
		notify_service.PullRequestMergeQueueChanged(ctx, doer, pr, api.HookIssueDequeued, reason)
	}
	if entry.StackOperationID != 0 {
		pull_service.WakeStackOperation(entry.StackOperationID) // the stack operation confirms or reports the result and owns the layer branches
	} else if reason == issues_model.MergeQueueRemovedMerged {
		repo_service.DeleteBranchAfterMergeIfNeeded(ctx, doer, repo, pr, nil)
	}
	return nil
}

// entryPulls returns the pull requests an entry lands: the layers of a stack landing, or its own pull request.
func entryPulls(ctx context.Context, entry *pull_model.MergeQueueEntry, pr *issues_model.PullRequest) ([]*issues_model.PullRequest, error) {
	if entry.StackOperationID == 0 {
		if pr == nil {
			return nil, nil
		}
		return []*issues_model.PullRequest{pr}, nil
	}
	members, err := pull_model.GetMergeQueueMembers(ctx, entry.ID)
	if err != nil {
		return nil, err
	}
	pulls := make([]*issues_model.PullRequest, 0, len(members))
	for _, member := range members {
		pr, err := issues_model.GetPullRequestByID(ctx, member.PullID)
		if issues_model.IsErrPullRequestNotExist(err) {
			continue
		} else if err != nil {
			return nil, err
		}
		if err := pr.LoadIssue(ctx); err != nil {
			return nil, err
		}
		pulls = append(pulls, pr)
	}
	return pulls, nil
}
