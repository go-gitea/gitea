// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"gitea.dev/actionslib/pkg/exprparser"
	"gitea.dev/actionslib/pkg/model"
	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	actions_module "gitea.dev/modules/actions"
	"gitea.dev/modules/actions/jobparser"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/json"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

type GiteaContext map[string]any

// GenerateGiteaContext generate the gitea context without token and gitea_runtime_token.
// attempt and job can be nil when generating a context for parsing workflow-level expressions.
//
// The run_attempt value is resolved with the following precedence:
//  1. attempt.Attempt - the explicit attempt argument, or run.GetLatestAttempt() as a fallback
//  2. job.Attempt - only used when neither an explicit nor latest attempt is available
//  3. "1" - when none of the above apply (first-run parse time, before the first attempt exists)
func GenerateGiteaContext(ctx context.Context, run *actions_model.ActionRun, attempt *actions_model.ActionRunAttempt, job *actions_model.ActionRunJob) GiteaContext {
	event := map[string]any{}
	_ = json.Unmarshal([]byte(run.EventPayload), &event)

	baseRef, headRef, ref, sha := runRefs(run)

	refName := git.RefName(ref)
	refType := refName.RefType()
	if refName.IsPull() {
		refType = git.RefTypeBranch // GitHub reports pull request refs as branches
	}
	refProtected, err := git_model.IsRefProtected(ctx, run.RepoID, refName)
	if err != nil {
		log.Error("GenerateGiteaContext: check protection for ref %q: %v", refName, err)
		refProtected = false
	}

	retentionDays := "" // not "0", v3 artifact uploads would read it as a 0-day limit
	if setting.Actions.ArtifactRetentionDays > 0 {
		retentionDays = strconv.FormatInt(setting.Actions.ArtifactRetentionDays, 10)
	}

	gitContext := GiteaContext{
		// standard contexts, see https://docs.github.com/en/actions/learn-github-actions/contexts#github-context
		"action":            "",                                       // string, The name of the action currently running, or the id of a step. GitHub removes special characters, and uses the name __run when the current step runs a script without an id. If you use the same action more than once in the same job, the name will include a suffix with the sequence number with underscore before it. For example, the first script you run will have the name __run, and the second script will be named __run_2. Similarly, the second invocation of actions/checkout will be actionscheckout2.
		"action_path":       "",                                       // string, The path where an action is located. This property is only supported in composite actions. You can use this path to access files located in the same repository as the action.
		"action_ref":        "",                                       // string, For a step executing an action, this is the ref of the action being executed. For example, v2.
		"action_repository": "",                                       // string, For a step executing an action, this is the owner and repository name of the action. For example, actions/checkout.
		"action_status":     "",                                       // string, For a composite action, the current result of the composite action.
		"actor":             run.TriggerUser.Name,                     // string, The username of the user that triggered the initial workflow run. If the workflow run is a re-run, this value may differ from github.triggering_actor. Any workflow re-runs will use the privileges of github.actor, even if the actor initiating the re-run (github.triggering_actor) has different privileges.
		"api_url":           setting.AppURL + "api/v1",                // string, The URL of the GitHub REST API.
		"base_ref":          baseRef,                                  // string, The base_ref or target branch of the pull request in a workflow run. This property is only available when the event that triggers a workflow run is either pull_request or pull_request_target.
		"env":               "",                                       // string, Path on the runner to the file that sets environment variables from workflow commands. This file is unique to the current step and is a different file for each step in a job. For more information, see "Workflow commands for GitHub Actions."
		"event":             event,                                    // object, The full event webhook payload. You can access individual properties of the event using this context. This object is identical to the webhook payload of the event that triggered the workflow run, and is different for each event. The webhooks for each GitHub Actions event is linked in "Events that trigger workflows." For example, for a workflow run triggered by the push event, this object contains the contents of the push webhook payload.
		"event_name":        run.TriggerEvent,                         // string, The name of the event that triggered the workflow run.
		"event_path":        "",                                       // string, The path to the file on the runner that contains the full event webhook payload.
		"graphql_url":       "",                                       // string, The URL of the GitHub GraphQL API.
		"head_ref":          headRef,                                  // string, The head_ref or source branch of the pull request in a workflow run. This property is only available when the event that triggers a workflow run is either pull_request or pull_request_target.
		"job":               "",                                       // string, The job_id of the current job.
		"ref":               ref,                                      // string, The fully-formed ref of the branch or tag that triggered the workflow run. For workflows triggered by push, this is the branch or tag ref that was pushed. For workflows triggered by pull_request, this is the pull request merge branch. For workflows triggered by release, this is the release tag created. For other triggers, this is the branch or tag ref that triggered the workflow run. This is only set if a branch or tag is available for the event type. The ref given is fully-formed, meaning that for branches the format is refs/heads/<branch_name>, for pull requests it is refs/pull/<pr_number>/merge, and for tags it is refs/tags/<tag_name>. For example, refs/heads/feature-branch-1.
		"ref_name":          refName.ShortName(),                      // string, The short ref name of the branch or tag that triggered the workflow run. This value matches the branch or tag name shown on GitHub. For example, feature-branch-1.
		"ref_protected":     refProtected,                             // boolean, true if protection rules are configured for the ref that triggered the workflow run.
		"ref_type":          string(refType),                          // string, The type of ref that triggered the workflow run. Valid values are branch or tag.
		"path":              "",                                       // string, Path on the runner to the file that sets system PATH variables from workflow commands. This file is unique to the current step and is a different file for each step in a job. For more information, see "Workflow commands for GitHub Actions."
		"repository":        run.Repo.OwnerName + "/" + run.Repo.Name, // string, The owner and repository name. For example, Codertocat/Hello-World.
		"repository_owner":  run.Repo.OwnerName,                       // string, The repository owner's name. For example, Codertocat.
		"repositoryUrl":     run.Repo.HTMLURL(),                       // string, The Git URL to the repository. For example, git://github.com/codertocat/hello-world.git.
		"retention_days":    retentionDays,                            // string, The number of days that artifacts are kept, empty when kept forever.
		"run_id":            strconv.FormatInt(run.ID, 10),            // string, A unique number for each workflow run within a repository. This number does not change if you re-run the workflow run.
		"run_number":        strconv.FormatInt(run.Index, 10),         // string, A unique number for each run of a particular workflow in a repository. This number begins at 1 for the workflow's first run, and increments with each new run. This number does not change if you re-run the workflow run.
		"run_attempt":       "",                                       // string, A unique number for each attempt of a particular workflow run in a repository. This number begins at 1 for the workflow run's first attempt, and increments with each re-run.
		"secret_source":     "Actions",                                // string, The source of a secret used in a workflow. Possible values are None, Actions, Dependabot, or Codespaces.
		"server_url":        setting.AppURL,                           // string, The URL of the GitHub server. For example: https://github.com.
		"sha":               sha,                                      // string, The commit SHA that triggered the workflow. The value of this commit SHA depends on the event that triggered the workflow. For more information, see "Events that trigger workflows." For example, ffac537e6cbbf934b08745a378932722df287a53.
		"triggering_actor":  "",                                       // string, The username of the user that initiated the workflow run. If the workflow run is a re-run, this value may differ from github.actor. Any workflow re-runs will use the privileges of github.actor, even if the actor initiating the re-run (github.triggering_actor) has different privileges.
		"workflow":          run.WorkflowID,                           // string, The name of the workflow. If the workflow file doesn't specify a name, the value of this property is the full path of the workflow file in the repository.
		"workspace":         "",                                       // string, The default working directory on the runner for steps, and the default location of your repository when using the checkout action.

		"actor_id":            strconv.FormatInt(run.TriggerUserID, 10),
		"repository_id":       strconv.FormatInt(run.RepoID, 10),
		"repository_owner_id": strconv.FormatInt(run.Repo.OwnerID, 10),
		"workflow_sha":        run.WorkflowCommitSHA,

		// additional contexts
		"gitea_default_actions_url": setting.Actions.DefaultActionsURL.URL(),
	}

	if job != nil {
		gitContext["job"] = job.JobID
		gitContext["run_attempt"] = strconv.FormatInt(job.Attempt, 10)
	}

	if attempt == nil {
		if latestAttempt, has, err := run.GetLatestAttempt(ctx); err == nil && has {
			attempt = latestAttempt
		}
	}

	if attempt != nil {
		gitContext["run_attempt"] = strconv.FormatInt(attempt.Attempt, 10)
		// Only the trigger user is needed for triggering_actor. attempt.LoadAttributes would also re-load
		// the run this function already holds as a parameter, on the hot task-dispatch path.
		if err := attempt.LoadTriggerUser(ctx); err != nil {
			log.Error("GenerateGiteaContext: load trigger user of attempt %d: %v", attempt.ID, err)
		}
		if attempt.TriggerUser != nil {
			gitContext["triggering_actor"] = attempt.TriggerUser.Name
		}
	}

	// Fallback for first-run parse time: no job, no attempt (LatestAttemptID==0). github.run_attempt
	// is 1-based per the documented contract, so emit "1" rather than leaving it empty.
	if gitContext["run_attempt"] == "" {
		gitContext["run_attempt"] = "1"
	}

	return gitContext
}

