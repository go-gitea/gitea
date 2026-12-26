// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

const maxRunnerGroupNameLength = 200 // leaves room for "organization/" in the 255 character runs_on_group

type ActionRunnerGroup struct {
	ID                      int64  `xorm:"pk autoincr"`
	OwnerID                 int64  `xorm:"UNIQUE(owner_name) NOT NULL DEFAULT 0"`
	Name                    string `xorm:"VARCHAR(255) NOT NULL"`
	LowerName               string `xorm:"VARCHAR(255) UNIQUE(owner_name) NOT NULL"`
	IncludesAllRepositories bool   `xorm:"NOT NULL DEFAULT false"`
}

type ActionRunnerAccess struct {
	ID      int64 `xorm:"pk autoincr"`
	GroupID int64 `xorm:"UNIQUE(group_repo) NOT NULL"`
	RepoID  int64 `xorm:"INDEX UNIQUE(group_repo) NOT NULL"`
}

func init() {
	db.RegisterModel(new(ActionRunnerGroup))
	db.RegisterModel(new(ActionRunnerAccess))
}

// runsOnSelectors are the qualified runs-on groups selecting the group, see qualifyRunsOnGroup
func (group *ActionRunnerGroup) runsOnSelectors() []string {
	if group.OwnerID != 0 {
		return []string{"org/" + group.LowerName, "organization/" + group.LowerName}
	}
	return []string{"ent/" + group.LowerName, "enterprise/" + group.LowerName}
}

// runsOnGroupCond matches waiting jobs whose runs-on group selects the group, see qualifyRunsOnGroup
func (group *ActionRunnerGroup) runsOnGroupCond() builder.Cond {
	var bareCond builder.Cond = builder.Eq{"`action_run_job`.runs_on_group": group.LowerName}
	if group.OwnerID == 0 {
		// NOT EXISTS rather than NOT IN, PostgreSQL rescans a NOT IN list for every job once it outgrows work_mem
		sameNameOwnerGroup := builder.Select("1").From("repository").
			InnerJoin("action_runner_group", "action_runner_group.owner_id = repository.owner_id").
			Where(builder.Expr("repository.id = `action_run_job`.repo_id").And(builder.Eq{"action_runner_group.lower_name": group.LowerName}))
		bareCond = bareCond.And(builder.NotExists(sameNameOwnerGroup))
	}
	return builder.Eq{"`action_run_job`.runs_on_group": group.runsOnSelectors()}.Or(bareCond)
}

// qualifyRunsOnGroup prefixes a bare runs-on group with the scope it selects, the repository owner's group of that name takes precedence over a global one
func qualifyRunsOnGroup(runsOnGroup string, ownerGroupNames container.Set[string]) string {
	switch {
	case runsOnGroup == "" || strings.Contains(runsOnGroup, "/"):
		return runsOnGroup
	case ownerGroupNames.Contains(runsOnGroup):
		return "org/" + runsOnGroup
	default:
		return "ent/" + runsOnGroup
	}
}

func FindRunnerGroupNames(ctx context.Context, ownerID int64) (container.Set[string], error) {
	var names []string
	err := db.GetEngine(ctx).Table("action_runner_group").Where(builder.Eq{"owner_id": ownerID}).Cols("lower_name").Find(&names)
	return container.SetOf(names...), err
}

// CountSameNameOwnerGroups counts the owner groups with the same name as each global group, keyed by the global group's ID
func CountSameNameOwnerGroups(ctx context.Context, globalGroups []*ActionRunnerGroup) (map[int64]int64, error) {
	groupIDs := make(map[string]int64, len(globalGroups))
	for _, group := range globalGroups {
		groupIDs[group.LowerName] = group.ID
	}
	var rows []struct {
		LowerName string
		Count     int64
	}
	if err := db.GetEngine(ctx).Table("action_runner_group").Select("lower_name, COUNT(*) AS count").
		Where(builder.Neq{"owner_id": 0}.And(builder.In("lower_name", slices.Collect(maps.Keys(groupIDs))))).
		GroupBy("lower_name").Find(&rows); err != nil {
		return nil, err
	}
	counts := make(map[int64]int64, len(rows))
	for _, row := range rows {
		counts[groupIDs[row.LowerName]] = row.Count
	}
	return counts, nil
}

type RunnerGroupWithOwner struct {
	Group *ActionRunnerGroup `xorm:"extends"`
	Owner *user_model.User   `xorm:"extends"`
}

