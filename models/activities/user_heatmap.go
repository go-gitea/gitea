// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package activities

import (
	"context"
	"maps"
	"slices"
	"time"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// UserHeatmapData represents the data needed to create a heatmap
type UserHeatmapData struct {
	Timestamp     timeutil.TimeStamp `json:"timestamp"`
	Contributions int64              `json:"contributions"`
}

// GetUserHeatmapDataByUser returns an array of UserHeatmapData, it checks whether doer can access user's activity
func GetUserHeatmapDataByUser(ctx context.Context, user, doer *user_model.User, optYear ...int) ([]*UserHeatmapData, error) {
	return getUserHeatmapData(ctx, user, nil, doer, util.OptionalArg(optYear))
}

// GetUserHeatmapDataByOrgTeam returns an array of UserHeatmapData, it checks whether doer can access org's activity
func GetUserHeatmapDataByOrgTeam(ctx context.Context, org *organization.Organization, team *organization.Team, doer *user_model.User, year int) ([]*UserHeatmapData, error) {
	return getUserHeatmapData(ctx, org.AsUser(), team, doer, year)
}

func getUserHeatmapData(ctx context.Context, user *user_model.User, team *organization.Team, doer *user_model.User, year int) ([]*UserHeatmapData, error) {
	if !ActivityReadable(user, doer) {
		return []*UserHeatmapData{}, nil
	}

	opts := GetFeedsOptions{
		RequestedUser:   user,
		RequestedTeam:   team,
		Actor:           doer,
		IncludePrivate:  true,
		IncludeDeleted:  true,
		OnlyPerformedBy: !user.IsOrganization(),
	}
	cond, err := ActivityQueryCondition(ctx, opts)
	if err != nil {
		return nil, err
	}
	if !user.IsOrganization() {
		cond = cond.And(builder.NotIn("op_type", ActionCommitRepo, ActionMirrorSyncPush))
	}
	actions, err := heatmapCounts(ctx, year, "action", "created_unix", "count(user_id)", cond)
	if err != nil || user.IsOrganization() {
		return actions, err
	}

	// Only associate commits with authors who have a relationship with the repository.
	repos := builder.Eq{"repository.is_fork": false, "repository.is_mirror": false}.And(builder.Or(
		repo_model.UserOwnedRepoCond(user.ID),
		repo_model.UserCollaborationRepoCond("repository.id", user.ID),
		builder.In("repository.owner_id", builder.Select("org_id").From("org_user").Where(builder.Eq{"uid": user.ID})),
	))
	if !user_model.DoerIsSiteAdminFullAccess(doer) {
		repos = repos.And(repo_model.AccessibleRepositoryCondition(doer, unit.TypeCode))
	}
	commits, err := heatmapCounts(ctx, year, "commit_contribution", "author_unix", "count(DISTINCT commit_id)", builder.And(
		builder.Eq{"user_id": user.ID},
		activityUserCondition(opts, "user_id"),
		builder.Exists(builder.Select("1").From("repository").
			Where(builder.Expr("`repository`.id = `commit_contribution`.repo_id").And(repos))),
	))
	if err != nil || len(commits) == 0 {
		return actions, err
	}

	counts := make(map[timeutil.TimeStamp]int64, len(actions)+len(commits))
	for _, point := range append(actions, commits...) {
		counts[point.Timestamp] += point.Contributions
	}
	data := make([]*UserHeatmapData, 0, len(counts))
	for _, ts := range slices.Sorted(maps.Keys(counts)) {
		data = append(data, &UserHeatmapData{Timestamp: ts, Contributions: counts[ts]})
	}
	return data, nil
}

func heatmapCounts(ctx context.Context, year int, table, column, count string, cond builder.Cond) ([]*UserHeatmapData, error) {
	if year > 0 {
		start := time.Date(year, time.January, 1, 0, 0, 0, 0, setting.DefaultUILocation)
		cond = cond.And(builder.Gte{column: start.Unix()}, builder.Lt{column: start.AddDate(1, 0, 0).Unix()})
	} else {
		cond = cond.And(builder.Gt{column: timeutil.TimeStampNow() - (366+7)*86400})
	}

	// Group by 15 minute intervals which will allow the client to accurately shift the timestamp to their timezone.
	// The interval is based on the fact that there are timezones such as UTC +5:30 and UTC +12:45.
	groupBy := column + " / 900 * 900"
	groupByName := "timestamp" // We need this extra case because mssql doesn't allow grouping by alias
	switch {
	case setting.Database.Type.IsMySQL():
		groupBy = column + " DIV 900 * 900"
	case setting.Database.Type.IsMSSQL():
		groupByName = groupBy
	}

	hdata := make([]*UserHeatmapData, 0)
	return hdata, db.GetEngine(ctx).
		Select(groupBy + " AS timestamp, " + count + " as contributions").
		Table(table).
		Where(cond).
		GroupBy(groupByName).
		OrderBy("timestamp").
		Find(&hdata)
}
