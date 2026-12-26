// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package metrics

import (
	"context"
	"runtime"
	"strconv"

	runnerv1 "gitea.dev/actionslib/runner/v1"
	actions_model "gitea.dev/models/actions"
	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"

	"github.com/prometheus/client_golang/prometheus"
)

const namespace = "gitea_"

// Collector implements the prometheus.Collector interface and
// exposes gitea metrics for prometheus
type Collector struct {
	Accesses                *prometheus.Desc
	ActionsRunners          *prometheus.Desc
	ActionsRunnerBusy       *prometheus.Desc
	ActionsRunnerDisabled   *prometheus.Desc
	ActionsRunnerInfo       *prometheus.Desc
	ActionsRunnerLastOnline *prometheus.Desc
	ActionsRunnerOnline     *prometheus.Desc
	Attachments             *prometheus.Desc
	BuildInfo               *prometheus.Desc
	Comments                *prometheus.Desc
	Follows                 *prometheus.Desc
	HookTasks               *prometheus.Desc
	Issues                  *prometheus.Desc
	IssuesOpen              *prometheus.Desc
	IssuesClosed            *prometheus.Desc
	IssuesByLabel           *prometheus.Desc
	IssuesByRepository      *prometheus.Desc
	Labels                  *prometheus.Desc
	LoginSources            *prometheus.Desc
	Milestones              *prometheus.Desc
	Mirrors                 *prometheus.Desc
	Oauths                  *prometheus.Desc
	Organizations           *prometheus.Desc
	Projects                *prometheus.Desc
	ProjectColumns          *prometheus.Desc
	PublicKeys              *prometheus.Desc
	Releases                *prometheus.Desc
	Repositories            *prometheus.Desc
	Stars                   *prometheus.Desc
	Teams                   *prometheus.Desc
	UpdateTasks             *prometheus.Desc
	Users                   *prometheus.Desc
	Watches                 *prometheus.Desc
	Webhooks                *prometheus.Desc
}

