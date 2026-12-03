// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/modules/actions"
	"gitea.dev/modules/base"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/git"
	"gitea.dev/modules/json"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/translation"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/modules/web/middleware"
	"gitea.dev/routers/common"
	context_module "gitea.dev/services/context"
)

func View(ctx *context_module.Context) {
	ctx.Data["PageIsActions"] = true
	run := resolveCurrentRunForView(ctx)
	if ctx.Written() {
		return
	}
	run.Repo = ctx.Repo.Repository

	jobID := ctx.PathParamInt64("job")
	ctx.Data["JobID"] = jobID // it can be 0 when no job (e.g.: run summary view)

	// Browser tab title, ordered most-specific → least-specific so narrow tabs keep the useful part.
	// Separator matches the " - " used by head.tmpl when joining to PageTitleCommon.
	titleParts := []string{run.Title, run.WorkflowID}
	if jobID > 0 {
		if job, err := actions_model.GetRunJobByRunAndID(ctx, run.ID, jobID); err == nil && job.Name != "" {
			titleParts = append([]string{job.Name}, titleParts...)
		}
	}
	ctx.Data["Title"] = strings.Join(titleParts, " - ")

	attemptNum := ctx.PathParamInt64("attempt")

	// ActionsViewURL is the endpoint for viewing a run (job summary), a job, or a job attempt.
	// It's POST method handler can provide the state data for the frontend rendering.
	switch {
	case attemptNum > 0:
		ctx.Data["ActionsViewURL"] = fmt.Sprintf("%s/attempts/%d", run.Link(), attemptNum)
	case jobID > 0:
		ctx.Data["ActionsViewURL"] = fmt.Sprintf("%s/jobs/%d", run.Link(), jobID)
	default:
		ctx.Data["ActionsViewURL"] = run.Link()
	}

	ctx.HTML(http.StatusOK, tplViewActions)
}

func ViewWorkflowFile(ctx *context_module.Context) {
	run := getCurrentRunByPathParam(ctx)
	if ctx.Written() {
		return
	}

	if run.IsScopedRun {
		viewScopedWorkflowFile(ctx, run)
		return
	}

	workflowCommitSHA := cmp.Or(run.WorkflowCommitSHA, run.CommitSHA)
	commit, err := ctx.Repo.GitRepo.GetCommit(ctx, workflowCommitSHA)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	rpath, entries, err := actions.ListWorkflows(ctx, ctx.Repo.GitRepo, commit)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	for _, entry := range entries {
		if entry.Name() == run.WorkflowID {
			ctx.Redirect(fmt.Sprintf("%s/src/commit/%s/%s/%s", ctx.Repo.RepoLink, url.PathEscape(workflowCommitSHA), util.PathEscapeSegments(rpath), util.PathEscapeSegments(run.WorkflowID)))
			return
		}
	}
	ctx.NotFound()
}

type LogCursor struct {
	Step     int   `json:"step"`
	Cursor   int64 `json:"cursor"`
	Expanded bool  `json:"expanded"`
}

type ViewRequest struct {
	middleware.FormDefaultValidator
	LogCursors []LogCursor `json:"logCursors"`
}

type ArtifactsViewItem struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	Status      string `json:"status"`
	ExpiresUnix int64  `json:"expiresUnix"`
	PreviewLink string `json:"previewLink,omitempty"`
}

