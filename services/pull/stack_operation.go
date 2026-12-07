// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/json"
	"gitea.dev/modules/log"
	"gitea.dev/modules/queue"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

type StackOperationOptions struct {
	StackID          int64
	ExpectedRevision int64
	ThroughPosition  int
	Kind             string
	MergeStyle       repo_model.MergeStyle
}

type stackJournal struct {
	Stage  string               `json:"stage"`
	Layers []*stackLayerJournal `json:"layers"`
}

var stackOperationQueue *queue.WorkerPoolQueue[int64]

func stackActorPermission(ctx context.Context, stack *issues_model.PullRequestStack, actor *user_model.User, kind string) error {
	if actor == nil {
		return ErrNoPermissionToMerge
	}
	if kind != "land" {
		if err := checkStackManagement(ctx, actor, stack); err != nil {
			return err
		}
		return checkStackMemberRead(ctx, actor, stack.ID)
	}
	repo, err := repo_model.GetRepositoryByID(ctx, stack.RepoID)
	if err != nil {
		return err
	}
	if repo.IsArchived || repo.IsMirror {
		return errors.New("stack operations require a writable, unarchived repository")
	}
	perm, err := access_model.GetDoerRepoPermission(ctx, repo, actor)
	if err != nil {
		return err
	}
	allowed, err := isUserAllowedToMergeInRepoBranch(ctx, repo.ID, stack.TrunkBranch, perm, actor)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrNoPermissionToMerge
	}
	return checkStackMemberRead(ctx, actor, stack.ID)
}

