// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// MergeQueueLanding is a group the merge queue is about to land: rebuilt on a base that moved in test-neutral files
// since the group was tested, or waiting for the branch's landing workflow to submit a landing commit. A pass prepares
// it, and a later pass publishes it if the group is still ready. Its refs live under RefPrefix until every entry in it
// left the queue.
type MergeQueueLanding struct {
	ID            int64              `xorm:"pk autoincr"`
	RepoID        int64              `xorm:"UNIQUE(branch) NOT NULL"`
	BaseBranch    string             `xorm:"UNIQUE(branch) VARCHAR(255) NOT NULL"`
	EntryIDs      []int64            `xorm:"TEXT JSON NOT NULL"`
	TargetBaseSHA string             `xorm:"VARCHAR(64) NOT NULL"`
	CandidateSHA  string             `xorm:"VARCHAR(64)"`   // the rebuilt top, empty until the rebuild finished
	MergeMethod   string             `xorm:"VARCHAR(20)"`   // of the rebuild
	Builds        []*MergeQueueBuild `xorm:"LONGTEXT JSON"` // one per entry

	// the landing workflow's part
	Outcome       MergeQueueLandingOutcome `xorm:"VARCHAR(20) NOT NULL DEFAULT ''"`
	Attempt       int                      `xorm:"NOT NULL DEFAULT 0"`
	RunID         int64                    `xorm:"NOT NULL DEFAULT 0"` // of the current attempt
	RunAttemptID  int64                    `xorm:"NOT NULL DEFAULT 0"` // of the run attempt that submitted the result
	Workflow      string                   `xorm:"VARCHAR(255)"`       // dispatched for the current attempt
	DeadlineUnix  timeutil.TimeStamp       `xorm:"NOT NULL DEFAULT 0"`
	LandingSHA    string                   `xorm:"VARCHAR(64)"` // the landing commit on top of CandidateSHA
	Tags          []string                 `xorm:"TEXT JSON"`   // staged under RefPrefix+"tags/"
	FailureReason string                   `xorm:"TEXT"`
	ResultDigest  string                   `xorm:"VARCHAR(64)"` // of the submitted result, so an identical retry succeeds

	CreatedUnix timeutil.TimeStamp `xorm:"created"`
}

type MergeQueueLandingOutcome string

const (
	MergeQueueLandingPrepared    MergeQueueLandingOutcome = ""            // the landing workflow was not asked yet
	MergeQueueLandingDispatching MergeQueueLandingOutcome = "dispatching" // an attempt is reserved, its run may exist
	MergeQueueLandingPending     MergeQueueLandingOutcome = "pending"     // the landing workflow runs
	MergeQueueLandingSkip        MergeQueueLandingOutcome = "skip"        // lands without a landing commit
	MergeQueueLandingCommit      MergeQueueLandingOutcome = "commit"      // lands with LandingSHA and Tags
	MergeQueueLandingFailed      MergeQueueLandingOutcome = "failed"      // every attempt failed, lands without a landing commit
)

// TerminalSHA returns the commit the landing moves the base to.
func (l *MergeQueueLanding) TerminalSHA() string {
	if l.Outcome == MergeQueueLandingCommit {
		return l.LandingSHA
	}
	return l.CandidateSHA
}

// MergeQueueBuild is the group commit built for an entry, and the commits its stack layers land as.
type MergeQueueBuild struct {
	BaseSHA, HeadSHA string
	Ref              string                  // holds HeadSHA
	Method           string                  `json:",omitempty"` // merge style, empty in landings recorded before it was
	Members          []MergeQueueMemberBuild // bottom first
}

type MergeQueueMemberBuild struct {
	BaseSHA, CandidateSHA string
}

func (MergeQueueLanding) TableName() string {
	return "pull_merge_queue_landing"
}

func init() {
	db.RegisterModel(new(MergeQueueLanding))
}

const mergeQueueLandingRefPrefix = "refs/merge-queue-landing/"