type ViewResponse struct {
	Artifacts []*ArtifactsViewItem `json:"artifacts"`

	State struct {
		Run struct {
			RepoID int64 `json:"repoId"`
			// Link is the canonical HTML URL of the run, e.g. "/owner/repo/actions/runs/123".
			// Used as the base for composing sub-resource URLs (cancel, rerun, artifacts, jobs) that are not attempt-scoped.
			Link string `json:"link"`
			// ViewLink is the attempt-aware URL for navigation, e.g. "/owner/repo/actions/runs/123" for the latest attempt
			// or "/owner/repo/actions/runs/123/attempts/2" for a historical attempt.
			// Use this when the target should reflect the currently-viewed attempt.
			ViewLink            string            `json:"viewLink"`
			Index               int64             `json:"index"` // the per-repository run number, displayed as "#N"
			Title               string            `json:"title"`
			TitleHTML           template.HTML     `json:"titleHTML"`
			Status              string            `json:"status"`
			CanCancel           bool              `json:"canCancel"`
			CanApprove          bool              `json:"canApprove"` // the run needs an approval and the doer has permission to approve
			CanRerun            bool              `json:"canRerun"`
			CanRerunFailed      bool              `json:"canRerunFailed"`
			CanDeleteArtifact   bool              `json:"canDeleteArtifact"`
			Done                bool              `json:"done"`
			WorkflowID          string            `json:"workflowID"`
			WorkflowLink        string            `json:"workflowLink"`
			CanViewWorkflowFile bool              `json:"canViewWorkflowFile"`
			IsSchedule          bool              `json:"isSchedule"`
			RunAttempt          int64             `json:"runAttempt"`
			Attempts            []*ViewRunAttempt `json:"attempts"`
			Jobs                []*ViewJob        `json:"jobs"`
			Commit              ViewCommit        `json:"commit"`
			PullRequest         *ViewPullRequest  `json:"pullRequest,omitempty"`
			// Summary view: run duration and trigger time/event
			Duration     string `json:"duration"`
			TriggeredAt  int64  `json:"triggeredAt"`  // unix seconds for relative time
			TriggerEvent string `json:"triggerEvent"` // e.g. pull_request, push, schedule

			JobSummaries []*ViewJobSummary `json:"jobSummaries,omitempty"`
		} `json:"run"`
		CurrentJob struct {
			Title  string         `json:"title"`
			Detail string         `json:"detail"`
			Steps  []*ViewJobStep `json:"steps"`
		} `json:"currentJob"`
	} `json:"state"`
	Logs struct {
		StepsLog []*ViewStepLog `json:"stepsLog"`
	} `json:"logs"`
}

type ViewJob struct {
	ID       int64    `json:"id"`
	Link     string   `json:"link"`
	JobID    string   `json:"jobId,omitempty"`
	Name     string   `json:"name"`
	Status   string   `json:"status"`
	CanRerun bool     `json:"canRerun"`
	Duration string   `json:"duration"`
	Needs    []string `json:"needs,omitempty"`

	ParentJobID int64 `json:"parentJobID"`

	// Reusable workflow caller fields. Zero/empty for non-caller jobs.
	IsReusableCaller bool   `json:"isReusableCaller"`
	CallUses         string `json:"callUses,omitempty"`
}

type ViewJobSummary struct {
	JobID       int64         `json:"jobId"`
	JobName     string        `json:"jobName"`
	SummaryHTML template.HTML `json:"summaryHTML"`
}

type ViewRunAttempt struct {
	Attempt           int64  `json:"attempt"`
	Status            string `json:"status"`
	Done              bool   `json:"done"`
	Link              string `json:"link"`
	Current           bool   `json:"current"`
	Latest            bool   `json:"latest"`
	TriggeredAt       int64  `json:"triggeredAt"`
	TriggerUserName   string `json:"triggerUserName"`
	TriggerUserLink   string `json:"triggerUserLink"`
	TriggerUserAvatar string `json:"triggerUserAvatar"`
}

type ViewPullRequest struct {
	Index string `json:"index"`
	Link  string `json:"link"`
}

type ViewCommit struct {
	ShortSha string     `json:"shortSHA"`
	Link     string     `json:"link"`
	Pusher   ViewUser   `json:"pusher"`
	Branch   ViewBranch `json:"branch"`
}

type ViewUser struct {
	DisplayName string `json:"displayName"`
	Link        string `json:"link"`
	AvatarLink  string `json:"avatarLink,omitempty"`
}

type ViewBranch struct {
	Name      string `json:"name"`
	Link      string `json:"link"`
	IsDeleted bool   `json:"isDeleted"`
}

type ViewJobStep struct {
	Summary  string `json:"summary"`
	Duration string `json:"duration"`
	Status   string `json:"status"`
	Depth    int    `json:"depth"` // how many composite actions enclose the step, its enclosing step being the nearest earlier one with depth-1
}

type ViewStepLog struct {
	Step   int                `json:"step"`
	Cursor int64              `json:"cursor"`
	Lines  []*ViewStepLogLine `json:"lines"`
}