// FindSameNameOwnerGroups lists the owner groups with the same name as a global group, ordered by owner name
func FindSameNameOwnerGroups(ctx context.Context, globalGroup *ActionRunnerGroup, opts db.ListOptions) ([]*RunnerGroupWithOwner, int64, error) {
	cond := builder.Eq{"action_runner_group.lower_name": globalGroup.LowerName}.And(builder.Neq{"action_runner_group.owner_id": 0})
	total, err := db.GetEngine(ctx).Where(cond).Count(new(ActionRunnerGroup))
	if err != nil {
		return nil, 0, err
	}
	sess := db.GetEngine(ctx).Table("action_runner_group").
		Join("INNER", "`user`", "`user`.id = action_runner_group.owner_id").Where(cond).Asc("`user`.lower_name")
	db.SetSessionPagination(sess, &opts)
	var groups []*RunnerGroupWithOwner
	if err := sess.Find(&groups); err != nil {
		return nil, 0, err
	}
	return groups, total, nil
}

func FindRunnerGroups(ctx context.Context, ownerID int64) ([]*ActionRunnerGroup, error) {
	var groups []*ActionRunnerGroup
	err := db.GetEngine(ctx).Where("owner_id = ?", ownerID).Asc("name").Find(&groups)
	return groups, err
}

func groupGrantsCond(repoCond builder.Cond) builder.Cond {
	return builder.Eq{"includes_all_repositories": true}.Or(builder.In("id", builder.Select("group_id").From("action_runner_access").Where(repoCond)))
}

// FindVisibleRunnerGroups lists the owner's groups and the global ones granting its repositories, repoID and groupID narrow them when set
func FindVisibleRunnerGroups(ctx context.Context, ownerID, repoID, groupID int64) ([]*ActionRunnerGroup, error) {
	grants := groupGrantsCond(builder.In("repo_id", builder.Select("id").From("repository").Where(builder.Eq{"owner_id": ownerID})))
	cond := builder.Eq{"owner_id": ownerID}.Or(builder.Eq{"owner_id": 0}.And(grants))
	if repoID != 0 {
		cond = builder.In("owner_id", 0, ownerID).And(groupGrantsCond(builder.Eq{"repo_id": repoID}))
	}
	var groups []*ActionRunnerGroup
	err := db.GetEngine(ctx).Where(cond).Asc("name").Find(&groups, &ActionRunnerGroup{ID: groupID})
	return groups, err
}

func FindRunnerGroupCandidates(ctx context.Context, ownerID int64) ([]*ActionRunner, error) {
	var runners []*ActionRunner
	err := db.GetEngine(ctx).Cols("id", "name", "group_id").Where("owner_id = ? AND repo_id = 0", ownerID).Asc("name").Find(&runners)
	return runners, err
}

func UpdateRunnerGroup(ctx context.Context, group *ActionRunnerGroup, includesAllRepositories bool, repoIDs, addRunnerIDs, removeRunnerIDs []int64) error {
	if includesAllRepositories {
		repoIDs = nil
	}
	repoIDs = container.SetOf(repoIDs...).Values()
	return db.WithTx(ctx, func(ctx context.Context) error {
		group.IncludesAllRepositories = includesAllRepositories
		if err := lockRunnerGroup(ctx, group); err != nil {
			return err
		}
		if err := setRunnerAccess(ctx, group, repoIDs); err != nil {
			return err
		}
		if err := setRunnerGroupMembers(ctx, group, addRunnerIDs, removeRunnerIDs); err != nil {
			return err
		}
		return IncreaseTaskVersion(ctx, group.OwnerID, 0)
	})
}

// lockRunnerGroup writes the row to lock it, FOR UPDATE isn't portable across databases
func lockRunnerGroup(ctx context.Context, group *ActionRunnerGroup) error {
	if _, err := db.GetEngine(ctx).ID(group.ID).Cols("includes_all_repositories").Update(group); err != nil {
		return err
	}
	exists, err := db.ExistByID[ActionRunnerGroup](ctx, group.ID)
	if err != nil || exists {
		return err
	}
	return util.NewNotExistErrorf("the runner group no longer exists")
}