// runRefs returns the run's `github.base_ref`, `github.head_ref`, `github.ref` and `github.sha`, never the PR head for pull_request_target.
func runRefs(run *actions_model.ActionRun) (baseRef, headRef, ref, sha string) {
	if run.TriggerEvent != actions_module.GithubEventPullRequestTarget {
		ref, sha = run.Ref, run.CommitSHA
	}
	if pullPayload, err := run.GetPullRequestEventPayload(); err == nil && pullPayload.PullRequest != nil && pullPayload.PullRequest.Base != nil && pullPayload.PullRequest.Head != nil {
		pr := pullPayload.PullRequest
		baseRef, headRef = pr.Base.Ref, pr.Head.Ref
		if run.TriggerEvent == actions_module.GithubEventPullRequestTarget {
			if run.WorkflowRef == "" { // scoped and older runs keep the base
				ref, sha = git.BranchPrefix+baseRef, pr.Base.Sha
			} else {
				ref, sha = run.WorkflowRef, run.WorkflowCommitSHA
			}
		} else if run.TriggerEvent == actions_module.GithubEventPullRequest && !pr.HasMerged && pr.MergedCommitID != nil {
			ref, sha = git.MergeRefNameFromPullIndex(pr.Index).String(), *pr.MergedCommitID
		}
	}
	return baseRef, headRef, ref, sha
}