type ViewStepLogLine struct {
	Index     int64   `json:"index"`
	Message   string  `json:"message"`
	Timestamp float64 `json:"timestamp"`
	AfterStep int     `json:"afterStep,omitempty"` // the step of the composite action logged before the line, which shows after it
}

func viewPullRequestFromRun(ctx context.Context, run *actions_model.ActionRun, prPayload *api.PullRequestPayload) *ViewPullRequest {
	if run.Repo == nil {
		return nil
	}
	refName := git.RefName(run.Ref)
	if refName.IsPull() {
		return &ViewPullRequest{
			Index: "#" + refName.ShortName(),
			Link:  run.RefLink(),
		}
	}
	if prPayload != nil && prPayload.Index > 0 {
		return &ViewPullRequest{
			Index: fmt.Sprintf("#%d", prPayload.Index),
			Link:  fmt.Sprintf("%s/pulls/%d", run.Repo.Link(), prPayload.Index),
		}
	}
	// Push-triggered run: surface an open PR whose head matches this branch so
	// users coming from a PR's check details can navigate back to it.
	if refName.IsBranch() {
		prs, err := issues_model.GetUnmergedPullRequestsByHeadInfo(ctx, run.RepoID, refName.ShortName())
		if err != nil {
			log.Error("GetUnmergedPullRequestsByHeadInfo: %v", err)
		} else if len(prs) == 1 {
			pr := prs[0]
			if err := pr.LoadBaseRepo(ctx); err != nil {
				log.Error("LoadBaseRepo: %v", err)
				return nil
			}
			return &ViewPullRequest{
				Index: fmt.Sprintf("#%d", pr.Index),
				Link:  fmt.Sprintf("%s/pulls/%d", pr.BaseRepo.Link(), pr.Index),
			}
		}
	}
	return nil
}

func viewSummaryBranchFromRun(ctx context.Context, run *actions_model.ActionRun, prPayload *api.PullRequestPayload) ViewBranch {
	refName := git.RefName(run.Ref)
	if prPayload != nil && prPayload.PullRequest != nil && prPayload.PullRequest.Head != nil {
		head := prPayload.PullRequest.Head
		name := head.Name
		if name == "" {
			name = git.RefName(head.Ref).ShortName()
		}
		if head.Repository != nil && run.Repo != nil && head.RepoID > 0 && head.RepoID != run.Repo.ID {
			ownerName := ""
			if head.Repository.Owner != nil {
				ownerName = head.Repository.Owner.UserName
			} else if head.Repository.FullName != "" {
				ownerName, _, _ = strings.Cut(head.Repository.FullName, "/")
			}
			if ownerName != "" && !strings.Contains(name, ":") {
				name = ownerName + ":" + name
			}
		}
		link := ""
		if head.Repository != nil && head.Ref != "" {
			repoLink := head.Repository.Link
			if repoLink == "" {
				repoLink = head.Repository.HTMLURL
			}
			if repoLink != "" {
				link = repoLink + "/src/" + git.RefName(head.Ref).RefWebLinkPath()
			}
		}
		return ViewBranch{Name: name, Link: link}
	}

	branch := ViewBranch{
		Name: run.PrettyRef(),
		Link: run.RefLink(),
	}
	if refName.IsBranch() {
		refBranchExists, _ := git_model.IsBranchExist(ctx, run.RepoID, refName.ShortName())
		branch.IsDeleted = !refBranchExists
	}
	return branch
}

// actionsSummaryRefCacheTTL bounds how long the resolved PR/branch summary is
// cached. ViewPost is polled every second, but this metadata is stable for a
// run, so a short TTL collapses the repeated DB lookups while staying fresh
// enough for the navigation links.
const actionsSummaryRefCacheTTL = 10 // seconds

type viewSummaryRefInfo struct {
	PullRequest *ViewPullRequest `json:"pullRequest"`
	Branch      ViewBranch       `json:"branch"`
}