// lockSelectedRunnerGroup locks the group like lockRunnerGroup, without undoing a concurrent switch to all repositories
func lockSelectedRunnerGroup(ctx context.Context, group *ActionRunnerGroup) error {
	selected := builder.Eq{"id": group.ID, "includes_all_repositories": false}
	if _, err := db.GetEngine(ctx).Where(selected).Cols("includes_all_repositories").Update(new(ActionRunnerGroup)); err != nil {
		return err
	}
	exists, err := db.Exist[ActionRunnerGroup](ctx, selected)
	if err != nil || exists {
		return err
	}
	return util.NewNotExistErrorf("the runner group no longer exists or serves all repositories")
}

func setRunnerGroupMembers(ctx context.Context, group *ActionRunnerGroup, addRunnerIDs, removeRunnerIDs []int64) error {
	if len(removeRunnerIDs) > 0 {
		if _, err := db.GetEngine(ctx).Where(builder.Eq{"group_id": group.ID}).In("id", removeRunnerIDs).Cols("group_id").Update(&ActionRunner{GroupID: 0}); err != nil {
			return err
		}
	}
	if len(addRunnerIDs) == 0 {
		return nil
	}
	outOfScopeCount, err := db.GetEngine(ctx).In("id", addRunnerIDs).And(builder.Neq{"owner_id": group.OwnerID}.Or(builder.Neq{"repo_id": 0})).Count(new(ActionRunner))
	if err != nil {
		return err
	}
	if outOfScopeCount > 0 {
		return util.NewPermissionDeniedErrorf("runner is outside the group's scope")
	}
	_, err = db.GetEngine(ctx).In("id", addRunnerIDs).Cols("group_id").Update(&ActionRunner{GroupID: group.ID}) // deleted runners are skipped
	return err
}

func setRunnerAccess(ctx context.Context, group *ActionRunnerGroup, repoIDs []int64) error {
	if len(repoIDs) > 0 {
		inScopeCount, err := db.GetEngine(ctx).In("id", repoIDs).Count(&repo_model.Repository{OwnerID: group.OwnerID}) // a global group's zero OwnerID matches any owner
		if err != nil {
			return err
		}
		if inScopeCount != int64(len(repoIDs)) {
			return util.NewPermissionDeniedErrorf("repository is outside the group's scope")
		}
	}
	if err := db.DeleteBeans(ctx, &ActionRunnerAccess{GroupID: group.ID}); err != nil {
		return err
	}
	rows := make([]*ActionRunnerAccess, 0, len(repoIDs))
	for _, repoID := range repoIDs {
		rows = append(rows, &ActionRunnerAccess{GroupID: group.ID, RepoID: repoID})
	}
	for chunk := range slices.Chunk(rows, db.MaxBatchInsertSize(new(ActionRunnerAccess))) {
		if err := db.Insert(ctx, chunk); err != nil {
			return err
		}
	}
	return nil
}

// AddRunnerGroupRepo grants one repository, keeping the others, and reports whether it was newly granted
func AddRunnerGroupRepo(ctx context.Context, group *ActionRunnerGroup, repoID int64) (bool, error) {
	return db.WithTx2(ctx, func(ctx context.Context) (bool, error) {
		if err := lockSelectedRunnerGroup(ctx, group); err != nil {
			return false, err
		}
		inScope, err := db.GetEngine(ctx).ID(repoID).Exist(&repo_model.Repository{OwnerID: group.OwnerID}) // a global group's zero OwnerID matches any owner
		if err != nil {
			return false, err
		}
		if !inScope {
			return false, util.NewNotExistErrorf("repository does not exist in the group's scope")
		}
		granted, err := db.Exist[ActionRunnerAccess](ctx, builder.Eq{"group_id": group.ID, "repo_id": repoID})
		if err != nil || granted {
			return false, err
		}
		if err := db.Insert(ctx, &ActionRunnerAccess{GroupID: group.ID, RepoID: repoID}); err != nil {
			return false, err
		}
		return true, IncreaseTaskVersion(ctx, group.OwnerID, 0)
	})
}

func RemoveRunnerGroupRepo(ctx context.Context, group *ActionRunnerGroup, repoID int64) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		if err := lockSelectedRunnerGroup(ctx, group); err != nil {
			return err
		}
		removed, err := db.GetEngine(ctx).Where(builder.Eq{"group_id": group.ID, "repo_id": repoID}).Delete(new(ActionRunnerAccess))
		if err != nil {
			return err
		}
		if removed == 0 {
			return util.NewNotExistErrorf("repository is not selected for the runner group")
		}
		return IncreaseTaskVersion(ctx, group.OwnerID, 0)
	})
}

