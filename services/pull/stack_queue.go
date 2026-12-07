// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"errors"
	"fmt"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	notify_service "gitea.dev/services/notify"
)

// The merge queue service sets these, since it imports this package.
var (
	// ScheduleMergeQueue processes the merge queue of a branch.
	ScheduleMergeQueue = func(repoID int64, branch string) {}
	// RemoveStackMergeQueueEntry removes a stack landing from the merge queue; the caller holds the queue lock.
	RemoveStackMergeQueueEntry = func(ctx context.Context, entry *pull_model.MergeQueueEntry, doer *user_model.User) error { return nil }
)

// stackQueueRule returns the trunk's protection rule when landing goes through its merge queue.
func stackQueueRule(ctx context.Context, repoID int64, trunk string) (*git_model.ProtectedBranch, error) {
	rule, err := git_model.GetFirstMatchProtectedBranchRule(ctx, repoID, trunk)
	if err != nil || rule == nil || !rule.RequireMergeQueue {
		return nil, err
	}
	return rule, nil
}

// StackQueueLandingStyle returns the merge style a stack lands with through its trunk's merge queue, or empty when
// the trunk requires no queue.
func StackQueueLandingStyle(ctx context.Context, stack *issues_model.PullRequestStack) (repo_model.MergeStyle, error) {
	rule, err := stackQueueRule(ctx, stack.RepoID, stack.TrunkBranch)
	if err != nil || rule == nil {
		return "", err
	}
	return rule.MergeQueue.MergeMethod, nil
}

func checkStackQueueStyle(rule *git_model.ProtectedBranch, style repo_model.MergeStyle) error {
	if !git.DefaultFeatures().SupportGitMergeTree {
		return util.ErrorWrap(util.ErrUnprocessableContent, "landing a stack through the merge queue requires Git 2.40 or later")
	}
	method := rule.MergeQueue.MergeMethod
	if method != repo_model.MergeStyleMerge && method != repo_model.MergeStyleSquash {
		return util.ErrorWrap(util.ErrUnprocessableContent, "the trunk's merge queue merges with %q, which cannot land stacks", method)
	}
	if style != method {
		return util.ErrorWrap(util.ErrUnprocessableContent, "the trunk's merge queue lands stacks with %q", method)
	}
	return nil
}

// stackLayersChained reports whether each layer contains the layer below. Unlike direct landing, the bottom layer
// may lag the trunk, since the queue tests the layers merged onto it.
func stackLayersChained(ctx context.Context, repo *repo_model.Repository, mode string, layers []*stackLayerJournal) (bool, error) {
	for i := 1; i < len(layers); i++ {
		parent := layers[i-1].ExpectedHead
		if mode != issues_model.StackModeMerge && layers[i].OldParent != parent {
			return false, nil
		}
		// a recorded boundary alone is not enough: the upper layer's squash is built from the lower head's content
		if contained, err := stackAncestor(ctx, repo, parent, layers[i].ExpectedHead); err != nil || !contained {
			return false, err
		}
	}
	return true, nil
}