// getViewSummaryRefInfo resolves the run's pull request and head branch summary,
// caching the result briefly so the per-second poll does not hit the database on
// every request (GetUnmergedPullRequestsByHeadInfo / GetBranch).
func getViewSummaryRefInfo(ctx context.Context, run *actions_model.ActionRun) viewSummaryRefInfo {
	compute := func() viewSummaryRefInfo {
		// parse the event payload once and share it between both resolvers
		prPayload, _ := run.GetPullRequestEventPayload() // nil unless this is a pull request event
		return viewSummaryRefInfo{
			PullRequest: viewPullRequestFromRun(ctx, run, prPayload),
			Branch:      viewSummaryBranchFromRun(ctx, run, prPayload),
		}
	}
	c := cache.GetCache()
	if c == nil {
		return compute()
	}
	cacheKey := fmt.Sprintf("actions_run_summary_ref:%d", run.ID)
	if cached, ok := c.Get(cacheKey); ok && cached != "" {
		var info viewSummaryRefInfo
		if err := json.Unmarshal([]byte(cached), &info); err == nil {
			return info
		}
	}
	info := compute()
	if data, err := json.Marshal(info); err == nil {
		_ = c.Put(cacheKey, string(data), actionsSummaryRefCacheTTL)
	}
	return info
}