func CanOperateStack(ctx context.Context, actor *user_model.User, stack *issues_model.PullRequestStack, kind string) (bool, error) {
	if err := stackActorPermission(ctx, stack, actor, kind); err != nil {
		if errors.Is(err, util.ErrPermissionDenied) || errors.Is(err, ErrNoPermissionToMerge) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// StackLandingStyles lists the merge styles that keep a stack's remaining layers valid.
func StackLandingStyles(mode string) []repo_model.MergeStyle {
	if mode == issues_model.StackModeMerge {
		// A rebase replays merge commits, so its result cannot be reconciled with the layers above.
		return []repo_model.MergeStyle{repo_model.MergeStyleMerge, repo_model.MergeStyleSquash, repo_model.MergeStyleFastForwardOnly}
	}
	return []repo_model.MergeStyle{repo_model.MergeStyleMerge, repo_model.MergeStyleSquash, repo_model.MergeStyleRebase}
}

func StartStackOperation(ctx context.Context, actor *user_model.User, opts StackOperationOptions) (*issues_model.StackOperation, error) {
	if opts.Kind != "land" && opts.Kind != "rebase" && opts.Kind != "update" {
		return nil, fmt.Errorf("unknown stack operation %q", opts.Kind)
	}
	stack, err := issues_model.GetStackByID(ctx, opts.StackID)
	if err != nil {
		return nil, err
	}
	if opts.Kind == "rebase" && stack.Mode == issues_model.StackModeMerge {
		return nil, errors.New("merge-mode stacks update by merging")
	}
	if opts.Kind == "update" && stack.Mode != issues_model.StackModeMerge {
		return nil, errors.New("rebase-mode stacks update by rebasing")
	}
	if opts.Kind == "land" && !slices.Contains(StackLandingStyles(stack.Mode), opts.MergeStyle) {
		return nil, fmt.Errorf("%s-mode stacks cannot land with %q", stack.Mode, opts.MergeStyle)
	}
	if err := stackActorPermission(ctx, stack, actor, opts.Kind); err != nil {
		return nil, err
	}
	repo, err := repo_model.GetRepositoryByID(ctx, stack.RepoID)
	if err != nil {
		return nil, err
	}
	prUnit, err := repo.GetUnit(ctx, unit.TypePullRequests)
	if err != nil {
		return nil, err
	}
	var queueRule *git_model.ProtectedBranch
	if opts.Kind == "land" {
		if !prUnit.PullRequestsConfig().IsMergeStyleAllowed(opts.MergeStyle) {
			return nil, ErrInvalidMergeStyle{ID: repo.ID, Style: opts.MergeStyle}
		}
		if queueRule, err = stackQueueRule(ctx, repo.ID, stack.TrunkBranch); err != nil {
			return nil, err
		} else if queueRule != nil {
			if err := checkStackQueueStyle(queueRule, opts.MergeStyle); err != nil {
				return nil, err
			}
		}
	}
	if opts.Kind == "rebase" && !prUnit.PullRequestsConfig().AllowRebaseUpdate {
		return nil, errors.New("server rebase updates are disabled for this repository")
	}
	entries, err := issues_model.GetStackEntries(ctx, stack.ID)
	if err != nil {
		return nil, err
	}
	journal := &stackJournal{Stage: "restack"}
	if queueRule != nil {
		journal.Stage = "land" // the queue tests the layers merged onto the trunk, so they need no update first
	}
	for _, entry := range entries {
		pr, err := issues_model.GetPullRequestByID(ctx, entry.PullRequestID)
		if err != nil {
			return nil, err
		}
		if pr.HasMerged {
			continue
		}
		if err := pr.LoadIssue(ctx); err != nil {
			return nil, err
		}
		if pr.Issue.IsClosed {
			return nil, ErrIsClosed
		}
		if err := pr.LoadHeadRepo(ctx); err != nil {
			return nil, err
		}
		head, err := git.GetFullCommitID(ctx, pr.HeadRepo, git.BranchPrefix+pr.HeadBranch)
		if err != nil {
			return nil, err
		}
		journal.Layers = append(journal.Layers, &stackLayerJournal{EntryID: entry.ID, PullID: pr.ID, Position: entry.Position, HeadRepoID: pr.HeadRepoID, LandingRepoID: stack.RepoID, LandingBranch: stack.TrunkBranch, HeadBranch: pr.HeadBranch, ExpectedHead: head, OldParent: entry.OldParentSHA, Phase: "ready"})
	}
	if len(journal.Layers) == 0 {
		return nil, ErrHasMerged
	}
	if opts.ThroughPosition == 0 {
		opts.ThroughPosition = journal.Layers[0].Position
	}
	if opts.ThroughPosition < journal.Layers[0].Position || opts.ThroughPosition > journal.Layers[len(journal.Layers)-1].Position {
		return nil, errors.New("selected prefix is outside the open stack")
	}
	op := &issues_model.StackOperation{StackID: stack.ID, ActorID: actor.ID, ExpectedRevision: opts.ExpectedRevision, Kind: opts.Kind, MergeStyle: string(opts.MergeStyle), ThroughPosition: opts.ThroughPosition, State: "queued"}
	data, err := json.Marshal(journal)
	if err != nil {
		return nil, err
	}
	op.JournalJSON = string(data)
	boundaries := make(map[int64]string, len(journal.Layers))
	for _, layer := range journal.Layers {
		boundaries[layer.EntryID] = layer.OldParent
	}
	if err := issues_model.CreateStackOperationFromBoundaries(ctx, op, boundaries); err != nil {
		return nil, err
	}
	enqueueStackOperation(op.ID)
	return op, nil
}

func saveStackJournal(ctx context.Context, op *issues_model.StackOperation, journal *stackJournal) error {
	data, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	op.JournalJSON = string(data)
	return issues_model.SaveStackOperation(ctx, op)
}

func remainingStackLayers(journal *stackJournal) []*stackLayerJournal {
	for i, layer := range journal.Layers {
		if layer.Phase != "landed" {
			return journal.Layers[i:]
		}
	}
	return nil
}

func stackMergeFailedBeforePublication(err error) bool {
	for _, known := range []error{ErrNoPermissionToMerge, ErrNotReadyToMerge, ErrIsClosed, ErrIsWorkInProgress, ErrNotMergeableState, ErrDependenciesLeft, ErrHeadCommitsNotAllVerified, ErrPullRequestStacked} {
		if errors.Is(err, known) {
			return true
		}
	}
	return IsErrSHADoesNotMatch(err) || IsErrRebaseConflicts(err) || IsErrMergeConflicts(err) || IsErrInvalidMergeStyle(err) || IsErrMergeUnrelatedHistories(err) || git.IsErrPushOutOfDate(err)
}

func recordStackLayer(ctx context.Context, op *issues_model.StackOperation, layer *stackLayerJournal, landed bool) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		stack, err := issues_model.GetStackByID(ctx, op.StackID)
		if err != nil {
			return err
		}
		if stack.ActiveOperationID != op.ID || stack.Revision != op.ExpectedRevision {
			return issues_model.ErrStackRevision
		}
		entry := &issues_model.StackEntry{HeadSHA: layer.ExpectedHead, OldParentSHA: layer.OldParent, LandedCommitSHA: layer.LandedSHA}
		cols := []string{"head_sha", "old_parent_sha"}
		if landed {
			cols = append(cols, "landed_commit_sha")
		}
		_, err = db.GetEngine(ctx).Where("id = ? AND stack_id = ?", layer.EntryID, op.StackID).Cols(cols...).Update(entry)
		if err != nil {
			return err
		}
		entry.PullRequestID = layer.PullID
		if !landed {
			return pinStackEntry(ctx, stack, entry)
		}
		return nil
	})
}