// NewCollector returns a new Collector with all prometheus.Desc initialized
func NewCollector() Collector {
	return Collector{
		Accesses: prometheus.NewDesc(
			namespace+"accesses",
			"Number of Accesses",
			nil, nil,
		),
		ActionsRunners: prometheus.NewDesc(
			namespace+"actions_runners",
			"Number of Actions runners",
			[]string{"status", "disabled"}, nil,
		),
		ActionsRunnerBusy: prometheus.NewDesc(
			namespace+"actions_runner_busy",
			"Whether the Actions runner is busy",
			[]string{"id"}, nil,
		),
		ActionsRunnerDisabled: prometheus.NewDesc(
			namespace+"actions_runner_disabled",
			"Whether the Actions runner is disabled",
			[]string{"id"}, nil,
		),
		ActionsRunnerInfo: prometheus.NewDesc(
			namespace+"actions_runner_info",
			"Actions runner metadata",
			[]string{"id", "name", "scope", "version"}, nil,
		),
		ActionsRunnerLastOnline: prometheus.NewDesc(
			namespace+"actions_runner_last_online_timestamp_seconds",
			"Unix timestamp when the Actions runner was last online",
			[]string{"id"}, nil,
		),
		ActionsRunnerOnline: prometheus.NewDesc(
			namespace+"actions_runner_online",
			"Whether the Actions runner is online",
			[]string{"id"}, nil,
		),
		Attachments: prometheus.NewDesc(
			namespace+"attachments",
			"Number of Attachments",
			nil, nil,
		),
		BuildInfo: prometheus.NewDesc(
			namespace+"build_info",
			"Build information",
			[]string{
				"goarch",
				"goos",
				"goversion",
				"version",
			}, nil,
		),
		Comments: prometheus.NewDesc(
			namespace+"comments",
			"Number of Comments",
			nil, nil,
		),
		Follows: prometheus.NewDesc(
			namespace+"follows",
			"Number of Follows",
			nil, nil,
		),
		HookTasks: prometheus.NewDesc(
			namespace+"hooktasks",
			"Number of HookTasks",
			nil, nil,
		),
		Issues: prometheus.NewDesc(
			namespace+"issues",
			"Number of Issues",
			nil, nil,
		),
		IssuesByLabel: prometheus.NewDesc(
			namespace+"issues_by_label",
			"Number of Issues",
			[]string{"label"}, nil,
		),
		IssuesByRepository: prometheus.NewDesc(
			namespace+"issues_by_repository",
			"Number of Issues",
			[]string{"repository"}, nil,
		),
		IssuesOpen: prometheus.NewDesc(
			namespace+"issues_open",
			"Number of open Issues",
			nil, nil,
		),
		IssuesClosed: prometheus.NewDesc(
			namespace+"issues_closed",
			"Number of closed Issues",
			nil, nil,
		),
		Labels: prometheus.NewDesc(
			namespace+"labels",
			"Number of Labels",
			nil, nil,
		),
		LoginSources: prometheus.NewDesc(
			namespace+"loginsources",
			"Number of LoginSources",
			nil, nil,
		),
		Milestones: prometheus.NewDesc(
			namespace+"milestones",
			"Number of Milestones",
			nil, nil,
		),
		Mirrors: prometheus.NewDesc(
			namespace+"mirrors",
			"Number of Mirrors",
			nil, nil,
		),
		Oauths: prometheus.NewDesc(
			namespace+"oauths",
			"Number of Oauths",
			nil, nil,
		),
		Organizations: prometheus.NewDesc(
			namespace+"organizations",
			"Number of Organizations",
			nil, nil,
		),
		Projects: prometheus.NewDesc(
			namespace+"projects",
			"Number of projects",
			nil, nil,
		),
		ProjectColumns: prometheus.NewDesc(
			namespace+"projects_boards", // TODO: change the key name will affect the consume's result history
			"Number of project columns",
			nil, nil,
		),
		PublicKeys: prometheus.NewDesc(
			namespace+"publickeys",
			"Number of PublicKeys",
			nil, nil,
		),
		Releases: prometheus.NewDesc(
			namespace+"releases",
			"Number of Releases",
			nil, nil,
		),
		Repositories: prometheus.NewDesc(
			namespace+"repositories",
			"Number of Repositories",
			nil, nil,
		),
		Stars: prometheus.NewDesc(
			namespace+"stars",
			"Number of Stars",
			nil, nil,
		),
		Teams: prometheus.NewDesc(
			namespace+"teams",
			"Number of Teams",
			nil, nil,
		),
		UpdateTasks: prometheus.NewDesc(
			namespace+"updatetasks",
			"Number of UpdateTasks",
			nil, nil,
		),
		Users: prometheus.NewDesc(
			namespace+"users",
			"Number of Users",
			[]string{"state"}, nil,
		),
		Watches: prometheus.NewDesc(
			namespace+"watches",
			"Number of Watches",
			nil, nil,
		),
		Webhooks: prometheus.NewDesc(
			namespace+"webhooks",
			"Number of Webhooks",
			nil, nil,
		),
	}
}

// Describe returns all possible prometheus.Desc
func (c Collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.Accesses
	ch <- c.ActionsRunners
	ch <- c.ActionsRunnerBusy
	ch <- c.ActionsRunnerDisabled
	ch <- c.ActionsRunnerInfo
	ch <- c.ActionsRunnerLastOnline
	ch <- c.ActionsRunnerOnline
	ch <- c.Attachments
	ch <- c.BuildInfo
	ch <- c.Comments
	ch <- c.Follows
	ch <- c.HookTasks
	ch <- c.Issues
	ch <- c.IssuesByLabel
	ch <- c.IssuesByRepository
	ch <- c.IssuesOpen
	ch <- c.IssuesClosed
	ch <- c.Labels
	ch <- c.LoginSources
	ch <- c.Milestones
	ch <- c.Mirrors
	ch <- c.Oauths
	ch <- c.Organizations
	ch <- c.Projects
	ch <- c.ProjectColumns
	ch <- c.PublicKeys
	ch <- c.Releases
	ch <- c.Repositories
	ch <- c.Stars
	ch <- c.Teams
	ch <- c.UpdateTasks
	ch <- c.Users
	ch <- c.Watches
	ch <- c.Webhooks
}

