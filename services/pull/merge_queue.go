// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"errors"
	"fmt"
	"strings"

	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/log"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	issue_service "gitea.dev/services/issue"
)

func MergesThroughQueue(ctx context.Context, pb *git_model.ProtectedBranch, repo *repo_model.Repository, doer *user_model.User, force bool) bool {
	return pb != nil && pb.RequireMergeQueue && !(force && git_model.CanBypassBranchProtection(ctx, pb, doer, access_model.IsUserRepoAdmin(ctx, repo, doer)))
}

// IsBackMerge reports whether the pull request lands through its base branch's merge queue as a back-merge: with a
// merge commit, which keeps the ancestry the next back-merge needs, and without reviews, since its changes were
// reviewed on the branch they come from.
func IsBackMerge(pb *git_model.ProtectedBranch, pr *issues_model.PullRequest) bool {
	return pb != nil && pb.RequireMergeQueue && pb.RepoID == pr.BaseRepoID && pb.Match(pr.BaseBranch) &&
		pr.HeadRepoID == pr.BaseRepoID && pr.Flow == issues_model.PullRequestFlowGithub && pb.MergeQueue.IsBackMergeBranch(pr.HeadBranch)
}

// MergeQueueMethod returns the merge style the base branch's merge queue lands the pull request with.
func MergeQueueMethod(pb *git_model.ProtectedBranch, pr *issues_model.PullRequest) repo_model.MergeStyle {
	return util.Iif(IsBackMerge(pb, pr), repo_model.MergeStyleMerge, pb.MergeQueue.MergeMethod)
}

type MergeQueueEntry struct {
	*pull_model.MergeQueueEntry
	Position    int
	PullRequest *issues_model.PullRequest
	Enqueuer    *user_model.User
	Members     []*MergeQueueMember // the layers of a stack landing, bottom first, ending with PullRequest
}

type MergeQueueMember struct {
	*pull_model.MergeQueueMember
	PullRequest *issues_model.PullRequest
}

// LoadMembers loads the layers of a stack landing; an ordinary entry has none.
func (entry *MergeQueueEntry) LoadMembers(ctx context.Context) error {
	if entry.StackOperationID == 0 || entry.Members != nil {
		return nil
	}
	rows, err := pull_model.GetMergeQueueMembers(ctx, entry.ID)
	if err != nil {
		return err
	}
	members := make([]*MergeQueueMember, len(rows))
	for i, row := range rows {
		pr := entry.PullRequest
		if pr == nil || pr.ID != row.PullID {
			if pr, err = issues_model.GetPullRequestByID(ctx, row.PullID); issues_model.IsErrPullRequestNotExist(err) {
				members[i] = &MergeQueueMember{MergeQueueMember: row} // the queue drops the entry
				continue
			} else if err != nil {
				return err
			}
			if err := pr.LoadIssue(ctx); err != nil {
				return err
			}
			if err := pr.LoadBaseRepo(ctx); err != nil {
				return err
			}
		}
		members[i] = &MergeQueueMember{MergeQueueMember: row, PullRequest: pr}
	}
	entry.Members = members
	return nil
}

// Pulls returns the pull requests that land with the entry, bottom first.
func (entry *MergeQueueEntry) Pulls() []*issues_model.PullRequest {
	if entry.StackOperationID == 0 {
		return []*issues_model.PullRequest{entry.PullRequest}
	}
	pulls := make([]*issues_model.PullRequest, len(entry.Members))
	for i, member := range entry.Members {
		pulls[i] = member.PullRequest
	}
	return pulls
}

func (entry *MergeQueueEntry) RestoreInterruptedMerge(ctx context.Context) error {
	if entry.StackOperationID != 0 {
		return entry.restoreInterruptedStackMerge(ctx)
	}
	pr := entry.PullRequest
	if pr == nil || pr.HasMerged || pr.Issue.IsClosed || pr.MergedCommitID == "" {
		return nil
	}
	return globallock.LockAndDo(ctx, getPullWorkingLockKey(entry.PullID), func(ctx context.Context) error {
		pr, err := issues_model.GetPullRequestByID(ctx, entry.PullID)
		if err != nil {
			return err
		}
		if !pr.HasMerged {
			if merged, err := restoreInterruptedMerge(ctx, pr); err != nil || !merged {
				return err
			}
		}
		entry.PullRequest = pr
		return pr.LoadIssue(ctx)
	})
}

