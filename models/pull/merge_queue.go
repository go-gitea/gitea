// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"fmt"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

type MergeQueueEntryState string

const (
	MergeQueueStateQueued         MergeQueueEntryState = "queued"
	MergeQueueStateAwaitingChecks MergeQueueEntryState = "awaiting_checks"
	MergeQueueStateMergeable      MergeQueueEntryState = "mergeable"
	MergeQueueStateUnmergeable    MergeQueueEntryState = "unmergeable"
)

type MergeQueueEntry struct {
	ID                int64                `xorm:"pk autoincr"`
	RepoID            int64                `xorm:"INDEX(branch) NOT NULL"`
	BaseBranch        string               `xorm:"INDEX(branch) VARCHAR(255) NOT NULL"`
	PullID            int64                `xorm:"UNIQUE NOT NULL"`
	EnqueuerID        int64                `xorm:"NOT NULL"`
	JumpUnix          timeutil.TimeStamp   `xorm:"NOT NULL DEFAULT 0"`
	State             MergeQueueEntryState `xorm:"VARCHAR(20) NOT NULL"`
	HeadSHA           string               `xorm:"VARCHAR(64) NOT NULL"`
	BaseSHA           string               `xorm:"VARCHAR(64)"`
	GroupHeadSHA      string               `xorm:"VARCHAR(64) INDEX"`
	GroupRef          string               `xorm:"VARCHAR(512)"`
	ChecksStartedUnix timeutil.TimeStamp
	CreatedUnix       timeutil.TimeStamp `xorm:"created"`
	StackOperationID  int64              `xorm:"NOT NULL DEFAULT 0 INDEX"`
}

func (MergeQueueEntry) TableName() string {
	return "pull_merge_queue_entry"
}

// MergeQueueMember is one layer of a stack landing that is queued as a single entry, bottom first.
type MergeQueueMember struct {
	ID           int64  `xorm:"pk autoincr"`
	EntryID      int64  `xorm:"INDEX NOT NULL"`
	PullID       int64  `xorm:"UNIQUE NOT NULL"`
	Position     int    `xorm:"NOT NULL"`
	HeadSHA      string `xorm:"VARCHAR(64) NOT NULL"`
	ParentSHA    string `xorm:"VARCHAR(64)"`
	BaseSHA      string `xorm:"VARCHAR(64)"`
	CandidateSHA string `xorm:"VARCHAR(64)"`
}

func (MergeQueueMember) TableName() string {
	return "pull_merge_queue_member"
}

func init() {
	db.RegisterModel(new(MergeQueueEntry))
	db.RegisterModel(new(MergeQueueMember))
}

func (e *MergeQueueEntry) IsBuilt() bool {
	return e.GroupHeadSHA != ""
}

func MergeQueueLockKey(repoID int64, branch string) string {
	return fmt.Sprintf("merge_queue_%d_%s", repoID, branch)
}

func MergeQueueRefPrefix() string {
	return git.BranchPrefix + setting.Repository.PullRequest.MergeQueueBranchPrefix
}

func MergeQueueGroupRef(baseBranch string, prIndex int64, baseSHA string) string {
	return fmt.Sprintf("%s%s/pr-%d-%s", MergeQueueRefPrefix(), baseBranch, prIndex, baseSHA)
}

func IsMergeQueueRef(ctx context.Context, repoID int64, ref git.RefName) (bool, error) {
	if !strings.HasPrefix(ref.String(), MergeQueueRefPrefix()) {
		return false, nil
	}
	return db.Exist[MergeQueueEntry](ctx, builder.Eq{"repo_id": repoID, "group_ref": ref.String()})
}

func GetMergeQueueGroupRefs(ctx context.Context, repoID int64) ([]string, error) {
	var refs []string
	err := db.GetEngine(ctx).Table(&MergeQueueEntry{}).Where("repo_id = ? AND group_ref <> ''", repoID).Cols("group_ref").Find(&refs)
	return refs, err
}

var ErrAlreadyInMergeQueue = util.NewAlreadyExistErrorf("pull request is already in the merge queue")

// GetMergeQueueEntryByPullID returns the entry a pull request is queued in, either its own or a stack landing's.
func GetMergeQueueEntryByPullID(ctx context.Context, pullID int64) (*MergeQueueEntry, error) {
	entry, _, err := db.Get[MergeQueueEntry](ctx, builder.Eq{"pull_id": pullID}.Or(
		builder.In("id", builder.Select("entry_id").From(MergeQueueMember{}.TableName()).Where(builder.Eq{"pull_id": pullID}))))
	return entry, err
}

func GetMergeQueueEntryByStackOperation(ctx context.Context, operationID int64) (*MergeQueueEntry, error) {
	entry, _, err := db.Get[MergeQueueEntry](ctx, builder.Eq{"stack_operation_id": operationID})
	return entry, err
}