type TaskNeed struct {
	Result  actions_model.Status
	Outputs map[string]string
}

// FindTaskNeeds finds the `needs` for the task by the task's job.
// Lookup is scoped to the same ParentJobID.
func FindTaskNeeds(ctx context.Context, job *actions_model.ActionRunJob) (map[string]*TaskNeed, map[string][]*actions_model.ActionRunJob, error) {
	if len(job.Needs) == 0 {
		return nil, nil, nil
	}
	needs := container.SetOf(job.Needs...)

	// Scope to the same attempt. For legacy jobs RunAttemptID==0, which matches all other legacy jobs in the same run.
	findOpts := actions_model.FindRunJobOptions{
		RunID:        job.RunID,
		RunAttemptID: optional.Some(job.RunAttemptID),
	}

	jobs, err := db.Find[actions_model.ActionRunJob](ctx, findOpts)
	if err != nil {
		return nil, nil, fmt.Errorf("FindRunJobs: %w", err)
	}

	jobIDJobs := make(map[string][]*actions_model.ActionRunJob)
	// childrenByParent indexes every job by its ParentJobID
	childrenByParent := make(map[int64][]*actions_model.ActionRunJob)
	for _, candidate := range jobs {
		if candidate.ParentJobID != 0 {
			childrenByParent[candidate.ParentJobID] = append(childrenByParent[candidate.ParentJobID], candidate)
		}
		// `needs` references are scope-bound: only candidates in the same caller scope match.
		if candidate.ParentJobID == job.ParentJobID {
			jobIDJobs[candidate.JobID] = append(jobIDJobs[candidate.JobID], candidate)
		}
	}

	ret := make(map[string]*TaskNeed, len(needs))
	for jobID, jobsWithSameID := range jobIDJobs {
		if !needs.Contains(jobID) {
			continue
		}
		sortJobsByCompletion(jobsWithSameID)
		var jobOutputs map[string]string
		for _, candidate := range jobsWithSameID {
			if !candidate.Status.IsDone() || candidate.IsReusableCaller && candidate.Status != actions_model.StatusSuccess {
				continue
			}
			var outputs map[string]string
			var err error
			if candidate.IsReusableCaller {
				outputs, err = computeReusableCallerOutputs(ctx, candidate, childrenByParent)
			} else {
				outputs, err = loadJobTaskOutputs(ctx, candidate)
			}
			if err != nil {
				return nil, nil, err
			}
			if len(jobOutputs) == 0 {
				jobOutputs = outputs
			} else {
				jobOutputs = mergeTwoOutputs(outputs, jobOutputs)
			}
		}
		ret[jobID] = &TaskNeed{
			Outputs: jobOutputs,
			Result:  actions_model.AggregateJobStatus(jobsWithSameID),
		}
	}
	return ret, jobIDJobs, nil
}

