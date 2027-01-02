// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package structs

import (
	"time"
)

// ActionTask represents a ActionTask
type ActionTask struct {
	// ID is the unique identifier for the action task
	ID int64 `json:"id"`
	// Name is the name of the workflow
	Name string `json:"name"`
	// HeadBranch is the branch that triggered the workflow
	HeadBranch string `json:"head_branch"`
	// HeadSHA is the commit SHA that triggered the workflow
	HeadSHA string `json:"head_sha"`
	// RunNumber is the sequential number of the workflow run
	RunNumber int64 `json:"run_number"`
	// Event is the type of event that triggered the workflow
	Event string `json:"event"`
	// DisplayTitle is the display title for the workflow run
	DisplayTitle string `json:"display_title"`
	// Status indicates the current status of the workflow run
	Status string `json:"status"`
	// WorkflowID is the identifier of the workflow
	WorkflowID string `json:"workflow_id"`
	// URL is the API URL for this workflow run
	URL string `json:"url"`
	// swagger:strfmt date-time
	CreatedAt time.Time `json:"created_at"`
	// swagger:strfmt date-time
	UpdatedAt time.Time `json:"updated_at"`
	// swagger:strfmt date-time
	RunStartedAt time.Time `json:"run_started_at"`
}

// ActionTaskResponse returns a ActionTask
type ActionTaskResponse struct {
	// Entries contains the list of workflow runs
	Entries []*ActionTask `json:"workflow_runs"`
	// TotalCount is the total number of workflow runs
	TotalCount int64 `json:"total_count"`
}

// CreateActionWorkflowDispatch represents the payload for triggering a workflow dispatch event
// swagger:model
type CreateActionWorkflowDispatch struct {
	// required: true
	// example: refs/heads/main
	Ref string `json:"ref" binding:"Required"`
	// required: false
	Inputs map[string]string `json:"inputs,omitempty"`
}

// ActionWorkflow represents a ActionWorkflow
type ActionWorkflow struct {
	// ID is the unique identifier for the workflow
	ID string `json:"id"`
	// Name is the name of the workflow
	Name string `json:"name"`
	// Path is the file path of the workflow
	Path string `json:"path"`
	// State indicates if the workflow is active or disabled
	State string `json:"state"`
	// swagger:strfmt date-time
	CreatedAt time.Time `json:"created_at"`
	// swagger:strfmt date-time
	UpdatedAt time.Time `json:"updated_at"`
	// URL is the API URL for this workflow
	URL string `json:"url"`
	// HTMLURL is the web URL for viewing the workflow
	HTMLURL string `json:"html_url"`
	// BadgeURL is the URL for the workflow badge
	BadgeURL string `json:"badge_url"`
	// swagger:strfmt date-time
	DeletedAt time.Time `json:"deleted_at"`
}

// ActionWorkflowResponse returns a ActionWorkflow
type ActionWorkflowResponse struct {
	Workflows  []*ActionWorkflow `json:"workflows"`
	TotalCount int64             `json:"total_count"`
}

// ActionArtifact represents a ActionArtifact
type ActionArtifact struct {
	ID                 int64              `json:"id"`
	Name               string             `json:"name"`
	SizeInBytes        int64              `json:"size_in_bytes"`
	URL                string             `json:"url"`
	ArchiveDownloadURL string             `json:"archive_download_url"`
	Expired            bool               `json:"expired"`
	WorkflowRun        *ActionWorkflowRun `json:"workflow_run"`

	// swagger:strfmt date-time
	CreatedAt time.Time `json:"created_at"`
	// swagger:strfmt date-time
	UpdatedAt time.Time `json:"updated_at"`
	// swagger:strfmt date-time
	// The date and time when the artifact expires, null if it is kept forever
	ExpiresAt *time.Time `json:"expires_at"`
}