func checkStackLayerHeads(ctx context.Context, journal *stackJournal) error {
	for _, layer := range remainingStackLayers(journal) {
		source, err := stackLayerSource(ctx, layer)
		if err != nil {
			return err
		}
		actual, err := git.GetFullCommitID(ctx, source, git.BranchPrefix+layer.HeadBranch)
		if err != nil {
			return err
		}
		expected := layer.ExpectedHead
		if layer.Phase == "published" {
			expected = layer.NewHead
		}
		if layer.Phase == "publishing" && actual == layer.NewHead {
			continue
		}
		if actual != expected {
			return ErrSHADoesNotMatch{GivenSHA: expected, CurrentSHA: actual}
		}
	}
	return nil
}

func executeStackOperation(ctx context.Context, op *issues_model.StackOperation) error {
	stack, err := issues_model.GetStackByID(ctx, op.StackID)
	if err != nil {
		return err
	}
	if stack.ActiveOperationID != op.ID || stack.Revision != op.ExpectedRevision {
		return issues_model.ErrStackRevision
	}
	actor, err := user_model.GetUserByID(ctx, op.ActorID)
	if err != nil {
		return err
	}
	if err := stackActorPermission(ctx, stack, actor, op.Kind); err != nil {
		return err
	}
	repo, err := repo_model.GetRepositoryByID(ctx, stack.RepoID)
	if err != nil {
		return err
	}
	journal := new(stackJournal)
	if err := json.Unmarshal([]byte(op.JournalJSON), journal); err != nil {
		return err
	}
	for _, layer := range journal.Layers {
		pr, err := issues_model.GetPullRequestByID(ctx, layer.PullID)
		if err != nil {
			return err
		}
		if layer.HeadRepoID == 0 {
			if pr.HeadRepoID != stack.RepoID || pr.BaseRepoID != stack.RepoID {
				return issues_model.ErrStackRevision
			}
			layer.HeadRepoID, layer.LandingRepoID, layer.LandingBranch = pr.HeadRepoID, stack.RepoID, stack.TrunkBranch
		}
		if layer.HeadRepoID != pr.HeadRepoID || layer.LandingRepoID != stack.RepoID || layer.LandingBranch != stack.TrunkBranch {
			return issues_model.ErrStackRevision
		}
	}
	op.State, op.LastError = "running", ""
	if err := saveStackJournal(ctx, op, journal); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		actor, err = user_model.GetUserByID(ctx, op.ActorID)
		if err != nil {
			return err
		}
		if err := stackActorPermission(ctx, stack, actor, op.Kind); err != nil {
			return err
		}
		layers := remainingStackLayers(journal)
		if journal.Stage != "confirm" && journal.Stage != "finish" && journal.Stage != "queued" { // the merge queue drops a landing whose heads moved
			if err := checkStackLayerHeads(ctx, journal); err != nil {
				return err
			}
		}
		switch journal.Stage {
		case "restack":
			if len(layers) == 0 {
				journal.Stage = "finish"
				break
			}
			trunk, err := git.GetFullCommitID(ctx, repo, git.BranchPrefix+stack.TrunkBranch)
			if err != nil {
				return err
			}
			if stack.Mode == issues_model.StackModeMerge {
				var landed []*issues_model.StackEntry
				if landed, err = getLandedStackEntries(ctx, stack.ID); err != nil {
					return err
				}
				err = buildStackUpdate(ctx, op, layers, landed, stack.TrunkBranch, trunk, actor)
			} else {
				err = buildStackRebase(ctx, op, layers, trunk, actor)
			}
			if err != nil {
				return err
			}
			journal.Stage = "publish"
		case "publish":
			for _, layer := range layers {
				if layer.Phase == "published" {
					continue
				}
				layer.Phase = "publishing"
				if err := saveStackJournal(ctx, op, journal); err != nil {
					return err
				}
				if err := publishStackLayer(ctx, op, layer, actor, stack.Mode); err != nil {
					return err
				}
				layer.Phase = "published"
				if err := saveStackJournal(ctx, op, journal); err != nil {
					return err
				}
			}
			for _, layer := range layers {
				layer.ExpectedHead, layer.OldParent, layer.Phase = layer.NewHead, layer.NewParent, "ready"
				if err := recordStackLayer(ctx, op, layer, false); err != nil {
					return err
				}
			}
			if len(layers) > 0 {
				first, err := issues_model.GetPullRequestByID(ctx, layers[0].PullID)
				if err != nil {
					return err
				}
				if err := first.LoadIssue(ctx); err != nil {
					return err
				}
				if first.BaseRepoID == stack.RepoID && first.BaseBranch != stack.TrunkBranch {
					if err := changeTargetBranchForStack(ctx, first, actor, stack.TrunkBranch, op.ID); err != nil {
						return err
					}
				}
			}
			journal.Stage = "land"
			if op.Kind != "land" || len(layers) == 0 || layers[0].Position > op.ThroughPosition {
				journal.Stage = "finish"
			}
		case "land":
			if len(layers) == 0 {
				journal.Stage = "finish"
				break
			}
			layer := layers[0]
			pr, err := issues_model.GetPullRequestByID(ctx, layer.PullID)
			if err != nil {
				return err
			}
			if err := pr.LoadIssue(ctx); err != nil {
				return err
			}
			if err := pr.LoadBaseRepo(ctx); err != nil {
				return err
			}
			if pr.BaseRepoID == stack.RepoID && pr.BaseBranch != stack.TrunkBranch {
				if err := changeTargetBranchForStack(ctx, pr, actor, stack.TrunkBranch, op.ID); err != nil {
					return err
				}
				pr, err = issues_model.GetPullRequestByID(ctx, layer.PullID)
				if err != nil {
					return err
				}
				if err := pr.LoadBaseRepo(ctx); err != nil {
					return err
				}
			}
			if pr.HasMerged && pr.MergedCommitID != "" {
				layer.Phase, journal.Stage = "merging", "confirm"
				break
			}
			trunk, err := git.GetFullCommitID(ctx, repo, git.BranchPrefix+stack.TrunkBranch)
			if err != nil {
				return err
			}
			batch := layers
			for i, candidate := range layers {
				if candidate.Position > op.ThroughPosition {
					batch = layers[:i]
					break
				}
			}
			if len(batch) == 0 {
				journal.Stage = "finish"
				break
			}
			if queueRule, err := stackQueueRule(ctx, repo.ID, stack.TrunkBranch); err != nil {
				return err
			} else if queueRule != nil {
				chained, err := stackLayersChained(ctx, repo, stack.Mode, batch)
				if err != nil {
					return err
				}
				if !chained {
					journal.Stage = "restack"
					break
				}
				return enqueueStackLanding(ctx, op, journal, stack, repo, queueRule, batch, actor)
			}
			ready, err := stackLayersReady(ctx, repo, stack.Mode, trunk, batch)
			if err != nil {
				return err
			}
			if !ready {
				journal.Stage = "restack"
				break
			}
			mergeErr := landStackLayers(ctx, op, journal, batch, trunk, &Target{Repo: repo, Branch: stack.TrunkBranch}, actor)
			confirmed, err := issues_model.GetPullRequestByID(ctx, layer.PullID)
			if err != nil {
				return err
			}
			if !confirmed.HasMerged || confirmed.MergedCommitID == "" {
				if journal.Stage != "confirm" || stackMergeFailedBeforePublication(mergeErr) {
					for _, unpublished := range batch {
						unpublished.Phase, unpublished.LandingBaseSHA, unpublished.MergeCandidateSHA = "ready", "", ""
					}
					journal.Stage = "land"
					if err := saveStackJournal(ctx, op, journal); err != nil {
						return err
					}
					return mergeErr
				}
				return fmt.Errorf("landing result requires reconciliation; no merge will be repeated automatically: %v", mergeErr)
			}
			continue
		case "queued":
			waiting, err := awaitStackQueue(ctx, op, journal, repo, stack.TrunkBranch)
			if _, removed := errors.AsType[errStackQueueRemoved](err); removed {
				return err
			} else if err != nil {
				log.Error("stack operation %d: check the merge queue: %v", op.ID, err)
				waiting = true // stay parked: the queue wakes the operation once, when the landing leaves it
			}
			if waiting {
				op.State = "waiting"
				return saveStackJournal(ctx, op, journal)
			}
		case "confirm":
			if len(layers) == 0 {
				return issues_model.ErrInvalidStack
			}
			layer := layers[0]
			pr, err := issues_model.GetPullRequestByID(ctx, layer.PullID)
			if err != nil {
				return err
			}
			merged, err := reconcileStackMerge(ctx, layer, pr, actor)
			if err != nil {
				return err
			}
			if !merged {
				if layer.LandingBaseSHA == "" {
					return errors.New("waiting for the recorded merge result; inspect the PR and complete merge reconciliation before retrying")
				}
				for _, unpublished := range stackMergingLayers(journal) {
					unpublished.Phase, unpublished.LandingBaseSHA, unpublished.MergeCandidateSHA = "ready", "", ""
				}
				journal.Stage = "land"
				break
			}
			mergedRepo, mergedBranch, err := pr.GetMergedTarget(ctx)
			if err != nil {
				return err
			}
			if mergedRepo.ID != stack.RepoID || mergedBranch != stack.TrunkBranch {
				return issues_model.ErrInvalidStack
			}
			layer.LandedSHA, layer.Phase = pr.MergedCommitID, "landed"
			if err := recordStackLayer(ctx, op, layer, true); err != nil {
				return err
			}
			op.Completed++
			journal.Stage = "restack"
			if next := remainingStackLayers(journal); len(next) > 0 && next[0].Phase == "merging" {
				journal.Stage = "confirm" // the same push published the layer above
			}
		case "finish":
			op.State = "completed"
			if err := issues_model.FinishStackOperation(ctx, op); err != nil {
				return err
			}
			cleanupStackCandidates(ctx, repo, op.ID)
			pruneStackMirrors(ctx, stack, actor.ID)
			return nil

		default:
			return fmt.Errorf("unknown persisted stack stage %q", journal.Stage)
		}
		if err := saveStackJournal(ctx, op, journal); err != nil {
			return err
		}
	}
}

