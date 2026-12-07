// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mergequeue

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/glob"
	"gitea.dev/modules/log"
	pull_service "gitea.dev/services/pull"
)

// testNeutral reports whether the trees of from and to differ only in the rule's test-neutral files, so checks that
// passed on one hold for the other.
func (s *queueState) testNeutral(ctx context.Context, from, to string) (bool, error) {
	globs, err := s.rule.MergeQueue.TestNeutralFileGlobs()
	if err != nil || len(globs) == 0 {
		return false, err
	}
	files, err := git.GetAffectedFiles(ctx, s.gitRepo, s.branch, from, to, nil) // without rename detection, so a rename reports both paths
	if err != nil {
		return false, err
	}
	for _, file := range files {
		if !matchesAny(globs, file) {
			return false, nil
		}
	}
	return true, nil
}

func matchesAny(globs []glob.Glob, s string) bool {
	return slices.ContainsFunc(globs, func(g glob.Glob) bool { return g.Match(s) })
}

// prepareLanding prepares a ready group for a later pass to land. A group tested on base lands as tested. A group whose
// base moved in test-neutral files since it was built is rebuilt on base, so it lands without testing again; when the
// rebuilt group no longer matches the tested one outside those files, the group goes back to be built and tested.
func (s *queueState) prepareLanding(ctx context.Context, group []*QueueEntry, base string) error {
	if s.landing != nil {
		if !s.retireLanding(ctx, s.landing) {
			return nil // CheckAllQueues retries
		}
		s.landing = nil
	}
	landing := &pull_model.MergeQueueLanding{RepoID: s.repo.ID, BaseBranch: s.branch, TargetBaseSHA: base}
	for _, entry := range group {
		landing.EntryIDs = append(landing.EntryIDs, entry.ID)
	}
	if err := pull_model.InsertMergeQueueLanding(ctx, landing); err != nil { // before the refs, so a crash leaves no refs without a landing
		return err
	}
	if group[0].BaseSHA == base {
		last := group[len(group)-1]
		landing.CandidateSHA, landing.MergeMethod, landing.Builds = last.GroupHeadSHA, string(s.rule.MergeQueue.MergeMethod), s.testedBuilds(group)
		if err := pull_model.UpdateMergeQueueLandingCandidate(ctx, landing); err != nil {
			return err
		}
		addToQueue(s.repo.ID, s.branch)
		return nil
	}
	rebuilt, failedAt, reason, err := s.rebuildLanding(ctx, landing, group)
	if rebuilt {
		addToQueue(s.repo.ID, s.branch)
		return nil
	}
	s.retireLanding(ctx, landing)
	if err != nil {
		return err
	}
	if reason != "" { // the entry fails on what would land, as a fresh build on base would
		log.Info("Merge queue rebuild of %-v on %s failed: %s", group[failedAt].PullRequest, base, reason)
		return s.dropEntry(ctx, failedAt, reason)
	}
	if err := s.invalidateFrom(ctx, 0); err != nil {
		return err
	}
	addToQueue(s.repo.ID, s.branch)
	return nil
}

// testedBuilds returns the group's builds as tested.
func (s *queueState) testedBuilds(group []*QueueEntry) []*pull_model.MergeQueueBuild {
	builds := make([]*pull_model.MergeQueueBuild, len(group))
	for i, entry := range group {
		builds[i] = &pull_model.MergeQueueBuild{BaseSHA: entry.BaseSHA, HeadSHA: entry.GroupHeadSHA, Ref: entry.GroupRef, Method: string(entry.Method(s.rule))}
		for _, member := range entry.Members {
			builds[i].Members = append(builds[i].Members, pull_model.MergeQueueMemberBuild{BaseSHA: member.BaseSHA, CandidateSHA: member.CandidateSHA})
		}
	}
	return builds
}

// rebuildLanding records the rebuilt group on the landing, or returns the entry that failed to build and why, or
// neither when the rebuilt group must be tested again.
func (s *queueState) rebuildLanding(ctx context.Context, landing *pull_model.MergeQueueLanding, group []*QueueEntry) (bool, int, issues_model.MergeQueueRemovalReason, error) {
	base, last := landing.TargetBaseSHA, group[len(group)-1]
	builds, failedAt, reason, err := pull_service.RebuildMergeQueueGroup(ctx, s.gitRepo, s.rule, group, base, landing.RefPrefix())
	if err != nil || reason != "" {
		return false, failedAt, reason, err
	}
	top := builds[len(builds)-1].HeadSHA
	if ok, err := s.rebuiltAsTested(ctx, last, base, top); err != nil || !ok {
		return false, 0, "", err
	}
	landing.CandidateSHA, landing.MergeMethod, landing.Builds = top, string(s.rule.MergeQueue.MergeMethod), builds
	if err := pull_model.UpdateMergeQueueLandingCandidate(ctx, landing); err != nil {
		return false, 0, "", err
	}
	return true, 0, "", nil
}