func (entry *MergeQueueEntry) IsBlocked(ctx context.Context, gitRepo *git.Repository, rule *git_model.ProtectedBranch) (bool, error) {
	if entry.Enqueuer.IsGhost() || !entry.Enqueuer.IsActive || entry.Enqueuer.ProhibitLogin {
		return true, nil
	}
	pr := entry.PullRequest
	perm, err := access_model.GetIndividualUserRepoPermission(ctx, pr.BaseRepo, entry.Enqueuer)
	if err != nil {
		return false, err
	}
	if !git_model.IsUserMergeWhitelisted(ctx, rule, entry.Enqueuer.ID, perm) {
		return true, nil
	}
	for _, pr := range entry.Pulls() {
		if noDeps, err := issues_model.IssueNoDependenciesLeft(ctx, pr.Issue); err != nil || !noDeps {
			return !noDeps, err
		}
		if pr.IsWorkInProgress(ctx) {
			return true, nil
		}
		if IsBackMerge(rule, pr) {
			continue
		}
		if checkPullReviews(ctx, rule, pr) != nil || !issue_service.HasAllRequiredCodeownerReviews(ctx, rule, pr) {
			return true, nil
		}
	}
	if !entry.IsBuilt() {
		return false, nil
	}
	_, err = CheckFileProtection(ctx, gitRepo, entry.BaseBranch, entry.BaseSHA, entry.GroupHeadSHA, rule.GetProtectedFilePatterns(), 1, nil) // the final push skips this check when the last enqueuer can bypass protection
	if IsErrFilePathProtected(err) {
		return true, nil
	}
	return false, err
}

// mergeQueueBuildFailure returns why a failed merge removes the pull request from the queue, or empty for other errors.
func mergeQueueBuildFailure(pr *issues_model.PullRequest, err error) issues_model.MergeQueueRemovalReason {
	switch {
	case err == nil:
		return ""
	case IsErrMergeConflicts(err) || IsErrRebaseConflicts(err) || IsErrMergeUnrelatedHistories(err):
		return issues_model.MergeQueueRemovedConflict
	case gitcmd.IsErrorExitCode(err, 1) || errors.Is(err, util.ErrInvalidArgument):
		log.Error("Merge queue build of %-v failed: %v", pr, err)
		return issues_model.MergeQueueRemovedNotMergeable
	}
	return ""
}

type (
	MergeQueueBuild       = pull_model.MergeQueueBuild
	MergeQueueMemberBuild = pull_model.MergeQueueMemberBuild
)

func (entry *MergeQueueEntry) CreateMergeQueueCommit(ctx context.Context, gitRepo *git.Repository, rule *git_model.ProtectedBranch, base string) (issues_model.MergeQueueRemovalReason, error) {
	if blocked, err := entry.IsBlocked(ctx, gitRepo, rule); err != nil {
		return "", err
	} else if blocked {
		return issues_model.MergeQueueRemovedNotMergeable, nil
	}
	ref := pull_model.MergeQueueGroupRef(entry.BaseBranch, entry.PullRequest.Index, base)
	build, reason, err := entry.buildMergeQueueCommit(ctx, gitRepo, entry.Method(rule), base, ref, fmt.Sprintf("refs/stack-operations/%d/queue-", entry.StackOperationID))
	if err != nil || reason != "" {
		return reason, err
	}
	for i, member := range entry.Members {
		member.BaseSHA, member.CandidateSHA = build.Members[i].BaseSHA, build.Members[i].CandidateSHA
		if err := pull_model.UpdateMergeQueueMember(ctx, member.MergeQueueMember); err != nil {
			return "", err
		}
	}
	entry.BaseSHA, entry.GroupHeadSHA, entry.GroupRef = base, build.HeadSHA, ref
	return "", nil
}

// Method returns the merge style the entry lands with; a stack lands with its trunk's.
func (entry *MergeQueueEntry) Method(rule *git_model.ProtectedBranch) repo_model.MergeStyle {
	if entry.StackOperationID != 0 {
		return rule.MergeQueue.MergeMethod
	}
	return MergeQueueMethod(rule, entry.PullRequest)
}

// RebuildMergeQueueGroup rebuilds tested entries on a base that moved since they were built, keeping the commits under
// refPrefix. When an entry no longer builds, it returns that entry's index and why, and no builds.
func RebuildMergeQueueGroup(ctx context.Context, gitRepo *git.Repository, rule *git_model.ProtectedBranch, entries []*MergeQueueEntry, base, refPrefix string) ([]*MergeQueueBuild, int, issues_model.MergeQueueRemovalReason, error) {
	builds := make([]*MergeQueueBuild, len(entries))
	for i, entry := range entries {
		method := entry.Method(rule)
		build, reason, err := entry.buildMergeQueueCommit(ctx, gitRepo, method, base, fmt.Sprintf("%sgroup-%d", refPrefix, entry.ID), refPrefix+"pr-")
		if err != nil || reason != "" {
			return nil, i, reason, err
		}
		build.Method = string(method)
		builds[i], base = build, build.HeadSHA
	}
	return builds, -1, "", nil
}