// ActionWorkflowRun represents a WorkflowRun
type ActionWorkflowRun struct {
	ID  int64  `json:"id"`
	URL string `json:"url"`
	// PreviousAttemptURL is the API URL of the previous attempt of this run, e.g. ".../actions/runs/{run_id}/attempts/{attempt-1}".
	// It is set only when the current attempt is > 1 (i.e. a rerun). For the first attempt, or for legacy runs that pre-date ActionRunAttempt, it is null.
	PreviousAttemptURL *string `json:"previous_attempt_url"`
	HTMLURL            string  `json:"html_url"`
	JobsURL            string  `json:"jobs_url"`
	LogsURL            string  `json:"logs_url"`
	ArtifactsURL       string  `json:"artifacts_url"`
	CancelURL          string  `json:"cancel_url"`
	RerunURL           string  `json:"rerun_url"`
	DisplayTitle       string  `json:"display_title"`
	Path               string  `json:"path"`
	Event              string  `json:"event"`
	// RunAttempt is 1-based for runs created after ActionRunAttempt was introduced.
	// A value of 0 is a legacy-only sentinel for runs created before attempts existed
	// and indicates no corresponding /attempts/{n} resource is available.
	RunAttempt     int64                 `json:"run_attempt"`
	RunNumber      int64                 `json:"run_number"`
	RepositoryID   int64                 `json:"repository_id,omitempty"`
	HeadSha        string                `json:"head_sha"`
	HeadBranch     string                `json:"head_branch,omitempty"`
	Status         string                `json:"status"`
	Actor          *User                 `json:"actor,omitempty"`
	TriggerActor   *User                 `json:"trigger_actor,omitempty"`
	Repository     *Repository           `json:"repository,omitempty"`
	HeadRepository *Repository           `json:"head_repository,omitempty"`
	Conclusion     string                `json:"conclusion,omitempty"`
	PullRequests   []*PullRequestMinimal `json:"pull_requests"`
	// swagger:strfmt date-time
	CreatedAt time.Time `json:"created_at"`
	// swagger:strfmt date-time
	UpdatedAt time.Time `json:"updated_at"`
	// swagger:strfmt date-time
	StartedAt time.Time `json:"started_at"`
	// swagger:strfmt date-time
	CompletedAt time.Time `json:"completed_at"`
}

// PullRequestMinimal is the minimal information about a pull request, as
// returned in the `pull_requests` field of a workflow run.
type PullRequestMinimal struct {
	ID     int64                  `json:"id"`
	Number int64                  `json:"number"`
	URL    string                 `json:"url"`
	Head   PullRequestMinimalHead `json:"head"`
	Base   PullRequestMinimalHead `json:"base"`
}

// PullRequestMinimalHead is a minimal description of one side of a pull request.
type PullRequestMinimalHead struct {
	Ref  string                     `json:"ref"`
	SHA  string                     `json:"sha"`
	Repo PullRequestMinimalHeadRepo `json:"repo"`
}

// PullRequestMinimalHeadRepo is a minimal description of the repository on one side of a pull request.
type PullRequestMinimalHeadRepo struct {
	ID   int64  `json:"id"`
	URL  string `json:"url"`
	Name string `json:"name"`
}

// ActionWorkflowRunsResponse returns ActionWorkflowRuns
type ActionWorkflowRunsResponse struct {
	Entries    []*ActionWorkflowRun `json:"workflow_runs"`
	TotalCount int64                `json:"total_count"`
}

// ActionWorkflowJobsResponse returns ActionWorkflowJobs
type ActionWorkflowJobsResponse struct {
	Entries    []*ActionWorkflowJob `json:"jobs"`
	TotalCount int64                `json:"total_count"`
}

// ActionArtifactsResponse returns ActionArtifacts
type ActionArtifactsResponse struct {
	Entries    []*ActionArtifact `json:"artifacts"`
	TotalCount int64             `json:"total_count"`
}