// enqueueStackLanding queues the selected layers as one merge queue entry on the top layer's pull request, and parks
// the operation in the same transaction, so a restart never queues a landing that was removed from the queue again.
func enqueueStackLanding(ctx context.Context, op *issues_model.StackOperation, journal *stackJournal, stack *issues_model.PullRequestStack, repo *repo_model.Repository, rule *git_model.ProtectedBranch, batch []*stackLayerJournal, actor *user_model.User) error {
	style := repo_model.MergeStyle(op.MergeStyle)
	if err := checkStackQueueStyle(rule, style); err != nil {
		return err
	}
	perm, err := access_model.GetDoerRepoPermission(ctx, repo, actor)
	if err != nil {
		return err
	}
	batchCtx := withStackLandingBatch(ctx, batch)
	target := &Target{Repo: repo, Branch: stack.TrunkBranch}
	pulls := make([]*issues_model.PullRequest, len(batch))
	members := make([]*pull_model.MergeQueueMember, len(batch))
	for i, layer := range batch {
		if pulls[i], err = issues_model.GetPullRequestByID(ctx, layer.PullID); err != nil {
			return err
		}
		if err := validateStackOperation(ctx, pulls[i], op.ID, actor.ID); err != nil {
			return err
		}
		if err := CheckPullMergeable(batchCtx, actor, &perm, pulls[i], MergeCheckTypeGeneral, style, false, target); err != nil {
			return fmt.Errorf("#%d: %w", pulls[i].Index, err)
		}
		members[i] = &pull_model.MergeQueueMember{PullID: layer.PullID, Position: layer.Position, HeadSHA: layer.ExpectedHead, ParentSHA: layer.OldParent}
	}
	top := batch[len(batch)-1]
	entry := &pull_model.MergeQueueEntry{
		RepoID: repo.ID, BaseBranch: stack.TrunkBranch, PullID: top.PullID, EnqueuerID: actor.ID,
		HeadSHA: top.ExpectedHead, State: pull_model.MergeQueueStateQueued, StackOperationID: op.ID,
	}
	landingJournal := op.JournalJSON
	for _, layer := range batch {
		layer.Phase = "queued"
	}
	journal.Stage, op.State = "queued", "waiting"
	version := op.Version
	added := false
	err = globallock.LockAndDo(ctx, pull_model.MergeQueueLockKey(repo.ID, stack.TrunkBranch), func(ctx context.Context) error {
		return db.WithTx(ctx, func(ctx context.Context) error {
			for _, member := range members {
				if queued, err := pull_model.GetMergeQueueEntryByPullID(ctx, member.PullID); err != nil {
					return err
				} else if queued != nil {
					return pull_model.ErrAlreadyInMergeQueue
				}
			}
			if err := saveStackJournal(ctx, op, journal); err != nil {
				return err
			}
			if err := pull_model.InsertStackMergeQueueEntry(ctx, entry, members); err != nil {
				return err
			}
			for _, pr := range pulls {
				if _, err := issues_model.CreatePullRequestComment(ctx, issues_model.CommentTypePRAddedToMergeQueue, pr, actor, ""); err != nil {
					return err
				}
			}
			added = true
			return nil
		})
	})
	if err != nil {
		for _, layer := range batch {
			layer.Phase = "ready"
		}
		journal.Stage, op.JournalJSON, op.Version = "land", landingJournal, version // the transaction rolled the saved journal back
		return err
	}
	if added {
		for _, pr := range pulls {
			notify_service.PullRequestMergeQueueChanged(ctx, actor, pr, api.HookIssueEnqueued, "")
		}
	}
	ScheduleMergeQueue(repo.ID, stack.TrunkBranch)
	return nil
}

// awaitStackQueue reports whether the queued layers are still in the merge queue. Once they left it, it moves the
// journal to confirm the layers the queue landed, or back to landing with the queue's removal reason.
func awaitStackQueue(ctx context.Context, op *issues_model.StackOperation, journal *stackJournal, repo *repo_model.Repository, trunk string) (bool, error) {
	if entry, err := pull_model.GetMergeQueueEntryByStackOperation(ctx, op.ID); err != nil || entry != nil {
		return entry != nil, err
	}
	var queued []*stackLayerJournal
	for _, layer := range remainingStackLayers(journal) {
		if layer.Phase == "queued" {
			queued = append(queued, layer)
		}
	}
	if len(queued) == 0 {
		return false, issues_model.ErrInvalidStack
	}
	landed := 0
	for _, layer := range queued {
		if ok, err := adoptStackQueueLanding(ctx, layer, repo, trunk); err != nil {
			return false, err
		} else if !ok {
			break // only a landed prefix is confirmed; a layer merged outside the queue leaves the rest to land again
		}
		landed++
	}
	var reason string
	if landed == 0 { // before the layers leave the queued phase, so a failed lookup is retried
		var err error
		if reason, err = stackQueueRemovalReason(ctx, queued[len(queued)-1].PullID); err != nil {
			return false, err
		}
	}
	for _, layer := range queued[landed:] {
		layer.Phase, layer.LandingBaseSHA, layer.MergeCandidateSHA = "ready", "", ""
	}
	if landed > 0 {
		for _, layer := range queued[:landed] {
			layer.Phase = "merging"
		}
		journal.Stage = "confirm"
		return false, nil
	}
	journal.Stage = "land"
	if reason == string(issues_model.MergeQueueRemovedConflict) {
		journal.Stage = "restack" // updating the layers onto the trunk surfaces the conflict on them
	}
	if err := saveStackJournal(ctx, op, journal); err != nil {
		return false, err
	}
	return false, errStackQueueRemoved{reason: reason}
}

// adoptStackQueueLanding reports whether the queue landed a layer and records the commit it landed as.
func adoptStackQueueLanding(ctx context.Context, layer *stackLayerJournal, repo *repo_model.Repository, trunk string) (bool, error) {
	pr, err := issues_model.GetPullRequestByID(ctx, layer.PullID)
	if err != nil || pr.MergedCommitID == "" {
		return false, err
	}
	if !pr.HasMerged { // intent left by an interrupted push counts only once its commit reached the trunk
		if reached, err := git.IsCommitInBranch(ctx, repo, pr.MergedCommitID, trunk); err != nil || !reached {
			return false, err
		}
	}
	layer.LandingBaseSHA, layer.MergeCandidateSHA = pr.MergedBaseCommitID, pr.MergedCommitID
	return true, nil
}

type errStackQueueRemoved struct{ reason string }