// Collect returns the metrics with values
func (c Collector) Collect(ch chan<- prometheus.Metric) {
	ctx := graceful.GetManager().ShutdownContext()
	stats := activities_model.GetStatistic(ctx)

	ch <- prometheus.MustNewConstMetric(
		c.Accesses,
		prometheus.GaugeValue,
		float64(stats.Counter.Access),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Attachments,
		prometheus.GaugeValue,
		float64(stats.Counter.Attachment),
	)
	ch <- prometheus.MustNewConstMetric(
		c.BuildInfo,
		prometheus.GaugeValue,
		1,
		runtime.GOARCH,
		runtime.GOOS,
		runtime.Version(),
		setting.AppVer,
	)
	ch <- prometheus.MustNewConstMetric(
		c.Comments,
		prometheus.GaugeValue,
		float64(stats.Counter.Comment),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Follows,
		prometheus.GaugeValue,
		float64(stats.Counter.Follow),
	)
	ch <- prometheus.MustNewConstMetric(
		c.HookTasks,
		prometheus.GaugeValue,
		float64(stats.Counter.HookTask),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Issues,
		prometheus.GaugeValue,
		float64(stats.Counter.Issue),
	)
	for _, il := range stats.Counter.IssueByLabel {
		ch <- prometheus.MustNewConstMetric(
			c.IssuesByLabel,
			prometheus.GaugeValue,
			float64(il.Count),
			il.Label,
		)
	}
	for _, ir := range stats.Counter.IssueByRepository {
		ch <- prometheus.MustNewConstMetric(
			c.IssuesByRepository,
			prometheus.GaugeValue,
			float64(ir.Count),
			ir.OwnerName+"/"+ir.Repository,
		)
	}
	ch <- prometheus.MustNewConstMetric(
		c.IssuesClosed,
		prometheus.GaugeValue,
		float64(stats.Counter.IssueClosed),
	)
	ch <- prometheus.MustNewConstMetric(
		c.IssuesOpen,
		prometheus.GaugeValue,
		float64(stats.Counter.IssueOpen),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Labels,
		prometheus.GaugeValue,
		float64(stats.Counter.Label),
	)
	ch <- prometheus.MustNewConstMetric(
		c.LoginSources,
		prometheus.GaugeValue,
		float64(stats.Counter.AuthSource),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Milestones,
		prometheus.GaugeValue,
		float64(stats.Counter.Milestone),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Mirrors,
		prometheus.GaugeValue,
		float64(stats.Counter.Mirror),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Oauths,
		prometheus.GaugeValue,
		float64(stats.Counter.Oauth),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Organizations,
		prometheus.GaugeValue,
		float64(stats.Counter.Org),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Projects,
		prometheus.GaugeValue,
		float64(stats.Counter.Project),
	)
	ch <- prometheus.MustNewConstMetric(
		c.ProjectColumns,
		prometheus.GaugeValue,
		float64(stats.Counter.ProjectColumn),
	)
	ch <- prometheus.MustNewConstMetric(
		c.PublicKeys,
		prometheus.GaugeValue,
		float64(stats.Counter.PublicKey),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Releases,
		prometheus.GaugeValue,
		float64(stats.Counter.Release),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Repositories,
		prometheus.GaugeValue,
		float64(stats.Counter.Repo),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Stars,
		prometheus.GaugeValue,
		float64(stats.Counter.Star),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Teams,
		prometheus.GaugeValue,
		float64(stats.Counter.Team),
	)
	ch <- prometheus.MustNewConstMetric(
		c.UpdateTasks,
		prometheus.GaugeValue,
		float64(stats.Counter.UpdateTask),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Users,
		prometheus.GaugeValue,
		float64(stats.Counter.UsersActive),
		"active", // state label
	)
	ch <- prometheus.MustNewConstMetric(
		c.Users,
		prometheus.GaugeValue,
		float64(stats.Counter.UsersNotActive),
		"inactive", // state label
	)
	ch <- prometheus.MustNewConstMetric(
		c.Watches,
		prometheus.GaugeValue,
		float64(stats.Counter.Watch),
	)
	ch <- prometheus.MustNewConstMetric(
		c.Webhooks,
		prometheus.GaugeValue,
		float64(stats.Counter.Webhook),
	)

	if setting.Actions.Enabled {
		c.collectActionsRunners(ctx, ch)
	}
}