func ViewPost(ctx *context_module.Context) {
	run, attempt, jobs := getCurrentRunJobsByPathParam(ctx)
	if ctx.Written() {
		return
	}
	if err := run.LoadAttributes(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	resp := &ViewResponse{}
	fillViewRunResponseSummary(ctx, resp, run, attempt, jobs)
	if ctx.Written() {
		return
	}
	fillViewRunResponseCurrentJob(ctx, resp, run, jobs)
	if ctx.Written() {
		return
	}
	ctx.JSON(http.StatusOK, resp)
}

func fillViewRunResponseSummary(ctx *context_module.Context, resp *ViewResponse, run *actions_model.ActionRun, attempt *actions_model.ActionRunAttempt, jobs []*actions_model.ActionRunJob) {
	resp.State.Run.RepoID = ctx.Repo.Repository.ID
	resp.State.Run.Index = run.Index
	// the title for the "run" is from the commit message
	resp.State.Run.Title = run.Title
	resp.State.Run.TitleHTML = templates.NewRenderUtils(ctx).RenderCommitMessage(run.Title, ctx.Repo.Repository)
	resp.State.Run.Link = run.Link()
	resp.State.Run.ViewLink = getRunViewLink(run, attempt)
	resp.State.Run.Attempts = make([]*ViewRunAttempt, 0)
	// Legacy runs (LatestAttemptID == 0) have no attempt; their artifacts and summaries all
	// share run_attempt_id=0, so passing 0 here scopes to this run's legacy rows only.
	var runAttemptID int64
	var effectiveStatus actions_model.Status
	if attempt != nil {
		runAttemptID = attempt.ID
		effectiveStatus = attempt.Status
		resp.State.Run.RunAttempt = attempt.Attempt
		resp.State.Run.Duration = attempt.Duration().String()
		resp.State.Run.TriggeredAt = attempt.Created.AsTime().Unix()
	} else {
		effectiveStatus = run.Status
		resp.State.Run.Duration = run.Duration().String()
		resp.State.Run.TriggeredAt = run.Created.AsTime().Unix()
	}
	// Latest when the run has no attempts yet (legacy) or the viewed attempt is the run's latest.
	isLatestAttempt := run.LatestAttemptID == 0 || runAttemptID == run.LatestAttemptID

	resp.State.Run.Status = effectiveStatus.String()
	resp.State.Run.Done = effectiveStatus.IsDone()

	// Hide the Cancel button once a cancel is already in cancelling progress
	resp.State.Run.CanCancel = isLatestAttempt && !resp.State.Run.Done && !effectiveStatus.IsCancelling() && ctx.Repo.Permission.CanWrite(unit.TypeActions)
	resp.State.Run.CanApprove = isLatestAttempt && run.IsAwaitingApproval() && ctx.Repo.Permission.CanWrite(unit.TypeActions)
	resp.State.Run.CanRerun = isLatestAttempt && resp.State.Run.Done && len(jobs) > 0 && ctx.Repo.Permission.CanWrite(unit.TypeActions)
	resp.State.Run.CanDeleteArtifact = resp.State.Run.Done && ctx.Repo.Permission.CanWrite(unit.TypeActions)
	if resp.State.Run.CanRerun {
		for _, job := range jobs {
			if job.Status == actions_model.StatusFailure || job.Status == actions_model.StatusCancelled {
				resp.State.Run.CanRerunFailed = true
				break
			}
		}
	}
	resp.State.Run.WorkflowID = run.WorkflowID
	if isLatestAttempt {
		resp.State.Run.WorkflowLink = run.WorkflowLink()
	}
	resp.State.Run.CanViewWorkflowFile = true
	if run.IsScopedRun {
		// For a scoped run the workflow file lives in the source repo; only show its link when the viewer can read that repo.
		resp.State.Run.CanViewWorkflowFile = canViewScopedWorkflowFile(ctx, run)
	}
	resp.State.Run.IsSchedule = run.IsSchedule()
	resp.State.Run.Jobs = make([]*ViewJob, 0, len(jobs)) // marshal to '[]' instead fo 'null' in json
	for _, v := range jobs {
		resp.State.Run.Jobs = append(resp.State.Run.Jobs, &ViewJob{
			ID:       v.ID,
			Link:     fmt.Sprintf("%s/jobs/%d", run.Link(), v.ID),
			JobID:    v.JobID,
			Name:     v.Name,
			Status:   v.Status.String(),
			CanRerun: resp.State.Run.CanRerun,
			Duration: v.Duration().String(),
			Needs:    v.Needs,

			IsReusableCaller: v.IsReusableCaller,
			ParentJobID:      v.ParentJobID,
			CallUses:         v.CallUses,
		})
	}

	attempts, err := actions_model.ListRunAttemptsByRunID(ctx, run.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if err := attempts.LoadTriggerUser(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	for _, runAttempt := range attempts {
		resp.State.Run.Attempts = append(resp.State.Run.Attempts, &ViewRunAttempt{
			Attempt:           runAttempt.Attempt,
			Status:            runAttempt.Status.String(),
			Done:              runAttempt.Status.IsDone(),
			Link:              getRunViewLink(run, runAttempt),
			Current:           runAttempt.ID == runAttemptID,
			Latest:            runAttempt.ID == run.LatestAttemptID,
			TriggeredAt:       runAttempt.Created.AsTime().Unix(),
			TriggerUserName:   runAttempt.TriggerUser.GetDisplayName(),
			TriggerUserLink:   runAttempt.TriggerUser.HomeLink(),
			TriggerUserAvatar: runAttempt.TriggerUser.AvatarLinkWithSize(ctx, 16),
		})
	}

	pusher := ViewUser{
		DisplayName: run.TriggerUser.GetDisplayName(),
		Link:        run.TriggerUser.HomeLink(),
		AvatarLink:  run.TriggerUser.AvatarLinkWithSize(ctx, 16),
	}

	refInfo := getViewSummaryRefInfo(ctx, run)
	resp.State.Run.Commit = ViewCommit{
		ShortSha: base.ShortSha(run.CommitSHA),
		Link:     fmt.Sprintf("%s/commit/%s", run.Repo.Link(), run.CommitSHA),
		Pusher:   pusher,
		Branch:   refInfo.Branch,
	}
	resp.State.Run.PullRequest = refInfo.PullRequest
	resp.State.Run.TriggerEvent = run.TriggerEvent

	// Each step's markdown is rendered independently so an unclosed construct
	// in one step can't bleed into the next.
	// On a single-job view only that job's summaries are needed; the run view shows all.
	// Scoping server-side avoids rendering every job's markdown on each 1s poll.
	summaries, err := actions_model.ListActionRunJobSummaries(ctx, ctx.Repo.Repository.ID, run.ID, runAttemptID, ctx.PathParamInt64("job"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if len(summaries) > 0 {
		jobNameByID := map[int64]string{0: run.WorkflowID} // a workflow-level summary, such as an invalid workflow file
		for _, j := range jobs {
			jobNameByID[j.ID] = j.Name
		}
		renderUtils := templates.NewRenderUtils(ctx)
		var current *ViewJobSummary
		for _, s := range summaries {
			if s.ContentType != actions_model.JobSummaryContentTypeMarkdown {
				log.Warn("Skip unsupported job summary content type %q for run %d job %d step %d", s.ContentType, s.RunID, s.JobID, s.StepIndex)
				continue
			}
			if current == nil || current.JobID != s.JobID {
				current = &ViewJobSummary{JobID: s.JobID, JobName: jobNameByID[s.JobID]}
				resp.State.Run.JobSummaries = append(resp.State.Run.JobSummaries, current)
			}
			current.SummaryHTML += renderUtils.MarkdownToHtml(s.Content)
		}
	}

	arts, err := actions_model.ListUploadedArtifactsMetaByRunAttempt(ctx, ctx.Repo.Repository.ID, run.ID, runAttemptID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	resp.Artifacts = make([]*ArtifactsViewItem, 0, len(arts))
	for _, art := range arts {
		allowPreview := ctx.IsSigned && isArtifactPreviewSizeAllowed(art.FileSize)
		previewLink := fmt.Sprintf("%s/actions/artifacts/%d/preview", ctx.Repo.RepoLink, art.ID)
		resp.Artifacts = append(resp.Artifacts, &ArtifactsViewItem{
			Name:        art.ArtifactName,
			Size:        art.FileSize,
			Status:      util.Iif(art.Status == actions_model.ArtifactStatusExpired, "expired", "completed"),
			ExpiresUnix: int64(art.ExpiredUnix),
			PreviewLink: util.Iif(allowPreview, previewLink, ""),
		})
	}
}

func fillViewRunResponseCurrentJob(ctx *context_module.Context, resp *ViewResponse, run *actions_model.ActionRun, jobs []*actions_model.ActionRunJob) {
	req := web.GetForm[*ViewRequest](ctx)
	current, hasPathParam := findCurrentJobByPathParam(ctx, jobs)
	if current == nil {
		if hasPathParam {
			ctx.NotFound()
		}
		return
	}

	var task *actions_model.ActionTask
	if effectiveTaskID := current.EffectiveTaskID(); effectiveTaskID > 0 {
		var err error
		task, err = actions_model.GetTaskByID(ctx, effectiveTaskID)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		task.Job = current
		if err := task.LoadAttributes(ctx); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	resp.State.CurrentJob.Title = current.Name
	resp.State.CurrentJob.Detail = current.Status.LocaleString(ctx.Locale)
	if run.IsAwaitingApproval() {
		resp.State.CurrentJob.Detail = ctx.Locale.TrString("actions.need_approval_desc")
	} else if detail := describePendingJobDetail(ctx, current, jobs); detail != "" {
		resp.State.CurrentJob.Detail = detail
	}
	resp.State.CurrentJob.Steps = make([]*ViewJobStep, 0) // marshal to '[]' instead fo 'null' in json
	resp.Logs.StepsLog = make([]*ViewStepLog, 0)          // marshal to '[]' instead fo 'null' in json
	if task != nil {
		steps, logs, err := convertToViewModel(ctx, ctx.Locale, req.LogCursors, task)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		resp.State.CurrentJob.Steps = append(resp.State.CurrentJob.Steps, steps...)
		resp.Logs.StepsLog = append(resp.Logs.StepsLog, logs...)
	}
}

// describePendingJobDetail explains why a pending or waiting job has not started, or returns an empty string when it can't tell
func describePendingJobDetail(ctx *context_module.Context, current *actions_model.ActionRunJob, jobs []*actions_model.ActionRunJob) string {
	switch {
	case current.Status.IsPending():
		if pending := pendingNeeds(current, jobs); len(pending) > 0 {
			return ctx.Locale.TrString("actions.runs.waiting_for_dependent_jobs", strings.Join(pending, ", "))
		}
	case current.Status.IsWaiting() && !current.IsReusableCaller: // a caller waits on its called jobs, never on a runner
		// A waiting job has no runner to pick it up yet. A busy runner is still
		// "online", so distinguish three cases: no runner online at all, online
		// runners but none match the labels, and a matching runner that is busy.
		runners, err := db.Find[actions_model.ActionRunner](ctx, actions_model.FindRunnerOptions{
			RepoID:        current.RepoID,
			IsOnline:      optional.Some(true),
			WithAvailable: true,
		})
		if err != nil {
			log.Error("FindRunners for job %d: %v", current.ID, err)
			return ""
		}
		hasOnlineRunner, hasMatchingRunner := false, false
		for _, runner := range runners {
			if runner.IsDisabled {
				continue
			}
			hasOnlineRunner = true
			if runner.CanMatchLabels(current.RunsOn) {
				hasMatchingRunner = true
				break
			}
		}
		switch {
		case !hasOnlineRunner:
			return ctx.Locale.TrString("actions.runs.no_runner_online")
		case !hasMatchingRunner:
			return ctx.Locale.TrString("actions.runs.no_matching_online_runner_helper", strings.Join(current.RunsOn, ", "))
		default:
			// A matching runner exists but hasn't claimed the job, so it is busy.
			return ctx.Locale.TrString("actions.runs.waiting_for_available_runner")
		}
	}
	return ""
}

// pendingNeeds returns the `needs` keys of jobs the given job depends on that
// have not finished yet, scoped to the same parent job (matrix expansions of a
// need are all required to be done). Unresolved needs are treated as pending.
func pendingNeeds(current *actions_model.ActionRunJob, jobs []*actions_model.ActionRunJob) []string {
	var pending []string
	for _, need := range current.Needs {
		found, allDone := false, true
		for _, job := range jobs {
			if job.ParentJobID != current.ParentJobID || job.JobID != need {
				continue
			}
			found = true
			if !job.Status.IsDone() {
				allDone = false
				break
			}
		}
		if !found || !allDone {
			pending = append(pending, need)
		}
	}
	return pending
}

func convertToViewModel(ctx context.Context, locale translation.Locale, cursors []LogCursor, task *actions_model.ActionTask) ([]*ViewJobStep, []*ViewStepLog, error) {
	var viewJobs []*ViewJobStep
	var logs []*ViewStepLog

	steps := actions.FullSteps(task)

	for _, v := range steps {
		status := v.Status
		if task.Status == actions_model.StatusCancelling && status.IsRunning() {
			status = actions_model.StatusCancelling
		}
		viewJobs = append(viewJobs, &ViewJobStep{
			Summary:  v.Name,
			Duration: v.Duration().String(),
			Status:   util.Iif(status.IsWaiting(), actions_model.StatusPending, status).String(),
			Depth:    v.CompositeDepth(),
		})
	}

	for _, cursor := range cursors {
		if !cursor.Expanded || cursor.Step < 0 || cursor.Step >= len(steps) {
			continue
		}

		step := steps[cursor.Step]
		subSteps := subStepLogs(steps, cursor.Step)

		// if task log is expired, return a consistent log line
		if task.LogExpired {
			if cursor.Cursor == 0 {
				logs = append(logs, &ViewStepLog{
					Step:   cursor.Step,
					Cursor: 1,
					Lines: []*ViewStepLogLine{
						{
							Index:   1,
							Message: locale.TrString("actions.runs.expire_log_message"),
							// Timestamp doesn't mean anything when the log is expired.
							// Set it to the task's updated time since it's probably the time when the log has expired.
							Timestamp: float64(task.Updated.AsTime().UnixNano()) / float64(time.Second),
						},
					},
				})
			}
			continue
		}

		logLines := make([]*ViewStepLogLine, 0) // marshal to '[]' instead fo 'null' in json
		var read int64

		index := step.LogIndex + cursor.Cursor
		validCursor := cursor.Cursor >= 0 &&
			// !(cursor.Cursor < step.LogLength) when the frontend tries to fetch next line before it's ready.
			// So return the same cursor and empty lines to let the frontend retry.
			cursor.Cursor < step.LogLength &&
			// !(index < task.LogIndexes[index]) when task data is older than step data.
			// It can be fixed by making sure write/read tasks and steps in the same transaction,
			// but it's easier to just treat it as fetching the next line before it's ready.
			index < int64(len(task.LogIndexes))

		if validCursor {
			length := step.LogLength - cursor.Cursor
			offset := task.LogIndexes[index]
			logRows, err := actions.ReadLogs(ctx, task.LogInStorage, task.LogFilename, offset, length)
			if err != nil {
				return nil, nil, fmt.Errorf("actions.ReadLogs: %w", err)
			}

			read = int64(len(logRows))
			for i, row := range logRows {
				line := &ViewStepLogLine{
					Index:     cursor.Cursor + int64(i) + 1, // start at 1
					Message:   row.Content,
					Timestamp: float64(row.Time.AsTime().UnixNano()) / float64(time.Second),
				}
				if !placeAfterSubSteps(line, index+int64(i), subSteps) {
					continue // shown as the log of the sub-step, keeping the line numbers of the step
				}
				logLines = append(logLines, line)
			}
		}

		logs = append(logs, &ViewStepLog{
			Step:   cursor.Step,
			Cursor: cursor.Cursor + read,
			Lines:  logLines,
		})
	}

	return viewJobs, logs, nil
}

type subStepLog struct {
	step       int
	start, end int64
}

// subStepLogs returns in log order the logs of the steps of the composite action run by steps[idx], which follow it with a greater depth
func subStepLogs(steps []*actions_model.ActionTaskStep, idx int) (logs []subStepLog) {
	depth := steps[idx].CompositeDepth()
	for i, v := range steps[idx+1:] {
		if v.CompositeDepth() <= depth {
			break
		}
		if v.CompositeDepth() == depth+1 && v.LogLength > 0 {
			logs = append(logs, subStepLog{step: idx + 1 + i, start: v.LogIndex, end: v.LogIndex + v.LogLength})
		}
	}
	return logs
}

// placeAfterSubSteps sets the sub-step a line of a composite action's log at index follows, false when the line belongs to one
func placeAfterSubSteps(line *ViewStepLogLine, index int64, subSteps []subStepLog) bool {
	for _, v := range subSteps {
		if index >= v.end {
			line.AfterStep = v.step
		} else if index >= v.start {
			return false
		}
	}
	return true
}

func Logs(ctx *context_module.Context) {
	run := getCurrentRunByPathParam(ctx)
	if ctx.Written() {
		return
	}
	jobID := ctx.PathParamInt64("job")

	if err := common.DownloadActionsRunJobLogsWithID(ctx.Base, ctx.Repo.Repository, run.ID, jobID); err != nil {
		ctx.ServerErrorAuto(err)
	}
}

// viewScopedWorkflowFile redirects to the scoped workflow file in its SOURCE repo.
func viewScopedWorkflowFile(ctx *context_module.Context, run *actions_model.ActionRun) {
	sourceRepo, err := repo_model.GetRepositoryByID(ctx, run.WorkflowRepoID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	perm, err := access_model.GetDoerRepoPermission(ctx, sourceRepo, ctx.Doer)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if !perm.CanRead(unit.TypeCode) {
		ctx.NotFound()
		return
	}

	sourceGitRepo, err := git.OpenRepository(ctx, sourceRepo)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	defer sourceGitRepo.Close()

	commit, err := sourceGitRepo.GetCommit(ctx, run.WorkflowCommitSHA)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	rpath, entries, err := actions.ListScopedWorkflows(ctx, sourceGitRepo, commit)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	for _, entry := range entries {
		if entry.Name() == run.WorkflowID {
			ctx.Redirect(fmt.Sprintf("%s/src/commit/%s/%s/%s", sourceRepo.Link(), url.PathEscape(run.WorkflowCommitSHA), util.PathEscapeSegments(rpath), util.PathEscapeSegments(run.WorkflowID)))
			return
		}
	}
	ctx.NotFound()
}

// canViewScopedWorkflowFile reports whether the viewer may follow the "Workflow file" link of a scoped run.
func canViewScopedWorkflowFile(ctx *context_module.Context, run *actions_model.ActionRun) bool {
	sourceRepo, err := repo_model.GetRepositoryByID(ctx, run.WorkflowRepoID)
	if err != nil {
		return false
	}
	perm, err := access_model.GetDoerRepoPermission(ctx, sourceRepo, ctx.Doer)
	if err != nil {
		log.Error("GetUserRepoPermission: %v", err)
		return false
	}
	return perm.CanRead(unit.TypeCode)
}