// ActionWorkflowStep represents a step of a WorkflowJob
type ActionWorkflowStep struct {
	Name       string `json:"name"`
	Number     int64  `json:"number"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
	// swagger:strfmt date-time
	StartedAt time.Time `json:"started_at"`
	// swagger:strfmt date-time
	CompletedAt time.Time `json:"completed_at"`
}

// ActionWorkflowJob represents a WorkflowJob
type ActionWorkflowJob struct {
	ID         int64                 `json:"id"`
	URL        string                `json:"url"`
	HTMLURL    string                `json:"html_url"`
	RunID      int64                 `json:"run_id"`
	RunURL     string                `json:"run_url"`
	Name       string                `json:"name"`
	Labels     []string              `json:"labels"`
	RunAttempt int64                 `json:"run_attempt"`
	HeadSha    string                `json:"head_sha"`
	HeadBranch string                `json:"head_branch,omitempty"`
	Status     string                `json:"status"`
	Conclusion string                `json:"conclusion,omitempty"`
	RunnerID   int64                 `json:"runner_id,omitempty"`
	RunnerName string                `json:"runner_name,omitempty"`
	Steps      []*ActionWorkflowStep `json:"steps"`
	// swagger:strfmt date-time
	CreatedAt time.Time `json:"created_at"`
	// swagger:strfmt date-time
	StartedAt time.Time `json:"started_at"`
	// swagger:strfmt date-time
	CompletedAt time.Time `json:"completed_at"`
}

// ActionRunnerLabel represents a Runner Label
type ActionRunnerLabel struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

// ActionRunner represents a Runner
type ActionRunner struct {
	ID int64 `json:"id"`
	// RunnerGroupID is 0 for runners outside of a group
	RunnerGroupID int64  `json:"runner_group_id"`
	Name          string `json:"name"`
	Status        string `json:"status"`
	Busy          bool   `json:"busy"`
	Disabled      bool   `json:"disabled"`
	Ephemeral     bool   `json:"ephemeral"`
	Version       string `json:"version,omitempty"`
	Scope         string `json:"scope,omitempty"`
	// swagger:strfmt date-time
	LastOnline *time.Time `json:"last_online,omitempty"`
	// swagger:strfmt date-time
	LastActive *time.Time           `json:"last_active,omitempty"`
	Labels     []*ActionRunnerLabel `json:"labels"`
}

// RunnerGroupVisibility tells which repositories in its scope a runner group serves
// swagger:enum RunnerGroupVisibility
type RunnerGroupVisibility string

const (
	RunnerGroupVisibilityAll      RunnerGroupVisibility = "all"
	RunnerGroupVisibilitySelected RunnerGroupVisibility = "selected"
)

// ActionRunnerGroup represents a runner group
type ActionRunnerGroup struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Visibility is "all" when the group serves all repositories in its scope, "selected" otherwise
	Visibility RunnerGroupVisibility `json:"visibility"`
	Default    bool                  `json:"default"`
	// Inherited is true for global groups listed for an organization
	Inherited bool `json:"inherited"`
	// Always true, a group can't exclude public repositories
	AllowsPublicRepositories bool   `json:"allows_public_repositories"`
	RunnersURL               string `json:"runners_url"`
}

// ActionRunnerGroupsResponse returns runner groups
type ActionRunnerGroupsResponse struct {
	Entries    []*ActionRunnerGroup `json:"runner_groups"`
	TotalCount int64                `json:"total_count"`
}

// CreateActionRunnerGroupOption options when creating a runner group
type CreateActionRunnerGroupOption struct {
	// required: true
	Name string `json:"name" binding:"Required"`
	// Which repositories in the group's scope can use the group, "selected" if omitted
	Visibility RunnerGroupVisibility `json:"visibility" binding:"In(,all,selected)"`
	// IDs of the repositories that can use the group, ignored unless visibility is "selected"
	SelectedRepositoryIDs []int64 `json:"selected_repository_ids"`
	// IDs of the runners to move into the group
	Runners []int64 `json:"runners"`
}

// EditActionRunnerGroupOption options when editing a runner group
type EditActionRunnerGroupOption struct {
	// Changing it to "selected" starts with no selected repositories, changing it to "all" clears the selection
	Visibility RunnerGroupVisibility `json:"visibility" binding:"In(,all,selected)"`
}

// ActionRunnerGroupRepositoriesResponse returns the selected repositories of a runner group
type ActionRunnerGroupRepositoriesResponse struct {
	Entries    []*Repository `json:"repositories"`
	TotalCount int64         `json:"total_count"`
}

// SetActionRunnerGroupRepositoriesOption options when replacing the selected repositories of a runner group
type SetActionRunnerGroupRepositoriesOption struct {
	// IDs of the repositories that can use the group, an empty list removes all of them
	// required: true
	SelectedRepositoryIDs []int64 `json:"selected_repository_ids" binding:"Required"`
}

// SetActionRunnerGroupRunnersOption options when replacing the runners of a runner group
type SetActionRunnerGroupRunnersOption struct {
	// IDs of the runners to move into the group, its other runners return to the default group
	// required: true
	Runners []int64 `json:"runners" binding:"Required"`
}

// ActionScopedWorkflowSource represents a repository registered as a scoped workflow source
type ActionScopedWorkflowSource struct {
	Repository *Repository `json:"repository"`
}

// ActionScopedWorkflowSourcesResponse returns scoped workflow sources
type ActionScopedWorkflowSourcesResponse struct {
	Entries    []*ActionScopedWorkflowSource `json:"sources"`
	TotalCount int64                         `json:"total_count"`
}

// EditActionRunnerOption represents the editable fields for a runner.
// swagger:model
type EditActionRunnerOption struct {
	// required: true
	Disabled *bool `json:"disabled"`
}

// ActionRunnersResponse returns Runners
type ActionRunnersResponse struct {
	Entries    []*ActionRunner `json:"runners"`
	TotalCount int64           `json:"total_count"`
}

// RunDetails returns workflow_dispatch runid and url
type RunDetails struct {
	WorkflowRunID int64  `json:"workflow_run_id"`
	RunURL        string `json:"run_url"`
	HTMLURL       string `json:"html_url"`
}