// buildMergeQueueCommit builds the entry on base into ref; stack layers keep their commits in refs named by
// memberRefPrefix and the pull request ID.
func (entry *MergeQueueEntry) buildMergeQueueCommit(ctx context.Context, gitRepo *git.Repository, mergeStyle repo_model.MergeStyle, base, ref, memberRefPrefix string) (*MergeQueueBuild, issues_model.MergeQueueRemovalReason, error) {
	if entry.StackOperationID != 0 {
		return entry.buildStackMergeQueueCommit(ctx, mergeStyle, base, ref, memberRefPrefix)
	}
	pr := entry.PullRequest
	message, body, err := GetDefaultMergeMessage(ctx, gitRepo, pr, mergeStyle)
	if err != nil {
		return nil, "", err
	}
	if mergeStyle == repo_model.MergeStyleSquash {
		squashCommitMessages, err := GetSquashMergeCommitMessages(ctx, pr)
		if err != nil {
			return nil, "", err
		}
		body = git.CommitMessageMerge(squashCommitMessages, body)
	}
	if body != "" {
		message += "\n\n" + body
	}

	mergeCtx, cancel, err := createTemporaryRepoForMerge(ctx, pr, entry.Enqueuer, entry.HeadSHA, &Target{Repo: pr.BaseRepo, Branch: pr.BaseBranch, baseCommit: base})
	if IsErrSHADoesNotMatch(err) {
		return nil, issues_model.MergeQueueRemovedHeadChanged, nil
	} else if err != nil {
		return nil, "", err
	}
	defer cancel()
	if err := doMergeStyle(mergeCtx, mergeStyle, message); err != nil {
		if reason := mergeQueueBuildFailure(pr, err); reason != "" {
			return nil, reason, nil
		}
		return nil, "", err
	}
	commitID, err := git.GetFullCommitID(ctx, mergeCtx.tmpRepo, tmpRepoBaseBranch)
	if err != nil {
		return nil, "", fmt.Errorf("buildMergeQueueCommit: %w", err)
	}
	if setting.LFS.StartServer {
		if err := LFSPush(ctx, mergeCtx.tmpRepo, commitID, base, pr); err != nil {
			return nil, "", err
		}
	}
	if err := git.FetchRemoteCommitUpdateRef(ctx, pr.BaseRepo, mergeCtx.tmpRepo, git.BranchPrefix+tmpRepoBaseBranch, ref); err != nil {
		return nil, "", fmt.Errorf("buildMergeQueueCommit: fetch into %s: %w", ref, err)
	}
	return &MergeQueueBuild{BaseSHA: base, HeadSHA: commitID, Ref: ref}, "", nil
}

func MergeQueueRequiredContexts(required []string) []string {
	adapted := make([]string, len(required))
	for i, name := range required {
		if prefix, event, _ := strings.CutLast(name, " "); event == "(pull_request)" || event == "(pull_request_target)" || event == "(push)" {
			name = prefix + " (merge_group)"
		}
		adapted[i] = name
	}
	return adapted
}

// queuedLanding is one pull request that an entry lands, with the commit it lands as.
type queuedLanding struct {
	entry                                     *MergeQueueEntry
	pr                                        *issues_model.PullRequest
	headSHA, baseSHA, candidateSHA, mergeBase string
}

// landings returns the pull requests the entry lands, as the tested build or as build when it was rebuilt.
func (entry *MergeQueueEntry) landings(build *MergeQueueBuild) []queuedLanding {
	if entry.StackOperationID == 0 {
		baseSHA, candidateSHA := entry.BaseSHA, entry.GroupHeadSHA
		if build != nil {
			baseSHA, candidateSHA = build.BaseSHA, build.HeadSHA
		}
		return []queuedLanding{{entry: entry, pr: entry.PullRequest, headSHA: entry.HeadSHA, baseSHA: baseSHA, candidateSHA: candidateSHA}}
	}
	landings := make([]queuedLanding, len(entry.Members))
	for i, member := range entry.Members {
		baseSHA, candidateSHA := member.BaseSHA, member.CandidateSHA
		if build != nil {
			baseSHA, candidateSHA = build.Members[i].BaseSHA, build.Members[i].CandidateSHA
		}
		landings[i] = queuedLanding{entry: entry, pr: member.PullRequest, headSHA: member.HeadSHA, baseSHA: baseSHA, candidateSHA: candidateSHA, mergeBase: member.ParentSHA}
	}
	return landings
}

// MergeQueueLandingPush lands a group as a merge queue landing prepared it: rebuilt on a base that moved in
// test-neutral files since the group was tested, or topped with a landing commit and tags.
type MergeQueueLandingPush struct {
	BaseSHA       string             // the base the landing was prepared on
	Ref           string             // holds the commit the base moves to
	Builds        []*MergeQueueBuild // what each entry's pull requests land as
	ExtraRefspecs []string           // tags, pushed atomically with the base
}