func getLandedStackEntries(ctx context.Context, stackID int64) ([]*issues_model.StackEntry, error) {
	entries, err := issues_model.GetStackEntries(ctx, stackID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(entries, func(entry *issues_model.StackEntry) bool { return entry.LandedCommitSHA == "" }), nil
}

func cleanupStackCandidates(ctx context.Context, repo *repo_model.Repository, operationID int64) {
	repositories := map[int64]*repo_model.Repository{repo.ID: repo}
	op, err := issues_model.GetStackOperation(ctx, operationID)
	if err != nil {
		log.Warn("load completed stack operation %d: %v", operationID, err)
		return
	}
	entries, err := issues_model.GetStackEntries(ctx, op.StackID)
	if err != nil {
		log.Warn("load completed stack entries %d: %v", op.StackID, err)
		return
	}
	for _, entry := range entries {
		pr, err := issues_model.GetPullRequestByID(ctx, entry.PullRequestID)
		if err != nil {
			log.Warn("load completed stack pull %d: %v", entry.PullRequestID, err)
			continue
		}
		if repositories[pr.HeadRepoID] != nil {
			continue
		}
		if err := pr.LoadHeadRepo(ctx); err != nil {
			log.Warn("load completed stack source %d: %v", pr.HeadRepoID, err)
			continue
		}
		if pr.HeadRepo != nil {
			repositories[pr.HeadRepoID] = pr.HeadRepo
		}
	}
	for _, source := range repositories {
		cleanupStackCandidateRefs(ctx, source, operationID)
	}
}

func cleanupStackCandidateRefs(ctx context.Context, repo *repo_model.Repository, operationID int64) {
	refs, _, err := gitcmd.NewCommand("for-each-ref", "--format=%(refname)").AddDynamicArguments(fmt.Sprintf("refs/stack-operations/%d/", operationID)).WithRepo(repo).RunStdString(ctx)
	if err != nil {
		log.Warn("list completed stack operation %d candidate refs: %v", operationID, err)
		return
	}
	for ref := range strings.FieldsSeq(refs) {
		if err := gitcmd.NewCommand("update-ref", "-d").AddDynamicArguments(ref).WithRepo(repo).Run(ctx); err != nil {
			log.Warn("remove completed stack candidate %s: %v", ref, err)
		}
	}
}

func enqueueStackOperation(id int64) {
	if stackOperationQueue == nil {
		return
	}
	if err := stackOperationQueue.Push(id); err != nil && !errors.Is(err, queue.ErrAlreadyInQueue) {
		log.Error("queue stack operation %d: %v", id, err)
	}
}

func runStackOperation(ctx context.Context, id int64) {
	err := globallock.LockAndDo(ctx, fmt.Sprintf("stack-operation:%d", id), func(ctx context.Context) error {
		op, err := issues_model.GetStackOperation(ctx, id)
		if err != nil {
			return err
		}
		if op.State == "cancelling" {
			stack, err := issues_model.GetStackByID(ctx, op.StackID)
			if err != nil {
				return err
			}
			repo, err := repo_model.GetRepositoryByID(ctx, stack.RepoID)
			if err != nil {
				return err
			}
			_, actor, err := user_model.GetPossibleUserByID(ctx, op.ActorID)
			if err != nil {
				return err
			}
			if err := cancelStackQueue(ctx, op, actor, func(ctx context.Context) error {
				return reconcileStackCancellation(ctx, op, actor)
			}); err != nil {
				return err
			}
			cleanupStackCandidates(ctx, repo, op.ID)
			return nil
		}
		if op.State != "queued" && op.State != "running" && op.State != "waiting" {
			return nil
		}
		if err = executeStackOperation(ctx, op); err == nil {
			return nil
		}
		if errors.Is(err, issues_model.ErrStackRevision) {
			return err
		}
		op.State, op.LastError = "blocked", err.Error()
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			op.State = "queued"
		}
		if errors.Is(err, ErrNotReadyToMerge) || errors.Is(err, ErrNotMergeableState) {
			op.State = "waiting"
		}
		return issues_model.SaveStackOperation(ctx, op)
	})
	if err != nil {
		log.Error("stack operation %d: %v", id, err)
	}
}