func PruneRunnerAccessOutsideOwner(ctx context.Context, repoID int64) error {
	_, err := db.GetEngine(ctx).Where(builder.Eq{"repo_id": repoID}).And(builder.In("group_id", builder.Select("id").From("action_runner_group").Where(builder.Neq{"owner_id": 0}))).
		Delete(new(ActionRunnerAccess))
	return err
}

func CountRunnerGroupUsage(ctx context.Context, ownerID int64) (runners, repos map[int64]int64, err error) {
	countBy := func(bean any) (map[int64]int64, error) {
		var rows []struct {
			GroupID int64
			Count   int64
		}
		if err := db.GetEngine(ctx).Table(bean).Select("group_id, COUNT(*) AS count").
			Where(builder.In("group_id", builder.Select("id").From("action_runner_group").Where(builder.Eq{"owner_id": ownerID}))).
			GroupBy("group_id").Find(&rows); err != nil {
			return nil, err
		}
		counts := make(map[int64]int64, len(rows))
		for _, row := range rows {
			counts[row.GroupID] = row.Count
		}
		return counts, nil
	}
	if runners, err = countBy(new(ActionRunner)); err != nil {
		return nil, nil, err
	}
	repos, err = countBy(new(ActionRunnerAccess))
	return runners, repos, err
}

func CreateRunnerGroup(ctx context.Context, ownerID int64, name string) (*ActionRunnerGroup, error) {
	if name == "" || utf8.RuneCountInString(name) > maxRunnerGroupNameLength || strings.Contains(name, "/") {
		return nil, util.NewInvalidArgumentErrorf("invalid runner group name %q", name)
	}
	group := &ActionRunnerGroup{OwnerID: ownerID, Name: name, LowerName: strings.ToLower(name)}
	exists, err := db.Exist[ActionRunnerGroup](ctx, builder.Eq{"lower_name": group.LowerName, "owner_id": []int64{ownerID, 0}}) // a global group may reuse an owner's name, else owners could squat names
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, util.NewAlreadyExistErrorf("runner group %q already exists", name)
	}
	return group, db.Insert(ctx, group)
}

func DeleteRunnerGroup(ctx context.Context, group *ActionRunnerGroup) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		if err := lockRunnerGroup(ctx, group); err != nil {
			return err
		}
		hasRunners, err := db.Exist[ActionRunner](ctx, builder.Eq{"group_id": group.ID})
		if err != nil {
			return err
		}
		if hasRunners {
			return util.NewInvalidArgumentErrorf("the runner group still has runners")
		}
		if err := db.DeleteBeans(ctx, &ActionRunnerGroup{ID: group.ID}, &ActionRunnerAccess{GroupID: group.ID}, &ActionRunnerToken{GroupID: group.ID}); err != nil {
			return err
		}
		// waiting jobs that selected an owner group by its bare name now select the global group of that name
		return IncreaseTaskVersion(ctx, group.OwnerID, 0)
	})
}

func DeleteRunnerGroupsByOwner(ctx context.Context, ownerID int64) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		ownerGroups := builder.Select("id").From("action_runner_group").Where(builder.Eq{"owner_id": ownerID})
		for _, bean := range []any{new(ActionRunnerAccess), new(ActionRunnerToken)} {
			if _, err := db.GetEngine(ctx).Where(builder.In("group_id", ownerGroups)).Delete(bean); err != nil {
				return err
			}
		}
		_, err := db.GetEngine(ctx).Where(builder.Eq{"owner_id": ownerID}).Delete(new(ActionRunnerGroup))
		return err
	})
}

func FindRunnerGroupRepos(ctx context.Context, group *ActionRunnerGroup) (repo_model.RepositoryList, error) {
	cond := builder.Eq{"action_runner_access.group_id": group.ID}
	if group.OwnerID != 0 {
		cond["repository.owner_id"] = group.OwnerID // skips grants a concurrent transfer left behind
	}
	var repos repo_model.RepositoryList
	err := db.GetEngine(ctx).Cols("repository.id", "repository.owner_name", "repository.name").
		Join("INNER", "action_runner_access", "action_runner_access.repo_id = repository.id").
		Where(cond).Asc("repository.lower_name").Find(&repos)
	return repos, err
}