func GetMergeQueueMembers(ctx context.Context, entryID int64) ([]*MergeQueueMember, error) {
	members := []*MergeQueueMember{}
	return members, db.GetEngine(ctx).Where("entry_id = ?", entryID).OrderBy("position").Find(&members)
}

// InsertStackMergeQueueEntry queues the layers of a stack landing as one entry on the top layer's pull request.
func InsertStackMergeQueueEntry(ctx context.Context, entry *MergeQueueEntry, members []*MergeQueueMember) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		if err := db.Insert(ctx, entry); err != nil {
			return err
		}
		for _, member := range members {
			member.EntryID = entry.ID
		}
		return db.Insert(ctx, members)
	})
}

func UpdateMergeQueueMember(ctx context.Context, member *MergeQueueMember) error {
	_, err := db.GetEngine(ctx).ID(member.ID).Cols("base_sha", "candidate_sha").Update(member)
	return err
}

func mergeQueueForBranch(ctx context.Context, repoID int64, baseBranch string) db.Session {
	return db.GetEngine(ctx).Table(new(MergeQueueEntry)).Where("repo_id = ? AND base_branch = ?", repoID, baseBranch)
}

func GetMergeQueuePosition(ctx context.Context, entry *MergeQueueEntry) (int, error) {
	count, err := mergeQueueForBranch(ctx, entry.RepoID, entry.BaseBranch).
		And("(jump_unix > ? OR (jump_unix = ? AND id < ?))", entry.JumpUnix, entry.JumpUnix, entry.ID).Count()
	return int(count) + 1, err
}

func GetMergeQueueEntries(ctx context.Context, repoID int64, baseBranch string) ([]*MergeQueueEntry, error) {
	entries := []*MergeQueueEntry{}
	err := mergeQueueForBranch(ctx, repoID, baseBranch).OrderBy("jump_unix DESC, id ASC").Find(&entries)
	return entries, err
}

type MergeQueueBranch struct {
	RepoID int64
	Branch string `xorm:"'base_branch'"`
}

func GetMergeQueueBranches(ctx context.Context, cond builder.Cond) ([]MergeQueueBranch, error) {
	var branches []MergeQueueBranch
	err := db.GetEngine(ctx).Table(new(MergeQueueEntry)).Where(cond).Distinct("repo_id", "base_branch").Find(&branches)
	return branches, err
}

func UpdateMergeQueueEntry(ctx context.Context, entry *MergeQueueEntry) error {
	_, err := db.GetEngine(ctx).ID(entry.ID).Cols("state", "base_sha", "group_head_sha", "group_ref", "checks_started_unix").Update(entry)
	return err
}

func JumpMergeQueueEntry(ctx context.Context, entry *MergeQueueEntry) error {
	var last MergeQueueEntry
	if _, err := mergeQueueForBranch(ctx, entry.RepoID, entry.BaseBranch).Cols("jump_unix").Desc("jump_unix").Get(&last); err != nil {
		return err
	}
	entry.JumpUnix = max(timeutil.TimeStampNow(), last.JumpUnix+1) // keeps jumps ordered within the same second
	if entry.ID == 0 {
		return nil
	}
	_, err := db.GetEngine(ctx).ID(entry.ID).Cols("jump_unix").Update(entry)
	return err
}

func DeleteMergeQueueEntry(ctx context.Context, entry *MergeQueueEntry) (bool, error) {
	return db.WithTx2(ctx, func(ctx context.Context) (bool, error) {
		deleted, err := db.GetEngine(ctx).Where("id = ?", entry.ID).Delete(&MergeQueueEntry{})
		if err != nil || deleted == 0 {
			return false, err
		}
		_, err = db.GetEngine(ctx).Where("entry_id = ?", entry.ID).Delete(&MergeQueueMember{})
		return true, err
	})
}

func CountMergeQueueEntries(ctx context.Context, repoID int64) (map[string]int, error) {
	var rows []struct {
		BaseBranch string
		Num        int
	}
	if err := db.GetEngine(ctx).Table(&MergeQueueEntry{}).Select("base_branch, COUNT(*) AS num").
		Where("repo_id = ?", repoID).GroupBy("base_branch").Find(&rows); err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		counts[row.BaseBranch] = row.Num
	}
	return counts, nil
}

func GetQueuedPullIDs(ctx context.Context, pullIDs []int64) (container.Set[int64], error) {
	if len(pullIDs) == 0 {
		return container.Set[int64]{}, nil
	}
	ids, err := db.FindIDs(ctx, MergeQueueEntry{}.TableName(), "pull_id", builder.In("pull_id", pullIDs))
	if err != nil {
		return nil, err
	}
	members, err := db.FindIDs(ctx, MergeQueueMember{}.TableName(), "pull_id", builder.In("pull_id", pullIDs))
	return container.SetOf(append(ids, members...)...), err
}

func HasMergeQueueEntries(ctx context.Context, repoID int64, baseBranch string) (bool, error) {
	return mergeQueueForBranch(ctx, repoID, baseBranch).Exist()
}