func ResumeStackOperation(ctx context.Context, actor *user_model.User, id int64) error {
	op, err := issues_model.GetStackOperation(ctx, id)
	if err != nil {
		return err
	}
	stack, err := issues_model.GetStackByID(ctx, op.StackID)
	if err != nil {
		return err
	}
	if stack.ActiveOperationID != op.ID {
		return issues_model.ErrStackRevision
	}
	if err := stackActorPermission(ctx, stack, actor, op.Kind); err != nil {
		return err
	}
	if actor.ID != op.ActorID {
		return ErrNoPermissionToMerge
	}
	if op.State != "blocked" && op.State != "waiting" {
		return issues_model.ErrStackRevision
	}
	journal := new(stackJournal)
	if err := json.Unmarshal([]byte(op.JournalJSON), journal); err != nil {
		return err
	}
	if stack.Mode == issues_model.StackModeMerge {
		if err := adoptFastForwardedStackHeads(ctx, journal); err != nil {
			return err
		}
	}
	op.State = "queued"
	if err := saveStackJournal(ctx, op, journal); err != nil {
		return err
	}
	enqueueStackOperation(op.ID)
	return nil
}

// adoptFastForwardedStackHeads accepts layer pushes that only add commits, such as a locally resolved merge.
func adoptFastForwardedStackHeads(ctx context.Context, journal *stackJournal) error {
	if journal.Stage != "restack" && journal.Stage != "land" {
		return nil // other stages hold candidates built from the recorded heads
	}
	for _, layer := range remainingStackLayers(journal) {
		if layer.Phase != "ready" {
			continue
		}
		repo, err := stackLayerSource(ctx, layer)
		if err != nil {
			return err
		}
		head, err := git.GetFullCommitID(ctx, repo, git.BranchPrefix+layer.HeadBranch)
		if err != nil {
			return err
		}
		if head == layer.ExpectedHead {
			continue
		}
		forward, err := stackAncestor(ctx, repo, layer.ExpectedHead, head)
		if err != nil {
			return err
		}
		if forward {
			layer.ExpectedHead = head
		}
	}
	return nil
}