// computeReusableCallerOutputs returns the workflow_call outputs of a reusable caller by recursing into its child subtree.
func computeReusableCallerOutputs(ctx context.Context, caller *actions_model.ActionRunJob, childrenByParent map[int64][]*actions_model.ActionRunJob) (map[string]string, error) {
	if !caller.IsExpanded {
		//  A caller that was never expanded (e.g. Skipped because its `if:` was false) has no workflow_call outputs, return early.
		return map[string]string{}, nil
	}

	directChildren := childrenByParent[caller.ID]

	if err := caller.LoadRun(ctx); err != nil {
		return nil, err
	}
	wcSpec, err := jobparser.ParseWorkflowCallConfig(caller.ReusableWorkflowContent)
	if err != nil {
		return nil, err
	}
	if len(wcSpec.Outputs) == 0 {
		return map[string]string{}, nil
	}

	// Per-job outputs over the children of this caller.
	sortJobsByCompletion(directChildren)
	jobOutputs := make(map[string]*model.WorkflowCallResult, len(directChildren))
	for _, child := range directChildren {
		var outs map[string]string
		switch {
		case child.IsReusableCaller:
			outs, err = computeReusableCallerOutputs(ctx, child, childrenByParent)
		default:
			outs, err = loadJobTaskOutputs(ctx, child)
		}
		if err != nil {
			return nil, err
		}
		if existing, ok := jobOutputs[child.JobID]; ok {
			outs = mergeTwoOutputs(outs, existing.Outputs)
		}
		jobOutputs[child.JobID] = &model.WorkflowCallResult{Outputs: outs}
	}

	// build contexts for evaluating outputs
	if err := caller.Run.LoadAttributes(ctx); err != nil {
		return nil, err
	}
	gitCtx := GenerateGiteaContext(ctx, caller.Run, nil, caller)
	vars, err := actions_model.GetVariablesOfRun(ctx, caller.Run)
	if err != nil {
		return nil, err
	}
	workflowCallInputs, err := decodeWorkflowCallInputs(caller)
	if err != nil {
		return nil, err
	}

	inputs, err := calledWorkflowInputs(ctx, caller.Run, caller, nil, workflowCallInputs)
	if err != nil {
		return nil, err
	}

	// See `on.workflow_call.outputs.<output_id>.value` in https://docs.github.com/en/actions/reference/workflows-and-actions/contexts#context-availability
	outputs, err := jobparser.NewEvaluator(exprparser.NewInterpeter(&exprparser.EvaluationEnvironment{
		Github: gitCtx.ToGitHubContext(),
		Jobs:   &jobOutputs,
		Vars:   vars,
		Inputs: inputs,
	}, exprparser.Config{})).EvaluateWorkflowCallOutputs(wcSpec)
	if err != nil && !caller.Status.IsSuccess() {
		return map[string]string{}, nil // the jobs that set them may not have run
	} else if err != nil {
		return nil, util.NewInvalidArgumentErrorf("outputs of job %q: %v", caller.JobID, err)
	}
	return outputs, nil
}

func sortJobsByCompletion(jobs []*actions_model.ActionRunJob) {
	slices.SortFunc(jobs, func(left, right *actions_model.ActionRunJob) int {
		return cmp.Or(cmp.Compare(left.Stopped, right.Stopped), cmp.Compare(left.ID, right.ID))
	})
}

// loadJobTaskOutputs returns the task-output map of `job`.
func loadJobTaskOutputs(ctx context.Context, job *actions_model.ActionRunJob) (map[string]string, error) {
	tid := job.EffectiveTaskID()
	if tid == 0 {
		return map[string]string{}, nil
	}
	rows, err := actions_model.FindTaskOutputByTaskID(ctx, tid)
	if err != nil {
		return nil, fmt.Errorf("FindTaskOutputByTaskID: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.OutputKey] = r.OutputValue
	}
	return out, nil
}

// mergeTwoOutputs merges two outputs from two different ActionRunJobs
// Values with the same output name may be overridden. The user should ensure the output names are unique.
// See https://docs.github.com/en/actions/writing-workflows/workflow-syntax-for-github-actions#using-job-outputs-in-a-matrix-job
func mergeTwoOutputs(o1, o2 map[string]string) map[string]string {
	ret := make(map[string]string, len(o1)+len(o2))
	maps.Copy(ret, o2)
	for k1, v1 := range o1 {
		if len(v1) > 0 || ret[k1] == "" {
			ret[k1] = v1
		}
	}
	return ret
}

func (g *GiteaContext) ToGitHubContext() *model.GithubContext {
	githubCtx := model.GithubContextFromMap(*g)
	githubCtx.Token = "" // deliberately omitted for security
	return githubCtx
}