func (err errStackQueueRemoved) Error() string {
	if err.reason == "" {
		return "the merge queue removed the stack landing"
	}
	return "the merge queue removed the stack landing: " + err.reason
}

func (err errStackQueueRemoved) Unwrap() error {
	return util.ErrInvalidArgument
}

func stackQueueRemovalReason(ctx context.Context, pullID int64) (string, error) {
	pr, err := issues_model.GetPullRequestByID(ctx, pullID)
	if err != nil {
		return "", err
	}
	comments, err := issues_model.FindComments(ctx, &issues_model.FindCommentsOptions{IssueID: pr.IssueID, Type: issues_model.CommentTypePRRemovedFromMergeQueue})
	if err != nil || len(comments) == 0 {
		return "", err
	}
	return comments[len(comments)-1].Content, nil
}

// cancelStackQueue finishes a cancellation under the merge queue lock, so the queue cannot merge the layers meanwhile,
// then removes the landing from the queue.
func cancelStackQueue(ctx context.Context, op *issues_model.StackOperation, doer *user_model.User, cancel func(context.Context) error) error {
	entry, err := pull_model.GetMergeQueueEntryByStackOperation(ctx, op.ID)
	if err != nil {
		return err
	}
	cancelQueued := func(ctx context.Context) error {
		if err := adoptStackQueueIntents(ctx, op); err != nil {
			return err
		}
		if err := cancel(ctx); err != nil || entry == nil {
			return err
		}
		if entry, err = pull_model.GetMergeQueueEntryByStackOperation(ctx, op.ID); err != nil || entry == nil {
			return err
		}
		return RemoveStackMergeQueueEntry(ctx, entry, doer) // the queue would also drop it as the operation is inactive
	}
	if entry == nil {
		return cancelQueued(ctx)
	}
	repoID, branch := entry.RepoID, entry.BaseBranch // cancelQueued clears entry when the queue removed it meanwhile
	if err := globallock.LockAndDo(ctx, pull_model.MergeQueueLockKey(repoID, branch), cancelQueued); err != nil {
		return err
	}
	ScheduleMergeQueue(repoID, branch)
	return nil
}

// adoptStackQueueIntents records the commits the queue intended to land the queued layers as, so reconciliation
// finds a published queue push whose merge records were interrupted.
func adoptStackQueueIntents(ctx context.Context, op *issues_model.StackOperation) error {
	journal := new(stackJournal)
	if err := json.Unmarshal([]byte(op.JournalJSON), journal); err != nil {
		return err
	}
	if journal.Stage != "queued" {
		return nil
	}
	adopted := false
	for _, layer := range remainingStackLayers(journal) {
		if layer.Phase != "queued" {
			continue
		}
		pr, err := issues_model.GetPullRequestByID(ctx, layer.PullID)
		if err != nil {
			return err
		}
		if pr.MergedCommitID != "" {
			layer.LandingBaseSHA, layer.MergeCandidateSHA = pr.MergedBaseCommitID, pr.MergedCommitID
			adopted = true
		}
	}
	if !adopted {
		return nil
	}
	return saveStackJournal(ctx, op, journal)
}

// WakeStackOperation resumes an operation waiting on the merge queue.
func WakeStackOperation(id int64) {
	enqueueStackOperation(id)
}

// StackStaleReason returns why a stack landing can no longer merge, or empty while it still can.
func (entry *MergeQueueEntry) StackStaleReason(ctx context.Context) (issues_model.MergeQueueRemovalReason, error) {
	op, err := issues_model.GetStackOperation(ctx, entry.StackOperationID)
	if errors.Is(err, util.ErrNotExist) {
		return issues_model.MergeQueueRemovedByUser, nil
	} else if err != nil {
		return "", err
	}
	stack, err := issues_model.GetStackByID(ctx, op.StackID)
	if errors.Is(err, util.ErrNotExist) {
		return issues_model.MergeQueueRemovedByUser, nil
	} else if err != nil {
		return "", err
	}
	if stack.ActiveOperationID != op.ID {
		return issues_model.MergeQueueRemovedByUser, nil
	}
	if stack.TrunkBranch != entry.BaseBranch {
		return issues_model.MergeQueueRemovedBaseChanged, nil
	}
	for _, member := range entry.Members {
		pr := member.PullRequest
		switch {
		case pr == nil:
			return issues_model.MergeQueueRemovedClosed, nil
		case pr.HasMerged:
			return issues_model.MergeQueueRemovedAlreadyMerged, nil
		case pr.Issue.IsClosed:
			return issues_model.MergeQueueRemovedClosed, nil
		}
		baseRepo := pr.BaseRepo
		if baseRepo == nil || baseRepo.ID != pr.BaseRepoID { // the queue loads the top layer with the trunk's repository
			if baseRepo, err = repo_model.GetRepositoryByID(ctx, pr.BaseRepoID); err != nil {
				return "", err
			}
		}
		head, err := git.GetFullCommitID(ctx, baseRepo, pr.GetGitHeadRefName()) // an upper layer may target a branch in a fork
		if err != nil && !git.IsErrNotExist(err) {
			return "", err
		} else if err != nil || head != member.HeadSHA {
			return issues_model.MergeQueueRemovedHeadChanged, nil
		}
	}
	return "", nil
}