func CancelStackOperation(ctx context.Context, actor *user_model.User, id int64) error {
	locked, err := globallock.TryLockAndDo(ctx, fmt.Sprintf("stack-operation:%d", id), func(ctx context.Context) error {
		return cancelStackOperation(ctx, actor, id)
	})
	if err != nil {
		return err
	}
	if !locked {
		return issues_model.ErrStackRevision
	}
	return nil
}

func cancelStackOperation(ctx context.Context, actor *user_model.User, id int64) error {
	op, err := issues_model.GetStackOperation(ctx, id)
	if err != nil {
		return err
	}
	stack, err := issues_model.GetStackByID(ctx, op.StackID)
	if err != nil {
		return err
	}
	if stack.ActiveOperationID != op.ID {
		return issues_model.ErrStackRevision
	}
	if err := stackActorPermission(ctx, stack, actor, op.Kind); err != nil {
		return err
	}
	repo, err := repo_model.GetRepositoryByID(ctx, stack.RepoID)
	if err != nil {
		return err
	}
	if err := cancelStackQueue(ctx, op, actor, func(ctx context.Context) error {
		return reconcileStackCancellation(ctx, op, actor)
	}); err != nil {
		return err
	}
	cleanupStackCandidates(ctx, repo, op.ID)
	return nil
}