func (c Collector) collectActionsRunners(ctx context.Context, ch chan<- prometheus.Metric) {
	counts, err := actions_model.CountRunnersByStatus(ctx)
	if err != nil {
		log.Error("CountRunnersByStatus: %v", err)
	} else {
		var enabledCounts, disabledCounts actions_model.RunnerStatusCounts
		for _, row := range counts {
			if row.IsDisabled {
				disabledCounts = row
			} else {
				enabledCounts = row
			}
		}
		for _, group := range []struct {
			disabled string
			counts   actions_model.RunnerStatusCounts
		}{
			{"false", enabledCounts},
			{"true", disabledCounts},
		} {
			ch <- prometheus.MustNewConstMetric(c.ActionsRunners, prometheus.GaugeValue, float64(group.counts.Offline), "offline", group.disabled)
			ch <- prometheus.MustNewConstMetric(c.ActionsRunners, prometheus.GaugeValue, float64(group.counts.Idle), "idle", group.disabled)
			ch <- prometheus.MustNewConstMetric(c.ActionsRunners, prometheus.GaugeValue, float64(group.counts.Active), "active", group.disabled)
		}
	}

	if !setting.Metrics.EnabledActionsRunners {
		return
	}

	runners, err := db.Find[actions_model.ActionRunner](ctx, actions_model.FindRunnerOptions{
		Ephemeral: optional.Some(false),
	})
	if err != nil {
		log.Error("Find persistent runners for metrics: %v", err)
		return
	}
	if err := actions_model.RunnerList(runners).LoadOwners(ctx); err != nil {
		log.Error("LoadOwners for runner metrics: %v", err)
		return
	}

	for _, runner := range runners {
		id := strconv.FormatInt(runner.ID, 10)
		var online, busy, disabled float64
		if runner.IsOnline() {
			online = 1
		}
		if runner.Status() == runnerv1.RunnerStatus_RUNNER_STATUS_ACTIVE {
			busy = 1
		}
		if runner.IsDisabled {
			disabled = 1
		}

		ch <- prometheus.MustNewConstMetric(c.ActionsRunnerInfo, prometheus.GaugeValue, 1, id, runner.Name, runnerScope(runner), runner.Version)
		ch <- prometheus.MustNewConstMetric(c.ActionsRunnerOnline, prometheus.GaugeValue, online, id)
		ch <- prometheus.MustNewConstMetric(c.ActionsRunnerBusy, prometheus.GaugeValue, busy, id)
		ch <- prometheus.MustNewConstMetric(c.ActionsRunnerDisabled, prometheus.GaugeValue, disabled, id)
		if runner.LastOnline > 0 {
			ch <- prometheus.MustNewConstMetric(c.ActionsRunnerLastOnline, prometheus.GaugeValue, float64(runner.LastOnline), id)
		}
	}
}

func runnerScope(r *actions_model.ActionRunner) string {
	switch {
	case r.RepoID != 0:
		return "repo"
	case r.OwnerID == 0:
		return "global"
	case r.Owner != nil:
		switch r.Owner.Type {
		case user_model.UserTypeOrganization:
			return "org"
		case user_model.UserTypeIndividual, user_model.UserTypeBot:
			return "user"
		}
	}
	return ""
}