// MergeQueuePullRequests pushes the group to the base branch, as tested or as the landing prepared it when it is set.
func MergeQueuePullRequests(ctx context.Context, entries []*MergeQueueEntry, rebuild *MergeQueueLandingPush) (err error) {
	last := entries[len(entries)-1]
	repo, baseBranch := last.PullRequest.BaseRepo, last.PullRequest.BaseBranch
	if last.StackOperationID != 0 {
		baseBranch = last.BaseBranch // the top layer targets the layer below
	}
	source, lease, extra := last.GroupRef, entries[0].BaseSHA, []string(nil)
	if rebuild != nil {
		source, lease, extra = rebuild.Ref, rebuild.BaseSHA, rebuild.ExtraRefspecs
	}
	var landings []queuedLanding
	for i, entry := range entries {
		var build *MergeQueueBuild
		if rebuild != nil {
			build = rebuild.Builds[i]
		}
		landings = append(landings, entry.landings(build)...)
	}
	for _, landing := range landings {
		release, err := globallock.Lock(ctx, getPullWorkingLockKey(landing.pr.ID))
		if err != nil {
			return err
		}
		defer release()
	}
	for _, landing := range landings {
		pr, err := issues_model.GetPullRequestByID(ctx, landing.pr.ID)
		if err != nil {
			return err
		}
		if err := pr.LoadIssue(ctx); err != nil {
			return err
		}
		if pr.HasMerged || pr.Issue.IsClosed {
			return fmt.Errorf("MergeQueuePullRequests: %-v was merged or closed", pr)
		}
		if landing.entry.StackOperationID == 0 && pr.BaseBranch != baseBranch { // stack layers target the layer below
			return fmt.Errorf("MergeQueuePullRequests: %-v no longer targets %s", pr, baseBranch)
		}
		if err := pr.LoadBaseRepo(ctx); err != nil {
			return err
		}
		headSHA, err := git.GetFullCommitID(ctx, pr.BaseRepo, pr.GetGitHeadRefName()) // an upper stack layer may target a branch in a fork
		if err != nil {
			return err
		} else if headSHA != landing.headSHA {
			return ErrSHADoesNotMatch{GivenSHA: landing.headSHA, CurrentSHA: headSHA}
		}
	}
	defer func() {
		if err == nil {
			return
		}
		for _, landing := range landings {
			clearUnmergedIntent(ctx, landing.pr)
		}
	}()
	for _, landing := range landings {
		pr := landing.pr
		pr.MergedBaseCommitID = landing.baseSHA
		if landing.entry.StackOperationID != 0 {
			pr.MergedRepoID, pr.MergedBranch, pr.MergeBase = repo.ID, baseBranch, landing.mergeBase
		}
		if err := recordMergeIntent(ctx, pr, landing.entry.Enqueuer, landing.candidateSHA, false); err != nil {
			return fmt.Errorf("MergeQueuePullRequests: %w", err)
		}
	}
	baseRef := git.BranchPrefix + baseBranch
	if err := git.PushManaged(ctx, repo, repo, git.PushOptions{
		Branch:         source + ":" + baseRef, // git resolves a bare SHA to a same-named branch first, the lease rejects a base rewound since the build
		ForceWithLease: baseRef + ":" + lease,
		ExtraRefspecs:  extra,
		Atomic:         len(extra) > 0,
		Env:            repo_module.FullPushingEnvironment(last.Enqueuer, last.Enqueuer, repo, repo.Name, last.PullID, last.PullRequest.Index),
	}); err != nil {
		if rejected, ok := errors.AsType[*git.ErrPushRejected](err); ok && (strings.Contains(rejected.StdErr, "(stale info)") || strings.Contains(rejected.StdErr, "incorrect old value provided")) {
			err = &git.ErrPushOutOfDate{StdOut: rejected.StdOut, StdErr: rejected.StdErr, Err: rejected.Err}
		}
		return fmt.Errorf("MergeQueuePullRequests: push to %s: %w", baseBranch, err)
	}

	unrecorded := container.Set[int64]{}
	for _, landing := range landings {
		pr := landing.pr
		var markErr error
		if pr.HasMerged, markErr = MarkAsMerged(ctx, pr, pr.MergedCommitID, pr.MergedUnix, landing.entry.Enqueuer, pr.Status); markErr != nil {
			log.Error("MarkAsMerged %-v: %v", pr, markErr)
			unrecorded.Add(landing.entry.ID)
		}
	}
	for _, landing := range landings {
		if unrecorded.Contains(landing.entry.ID) {
			landing.entry.PullRequest.HasMerged = false // keeps the entry, so RestoreInterruptedMerge records the rest
		}
	}
	addTestPullRequestTaskAfterWebOperation(last.PullRequest, last.Enqueuer)
	return nil
}