func WakeStackOperationForPull(ctx context.Context, pullID int64) {
	stack, err := issues_model.GetPullRequestStack(ctx, pullID)
	if err != nil || stack == nil || stack.ActiveOperationID == 0 {
		return
	}
	enqueueStackOperation(stack.ActiveOperationID)
}

func InitStackOperations() error {
	queueSettings, err := setting.GetQueueSettings(setting.CfgProvider, "stack_operation")
	if err != nil {
		return err
	}
	if queueSettings.Type == "immediate" || queueSettings.Type == "dummy" {
		queueSettings.Type = "channel" // Git hooks must never execute the operation recursively.
	}
	stackOperationQueue, err = queue.NewWorkerPoolQueueWithContext(graceful.GetManager().ShutdownContext(), "stack_operation", queueSettings, func(ids ...int64) []int64 {
		for _, id := range ids {
			runStackOperation(graceful.GetManager().HammerContext(), id)
		}
		return nil
	}, true)
	if err != nil {
		return err
	}
	queue.GetManager().AddManagedQueue(stackOperationQueue)
	go graceful.GetManager().RunWithCancel(stackOperationQueue)
	ops, err := issues_model.GetActiveStackOperations(graceful.GetManager().HammerContext())
	if err != nil {
		return err
	}
	for _, op := range ops {
		enqueueStackOperation(op.ID)
	}
	return nil
}