// IsMergeQueueLandingRef reports whether a ref is reserved for the merge queue's landings, including the namespace
// root, which would block every landing ref under it.
func IsMergeQueueLandingRef(ref string) bool {
	return strings.HasPrefix(ref, mergeQueueLandingRefPrefix) || ref == strings.TrimSuffix(mergeQueueLandingRefPrefix, "/")
}

func (l *MergeQueueLanding) RefPrefix() string {
	return fmt.Sprintf("%s%d/", mergeQueueLandingRefPrefix, l.ID)
}

// Lands reports whether the landing moves the base from oldCommitID to newCommitID with entryID on top.
func (l *MergeQueueLanding) Lands(entryID int64, oldCommitID, newCommitID string) bool {
	return l.CandidateSHA != "" && l.TerminalSHA() == newCommitID && l.TargetBaseSHA == oldCommitID &&
		len(l.EntryIDs) > 0 && l.EntryIDs[len(l.EntryIDs)-1] == entryID
}

func (l *MergeQueueLanding) Contains(entryID int64) bool {
	return slices.Contains(l.EntryIDs, entryID)
}

// Landed reports whether commitID is the commit the landing rebuilt the entry's pull request as.
func (l *MergeQueueLanding) Landed(entryID int64, commitID string) bool {
	i := slices.Index(l.EntryIDs, entryID)
	return i >= 0 && i < len(l.Builds) && l.Builds[i].HeadSHA == commitID
}

func GetMergeQueueLandingByID(ctx context.Context, repoID, id int64) (*MergeQueueLanding, error) {
	landing, exist, err := db.Get[MergeQueueLanding](ctx, builder.Eq{"id": id, "repo_id": repoID})
	if err != nil {
		return nil, err
	} else if !exist {
		return nil, util.NewNotExistErrorf("merge queue landing %d does not exist", id)
	}
	return landing, nil
}

func GetMergeQueueLanding(ctx context.Context, repoID int64, baseBranch string) (*MergeQueueLanding, error) {
	landing, _, err := db.Get[MergeQueueLanding](ctx, builder.Eq{"repo_id": repoID, "base_branch": baseBranch})
	return landing, err
}

// GetMergeQueueLandingBranches returns the branches with a landing, which a pass must clean up even without entries.
func GetMergeQueueLandingBranches(ctx context.Context) ([]MergeQueueBranch, error) {
	var branches []MergeQueueBranch
	err := db.GetEngine(ctx).Table(new(MergeQueueLanding)).Cols("repo_id", "base_branch").Find(&branches)
	return branches, err
}

func InsertMergeQueueLanding(ctx context.Context, landing *MergeQueueLanding) error {
	return db.Insert(ctx, landing)
}

func UpdateMergeQueueLandingCandidate(ctx context.Context, landing *MergeQueueLanding) error {
	_, err := db.GetEngine(ctx).ID(landing.ID).Cols("candidate_sha", "merge_method", "builds").Update(landing)
	return err
}

func UpdateMergeQueueLandingCols(ctx context.Context, landing *MergeQueueLanding, cols ...string) error {
	_, err := db.GetEngine(ctx).ID(landing.ID).Cols(cols...).Update(landing)
	return err
}

// SubmitMergeQueueLandingResult records the landing workflow's result, once, for the run of the current attempt.
func SubmitMergeQueueLandingResult(ctx context.Context, landing *MergeQueueLanding, runID int64) (bool, error) {
	n, err := db.GetEngine(ctx).Where(builder.Eq{"id": landing.ID, "outcome": MergeQueueLandingPending, "run_id": runID}).
		Cols("outcome", "landing_sha", "tags", "result_digest", "run_attempt_id").Update(landing)
	return n == 1, err
}

// ClearMergeQueueLandingCandidate withdraws a landing before its refs are removed, so it is never published without them.
func ClearMergeQueueLandingCandidate(ctx context.Context, id int64) error {
	_, err := db.GetEngine(ctx).ID(id).Cols("candidate_sha").Update(&MergeQueueLanding{})
	return err
}

func DeleteMergeQueueLanding(ctx context.Context, id int64) error {
	_, err := db.GetEngine(ctx).ID(id).Delete(&MergeQueueLanding{})
	return err
}
