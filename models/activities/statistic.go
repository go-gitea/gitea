// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package activities

import (
	"context"
	"fmt"
	"strings"

	"gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	project_model "gitea.dev/models/project"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/structs"
)

// Statistic contains the database statistics
type Statistic struct {
	Counter struct {
		UsersActive, UsersNotActive,
		Org, PublicKey,
		Repo, Watch, Star, Access,
		Issue, IssueClosed, IssueOpen,
		Comment, Oauth, Follow,
		Mirror, Release, AuthSource, Webhook,
		Milestone, Label, HookTask,
		Team, UpdateTask, Project,
		ProjectColumn, Attachment,
		Branches, Tags, CommitStatus int64
		IssueByLabel      []IssueByLabelCount
		IssueByRepository []IssueByRepositoryCount
	}
}

// IssueByLabelCount contains the number of issue group by label
type IssueByLabelCount struct {
	Count int64
	Label string
}

// IssueByRepositoryCount contains the number of issue group by repository
type IssueByRepositoryCount struct {
	Count      int64
	OwnerName  string
	Repository string
}

// GetStatistic returns the database statistics
func GetStatistic(ctx context.Context) (stats Statistic) {
	e := db.GetEngine(ctx)

	stats.Counter.UsersActive = user_model.CountUsers(ctx, &user_model.CountUserFilter{IsActive: optional.Some(true)})
	stats.Counter.UsersNotActive = user_model.CountUsers(ctx, &user_model.CountUserFilter{IsActive: optional.Some(false)})
	stats.Counter.Org, _ = db.Count[organization.Organization](ctx, organization.FindOrgOptions{IncludeVisibility: structs.VisibleTypePrivate})
	stats.Counter.Repo, _ = repo_model.CountRepositories(ctx, repo_model.CountRepositoryOptions{})
	stats.Counter.Tags, _ = e.Where("is_draft=?", false).Count(new(repo_model.Release))
	stats.Counter.AuthSource, _ = db.Count[auth.Source](ctx, auth.FindSourcesOptions{})

	simpleCounters := []struct {
		table string
		dest  *int64
	}{
		{"public_key", &stats.Counter.PublicKey},
		{"watch", &stats.Counter.Watch},
		{"star", &stats.Counter.Star},
		{"access", &stats.Counter.Access},
		{"branch", &stats.Counter.Branches},
		{"commit_status", &stats.Counter.CommitStatus},
		{"comment", &stats.Counter.Comment},
		{"follow", &stats.Counter.Follow},
		{"mirror", &stats.Counter.Mirror},
		{"release", &stats.Counter.Release},
		{"webhook", &stats.Counter.Webhook},
		{"milestone", &stats.Counter.Milestone},
		{"label", &stats.Counter.Label},
		{"hook_task", &stats.Counter.HookTask},
		{"team", &stats.Counter.Team},
		{"attachment", &stats.Counter.Attachment},
		{"project", &stats.Counter.Project},
		{(project_model.Column{}).TableName(), &stats.Counter.ProjectColumn},
	}
	parts := make([]string, len(simpleCounters))
	for i, c := range simpleCounters {
		parts[i] = fmt.Sprintf("SELECT %d AS idx, COUNT(*) AS cnt FROM `%s`", i, c.table)
	}
	var countRows []struct {
		Idx int
		Cnt int64
	}
	if err := e.SQL(strings.Join(parts, " UNION ALL ")).Find(&countRows); err == nil {
		for _, row := range countRows {
			if row.Idx >= 0 && row.Idx < len(simpleCounters) {
				*simpleCounters[row.Idx].dest = row.Cnt
			}
		}
	}

	if setting.Metrics.EnabledIssueByLabel {
		stats.Counter.IssueByLabel = []IssueByLabelCount{}
		_ = e.Select("COUNT(*) AS count, l.name AS label").
			Join("LEFT", "label l", "l.id=il.label_id").
			Table("issue_label il").
			GroupBy("l.name").
			Find(&stats.Counter.IssueByLabel)
	}

	if setting.Metrics.EnabledIssueByRepository {
		stats.Counter.IssueByRepository = []IssueByRepositoryCount{}
		_ = e.Select("COUNT(*) AS count, r.owner_name, r.name AS repository").
			Join("LEFT", "repository r", "r.id=i.repo_id").
			Table("issue i").
			GroupBy("r.owner_name, r.name").
			Find(&stats.Counter.IssueByRepository)
	}

	var issueCounts []struct {
		Count    int64
		IsClosed bool
	}
	_ = e.Select("COUNT(*) AS count, is_closed").Table("issue").GroupBy("is_closed").Find(&issueCounts)
	for _, c := range issueCounts {
		if c.IsClosed {
			stats.Counter.IssueClosed = c.Count
		} else {
			stats.Counter.IssueOpen = c.Count
		}
	}
	stats.Counter.Issue = stats.Counter.IssueClosed + stats.Counter.IssueOpen
	return stats
}