func (entry *MergeQueueEntry) buildStackMergeQueueCommit(ctx context.Context, style repo_model.MergeStyle, base, ref, memberRefPrefix string) (*MergeQueueBuild, issues_model.MergeQueueRemovalReason, error) {
	op, err := issues_model.GetStackOperation(ctx, entry.StackOperationID)
	if err != nil {
		return nil, "", err
	}
	if repo_model.MergeStyle(op.MergeStyle) != style { // the rule changed after the stack was queued
		return nil, issues_model.MergeQueueRemovedNotMergeable, nil
	}
	build := &MergeQueueBuild{BaseSHA: base, Ref: ref, Members: make([]MergeQueueMemberBuild, len(entry.Members))}
	for i, member := range entry.Members {
		lowerHead := ""
		if i > 0 {
			lowerHead = entry.Members[i-1].HeadSHA
		}
		memberBuild, reason, err := entry.mergeStackQueueMember(ctx, member, style, base, lowerHead, fmt.Sprintf("%s%d", memberRefPrefix, member.PullID))
		if err != nil || reason != "" {
			return nil, reason, err
		}
		build.Members[i], base = memberBuild, memberBuild.CandidateSHA
	}
	if err := git.UpdateRef(ctx, entry.PullRequest.BaseRepo, ref, base); err != nil {
		return nil, "", fmt.Errorf("buildStackMergeQueueCommit: update %s: %w", ref, err)
	}
	build.HeadSHA = base
	return build, "", nil
}

func (entry *MergeQueueEntry) mergeStackQueueMember(ctx context.Context, member *MergeQueueMember, style repo_model.MergeStyle, base, lowerHead, ref string) (MergeQueueMemberBuild, issues_model.MergeQueueRemovalReason, error) {
	pr := member.PullRequest
	mergeCtx, cancel, err := createTemporaryRepoForMerge(ctx, pr, entry.Enqueuer, member.HeadSHA, &Target{Repo: entry.PullRequest.BaseRepo, Branch: entry.BaseBranch, baseCommit: base})
	if IsErrSHADoesNotMatch(err) {
		return MergeQueueMemberBuild{}, issues_model.MergeQueueRemovedHeadChanged, nil
	} else if err != nil {
		return MergeQueueMemberBuild{}, "", err
	}
	defer cancel()
	memberBase, candidate, err := mergeStackLayerCandidate(mergeCtx, member.HeadSHA, lowerHead, style)
	if reason := mergeQueueBuildFailure(pr, err); reason != "" {
		return MergeQueueMemberBuild{}, reason, nil
	} else if err != nil {
		return MergeQueueMemberBuild{}, "", err
	}
	if setting.LFS.StartServer {
		if err := LFSPush(ctx, mergeCtx.tmpRepo, candidate, base, pr); err != nil {
			return MergeQueueMemberBuild{}, "", err
		}
	}
	if err := storeStackLayerCandidate(mergeCtx, candidate, ref); err != nil {
		return MergeQueueMemberBuild{}, "", err
	}
	return MergeQueueMemberBuild{BaseSHA: memberBase, CandidateSHA: candidate}, "", nil
}

// restoreInterruptedStackMerge completes the merge records of layers whose queue push reached the trunk.
func (entry *MergeQueueEntry) restoreInterruptedStackMerge(ctx context.Context) error {
	if err := entry.LoadMembers(ctx); err != nil {
		return err
	}
	for _, member := range entry.Members {
		if pr := member.PullRequest; pr == nil || pr.HasMerged || pr.Issue.IsClosed || pr.MergedCommitID == "" {
			continue
		}
		err := globallock.LockAndDo(ctx, getPullWorkingLockKey(member.PullID), func(ctx context.Context) error {
			pr, err := issues_model.GetPullRequestByID(ctx, member.PullID)
			if err != nil {
				return err
			}
			if !pr.HasMerged {
				if merged, err := hasPullRequestCommitBeenMerged(ctx, pr); err != nil || !merged {
					return err
				}
				if pr.HasMerged, err = MarkAsMerged(ctx, pr, pr.MergedCommitID, pr.MergedUnix, entry.Enqueuer, pr.Status); err != nil {
					return err
				}
			}
			if err := pr.LoadIssue(ctx); err != nil {
				return err
			}
			member.PullRequest = pr
			if pr.ID == entry.PullID {
				pr.BaseRepo = entry.PullRequest.BaseRepo
				entry.PullRequest = pr
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