// rebuiltAsTested reports whether the group with last on top, rebuilt as top on base, differs from the tested group only
// in test-neutral files and changes no protected file.
func (s *queueState) rebuiltAsTested(ctx context.Context, last *QueueEntry, base, top string) (bool, error) {
	if same, err := s.testNeutral(ctx, last.GroupHeadSHA, top); err != nil || !same {
		if err == nil {
			log.Info("Merge queue group of %-v rebuilt on %s differs from the tested group", last.PullRequest, base)
		}
		return false, err
	}
	// IsBlocked checks the tested ranges, which miss a protected test-neutral file the rebuild changes
	if files, err := pull_service.CheckFileProtection(ctx, s.gitRepo, s.branch, base, top, s.rule.GetProtectedFilePatterns(), 1, nil); pull_service.IsErrFilePathProtected(err) {
		log.Info("Merge queue group of %-v rebuilt on %s changes protected file %s", last.PullRequest, base, files[0])
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// landingGroup returns the prefix of the ready group that the landing rebuilt on base, or nil when the landing does
// not apply to it under the current rule.
func (s *queueState) landingGroup(ctx context.Context, group []*QueueEntry, base string) ([]*QueueEntry, error) {
	landing := s.landing
	if landing == nil || landing.CandidateSHA == "" || landing.TargetBaseSHA != base || len(group) < len(landing.EntryIDs) ||
		landing.MergeMethod != string(s.rule.MergeQueue.MergeMethod) {
		return nil, nil
	}
	for i, id := range landing.EntryIDs {
		if group[i].ID != id || cmp.Or(landing.Builds[i].Method, landing.MergeMethod) != string(group[i].Method(s.rule)) {
			return nil, nil
		}
	}
	group = group[:len(landing.EntryIDs)]
	if group[len(group)-1].State != pull_model.MergeQueueStateMergeable { // under HEADGREEN, a later entry may cover it
		return nil, nil
	}
	if ok, err := s.rebuiltAsTested(ctx, group[len(group)-1], base, landing.CandidateSHA); err != nil || !ok { // the patterns may have changed since
		return nil, err
	}
	return group, nil
}

// retireLanding removes a landing and its refs. It keeps the landing when a ref remains, so a later pass retries.
func (s *queueState) retireLanding(ctx context.Context, landing *pull_model.MergeQueueLanding) bool {
	if landing.RunID != 0 {
		s.cancelLandingRun(ctx, landing.RunID)
	}
	if err := pull_model.ClearMergeQueueLandingCandidate(ctx, landing.ID); err != nil {
		log.Error("Withdraw merge queue landing %d: %v", landing.ID, err)
		return false
	}
	if err := s.removeLandingRefs(ctx, landing.RefPrefix()); err != nil {
		log.Error("Remove refs of merge queue landing %d: %v", landing.ID, err)
		return false
	}
	if err := pull_model.DeleteMergeQueueLanding(ctx, landing.ID); err != nil {
		log.Error("Delete merge queue landing %d: %v", landing.ID, err)
		return false
	}
	return true
}

// removeLandingRefs removes the refs matching the for-each-ref patterns, each a ref or a prefix ending in "/".
func (s *queueState) removeLandingRefs(ctx context.Context, patterns ...string) error {
	refs, _, err := gitcmd.NewCommand("for-each-ref", "--format=%(refname)%00").AddDynamicArguments(patterns...).WithRepo(s.repo).RunStdString(ctx)
	if err != nil {
		return err
	}
	for ref := range strings.SplitSeq(refs, "\x00") {
		if ref = strings.TrimPrefix(ref, "\n"); ref == "" {
			continue
		}
		if !slices.ContainsFunc(patterns, func(pattern string) bool {
			return ref == pattern || (strings.HasSuffix(pattern, "/") && strings.HasPrefix(ref, pattern))
		}) {
			return fmt.Errorf("removeLandingRefs: unexpected ref %q", ref) // a ref name with a line break
		}
		if err := git.RemoveRef(ctx, s.repo, ref); err != nil {
			return err
		}
	}
	return nil
}
