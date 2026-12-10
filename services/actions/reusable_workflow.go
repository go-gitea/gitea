// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitea.dev/actionslib/pkg/model"
	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	perm_model "gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	actions_module "gitea.dev/modules/actions"
	"gitea.dev/modules/actions/jobparser"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/httplib"
	"gitea.dev/modules/json"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/services/convert"

	"go.yaml.in/yaml/v4"
	"xorm.io/builder"
)

const maxReusableCallerAncestors = model.MaxWorkflowCallDepth - 2 // Reserve one level for the caller and one for its callee.

// checkRunJobLimit rejects adding jobs that would push the attempt over actions_model.MaxJobNumPerRun.
// checkCallerChain bounds nesting *depth*, but a reusable graph also fans out in *breadth*: without a
// cumulative cap a tiny set of files can drive exponential job-row insertion and exhaust the database.
func checkRunJobLimit(ctx context.Context, runID, attemptID int64, adding int) error {
	existing, err := actions_model.CountRunJobsByRunAndAttemptID(ctx, runID, attemptID)
	if err != nil {
		return fmt.Errorf("count existing jobs of run %d attempt %d: %w", runID, attemptID, err)
	}
	if existing+int64(adding) > actions_model.MaxJobNumPerRun {
		return runJobLimitError()
	}
	return nil
}

func runJobLimitError() error {
	err := util.NewInvalidArgumentErrorf("workflow run exceeds the maximum of %d jobs", actions_model.MaxJobNumPerRun)
	return util.ErrorWrapTranslatable(err, "actions.runs.invalid_workflow_helper", err.Error())
}

type reusableWorkflowSource struct {
	content   []byte
	repoID    int64
	commitSHA string
	ref       string // fully qualified, or the commit when `uses:` named no exact branch or tag
}

// loadReusableWorkflowSource resolves the workflow file referenced by a caller's `uses:`.
func loadReusableWorkflowSource(ctx context.Context, run *actions_model.ActionRun, caller *actions_model.ActionRunJob, ref *model.ReusableWorkflowUses) (*reusableWorkflowSource, error) {
	if err := run.LoadAttributes(ctx); err != nil {
		return nil, err
	}

	switch {
	case ref.IsLocal():
		// `./` and `$/` are resolved against the workflow file containing the `uses:` - i.e. the caller's own source repo + commit.
		callerRepo, err := repo_model.GetRepositoryByID(ctx, caller.WorkflowSourceRepoID)
		if err != nil {
			return nil, fmt.Errorf("look up caller source repo %d: %w", caller.WorkflowSourceRepoID, err)
		}
		sourceCommitSHA := resolveSameRepoWorkflowSourceCommit(run, caller)
		if sourceCommitSHA != caller.WorkflowSourceCommitSHA {
			log.Warn("run %d (pull_request_target) records workflow source commit %s, resolving %q at base commit %s instead", run.ID, caller.WorkflowSourceCommitSHA, ref.Path, sourceCommitSHA)
		}
		return readWorkflowFromRepo(ctx, callerRepo, sourceCommitSHA, ref.Path)

	default:
		unavailable := fmt.Errorf("reusable workflow repository %s/%s does not exist or is not readable", ref.Owner, ref.Repo) // the same for both, so a run cannot tell whether a private one exists
		repo, err := repo_model.GetRepositoryByOwnerAndName(ctx, ref.Owner, ref.Repo)
		if repo_model.IsErrRepoNotExist(err) {
			return nil, unavailable
		}
		if err != nil {
			return nil, fmt.Errorf("look up cross-repo workflow source %q: %w", ref.Owner+"/"+ref.Repo, err)
		}
		ok, err := access_model.CanReadWorkflowCrossRepo(ctx, repo, run)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, unavailable
		}
		return readWorkflowFromRepo(ctx, repo, ref.Ref, ref.Path)
	}
}

// validateCalledWorkflows validates all workflows content calls, recursively.
func validateCalledWorkflows(ctx context.Context, run *actions_model.ActionRun, rootContent []byte) error {
	validated := make(container.Set[string])
	var validate func([]byte, *actions_model.ActionRunJob, int, string) error
	validate = func(content []byte, source *actions_model.ActionRunJob, level int, callerCacheMode string) error {
		workflow, err := jobparser.ReadWorkflow(content)
		if err != nil {
			return err
		}
		if err := checkSelfRepoStepExpressions(run, source, workflow); err != nil {
			return err
		}
		for _, id := range slices.Sorted(maps.Keys(workflow.Jobs)) {
			jobCacheMode, err := childCacheMode(callerCacheMode, workflow.CacheMode, id, workflow.Jobs[id].CacheMode)
			if err != nil {
				return err
			}
			uses := workflow.Jobs[id].Uses
			if uses == "" {
				continue
			}
			if level > maxReusableCallerAncestors {
				return errCallLevelExceeded(uses)
			}
			if !validated.Add(fmt.Sprintf("%d@%s:%s:%s", source.WorkflowSourceRepoID, source.WorkflowSourceCommitSHA, uses, jobCacheMode)) {
				continue
			}
			ref, err := ResolveUses(ctx, uses)
			if err != nil {
				return fmt.Errorf("job %s: %w", id, err)
			}
			called, err := loadReusableWorkflowSource(ctx, run, source, ref)
			if err != nil {
				return fmt.Errorf("job %s: %w", id, err)
			}
			// the root has no caller row for the runtime check, and a same-commit file with its content repeats its calls
			if called.repoID == run.WorkflowRepoID && called.commitSHA == run.WorkflowCommitSHA && bytes.Equal(called.content, rootContent) {
				return fmt.Errorf("job %s: reusable workflow call cycle detected: %q", id, uses)
			}
			if _, err = jobparser.ValidateWorkflowStatic(called.content); err == nil {
				err = validate(called.content, &actions_model.ActionRunJob{WorkflowSourceRepoID: called.repoID, WorkflowSourceCommitSHA: called.commitSHA}, level+1, jobCacheMode)
			}
			if err != nil {
				return fmt.Errorf("job %s: Error from called workflow %s: %w", id, uses, err)
			}
		}
		return nil
	}
	return validate(rootContent, &actions_model.ActionRunJob{WorkflowSourceRepoID: run.WorkflowRepoID, WorkflowSourceCommitSHA: run.WorkflowCommitSHA}, 0, "")
}

// checkSelfRepoStepExpressions rejects `$/` steps with expressions that runnerWorkflowPayload can't pin to the workflow's source.
func checkSelfRepoStepExpressions(run *actions_model.ActionRun, source *actions_model.ActionRunJob, workflow *model.Workflow) error {
	for _, id := range slices.Sorted(maps.Keys(workflow.Jobs)) {
		for _, step := range workflow.Jobs[id].Steps {
			if !strings.HasPrefix(step.Uses, "$/") || !strings.Contains(step.Uses, "${{") {
				continue
			}
			if _, runnerResolves := selfRepoSourceCommit(run, source); runnerResolves {
				return nil
			}
			return fmt.Errorf("job %s: `uses: %s` cannot use expressions in a workflow from another repository or commit", id, step.Uses)
		}
	}
	return nil
}

func errCallLevelExceeded(uses string) error {
	return fmt.Errorf("reusable workflow call at %q exceeds the maximum of %d workflow levels, including the top-level caller", uses, model.MaxWorkflowCallDepth)
}

// resolveSameRepoWorkflowSourceCommit returns the commit to read a same-repo reusable workflow from.
func resolveSameRepoWorkflowSourceCommit(run *actions_model.ActionRun, caller *actions_model.ActionRunJob) string {
	// only a SHA copied from the run row can be the polluted head one; a SHA resolved from a `uses:` ref is right by construction
	if run.TriggerEvent != actions_module.GithubEventPullRequestTarget || run.IsScopedRun || caller.WorkflowSourceRepoID != run.RepoID || caller.WorkflowSourceCommitSHA != run.WorkflowCommitSHA {
		return caller.WorkflowSourceCommitSHA
	}
	_, _, _, sha := runRefs(run)
	return sha
}

// readWorkflowFromRepo loads a workflow file from `repo` at `refOrSHA`.
func readWorkflowFromRepo(ctx context.Context, repo *repo_model.Repository, refOrSHA, path string) (*reusableWorkflowSource, error) {
	gitRepo, err := git.OpenRepository(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("open repo %s: %w", repo.FullName(), err)
	}
	defer gitRepo.Close()

	commit, err := gitRepo.GetCommit(ctx, refOrSHA)
	if err != nil {
		return nil, fmt.Errorf("get commit %q in %s: %w", refOrSHA, repo.FullName(), err)
	}
	str, err := commit.GetFileContent(ctx, gitRepo, path, 1024*1024)
	if err != nil {
		return nil, fmt.Errorf("read %s@%s:%s: %w", repo.FullName(), refOrSHA, path, err)
	}
	sha := commit.ID.String()
	return &reusableWorkflowSource{content: []byte(str), repoID: repo.ID, commitSHA: sha, ref: qualifyRef(ctx, repo, gitRepo, refOrSHA, sha)}, nil
}

// qualifyRef names the exact ref `uses:` resolved to, tags first like Git, so a same-named tag can't pose as a branch
func qualifyRef(ctx context.Context, repo *repo_model.Repository, gitRepo *git.Repository, ref, sha string) string {
	if ref == sha {
		return sha
	}
	names := []string{git.TagPrefix + ref, git.BranchPrefix + ref}
	if strings.HasPrefix(ref, "refs/") {
		names = []string{ref}
	}
	for _, name := range names {
		if git.IsReferenceExist(ctx, repo, name) { // GetCommit alone would also resolve a tag named like a missing branch
			commit, err := gitRepo.GetCommit(ctx, name)
			return util.Iif(err == nil && commit.ID.String() == sha, name, sha)
		}
	}
	return sha
}

// checkCallerChain walks the nearest ancestors first, so a cycle within the depth limit is reported before the depth error.
func checkCallerChain(caller *actions_model.ActionRunJob, ancestors []*actions_model.ActionRunJob) error {
	visited := container.SetOf(canonicalCallUses(caller))
	for i, ancestor := range ancestors {
		if i == maxReusableCallerAncestors {
			return errCallLevelExceeded(caller.CallUses)
		}
		if ancestor.IsReusableCaller && ancestor.CallUses != "" && !visited.Add(canonicalCallUses(ancestor)) {
			return fmt.Errorf("reusable workflow call cycle detected: %q", ancestor.CallUses)
		}
	}
	return nil
}

func checkResolvedCallerCycle(ctx context.Context, caller *actions_model.ActionRunJob, ancestors []*actions_model.ActionRunJob, sourceRepoID int64, sourceCommitSHA, path string) error {
	current := caller
	for _, parent := range ancestors {
		ref, err := ResolveUses(ctx, parent.CallUses)
		if err != nil {
			return fmt.Errorf("resolve ancestor uses %q: %w", parent.CallUses, err)
		}
		if current.WorkflowSourceRepoID == sourceRepoID && current.WorkflowSourceCommitSHA == sourceCommitSHA && ref.Path == path {
			return fmt.Errorf("reusable workflow call cycle detected: %q", caller.CallUses)
		}
		current = parent
	}
	return nil
}

// canonicalCallUses keys a call by its parsed form, so the `$/` and `self:` spellings match the plain ones.
func canonicalCallUses(job *actions_model.ActionRunJob) string {
	ref, err := model.ParseReusableWorkflowUses(job.CallUses)
	if err != nil {
		return job.CallUses
	}
	if ref.IsLocal() {
		return fmt.Sprintf("./%s@%d:%s", ref.Path, job.WorkflowSourceRepoID, job.WorkflowSourceCommitSHA)
	}
	return ref.Owner + "/" + ref.Repo + "/" + ref.Path + "@" + ref.Ref
}

// expandReusableWorkflowCaller loads and parses the target reusable workflow and inserts the caller's direct child jobs.
// It expands only ONE level: a child that is itself a reusable caller is inserted Blocked or Pending and expanded later by a subsequent resolver pass.
// It does NOT schedule a follow-up resolver pass; the caller of this function is responsible for emitting.
//
// All call sites (PrepareRunAndInsert, execRerunPlan, checkJobsOfCurrentRunAttempt, ApproveRuns) invoke this inside their enclosing write transaction,
// because the caller row update and the child-row inserts must commit atomically.
// Be aware this is not cheap inside a tx: it does a git read, YAML parsing, and `${{ }}` expression evaluation.
// None of the call sites is hot: each caller is expanded once per attempt.
func expandReusableWorkflowCaller(ctx context.Context, run *actions_model.ActionRun, attempt *actions_model.ActionRunAttempt, caller *actions_model.ActionRunJob, vars map[string]string) error {
	// Already expanded by an earlier call, skip
	if caller.IsExpanded {
		return nil
	}

	// 1. Cycle + depth check via the ParentJobID chain.
	ancestors, err := actions_model.GetAncestorCallers(ctx, caller)
	if err != nil {
		return err
	}
	if err := checkCallerChain(caller, ancestors); err != nil {
		return err
	}

	// 2. Parse the caller's own job (Uses, With, RawSecrets) and its workflow's CacheMode fallback from its WorkflowPayload.
	callerWorkflow, parsedJob, err := jobparser.ParseRawSingleWorkflow(caller.WorkflowPayload)
	if err != nil {
		return fmt.Errorf("parse caller job %d: %w", caller.ID, err)
	}

	// 3. Resolve `uses` and load called-workflow source.
	ref, err := ResolveUses(ctx, parsedJob.Uses)
	if err != nil {
		return fmt.Errorf("resolve uses %q: %w", parsedJob.Uses, err)
	}
	priorChildren, err := actions_model.GetPriorAttemptChildrenByParent(ctx, run.ID, attempt.ID, caller.AttemptJobID)
	if err != nil {
		return fmt.Errorf("expandReusableWorkflowCaller: look up prior children of caller %d: %w", caller.ID, err)
	}
	var priorRef string
	if !ref.IsLocal() && caller.ReusableWorkflowRef != "" {
		if commitSHA := priorCalleeCommit(priorChildren); commitSHA != "" {
			ref.Ref, priorRef = commitSHA, caller.ReusableWorkflowRef
		}
	}
	source, err := loadReusableWorkflowSource(ctx, run, caller, ref)
	if err != nil {
		return err
	}
	if err := checkResolvedCallerCycle(ctx, caller, ancestors, source.repoID, source.commitSHA, ref.Path); err != nil {
		return err
	}
	if _, err := jobparser.ValidateWorkflowStatic(source.content); err != nil {
		return fmt.Errorf("invalid called workflow: %w", err)
	}
	// run creation checked it too, but a branch or tag may have moved since, and a rerun expands again
	calledWorkflow, err := jobparser.ReadWorkflow(source.content)
	if err == nil {
		err = checkSelfRepoStepExpressions(run, &actions_model.ActionRunJob{WorkflowSourceRepoID: source.repoID, WorkflowSourceCommitSHA: source.commitSHA}, calledWorkflow)
	}
	if err != nil {
		return fmt.Errorf("invalid called workflow: %w", err)
	}

	// 4. Parse the called workflow's spec (used by both secret validation and input evaluation).
	wcSpec, err := jobparser.ParseWorkflowCallConfig(source.content)
	if err != nil {
		return fmt.Errorf("parse called workflow spec: %w", err)
	}

	// 5. Resolve caller's `secrets:` and validate it against the callee's schema.
	inherit, secretsMap, err := jobparser.ParseCallerSecrets(parsedJob.RawSecrets)
	if err != nil {
		return fmt.Errorf("caller secrets %q: %w", caller.JobID, err)
	}
	// Under `secrets: inherit` the caller forwards all of its own secrets verbatim and does NOT name them individually,
	// so required-secret presence cannot be verified at expansion time and a missing required secret will surface at job runtime.
	// This matches GitHub Actions' behavior.
	if !inherit {
		if err := wcSpec.ValidateSecrets(secretsMap); err != nil {
			return fmt.Errorf("caller %q secrets: %w", caller.JobID, err)
		}
	}
	switch {
	case inherit:
		caller.CallSecrets = jobparser.SecretsInherit
	case len(secretsMap) > 0:
		mapBytes, err := json.Marshal(secretsMap)
		if err != nil {
			return fmt.Errorf("marshal caller secret map: %w", err)
		}
		caller.CallSecrets = string(mapBytes)
	}
	caller.ReusableWorkflowContent = source.content

	// 6. Evaluate caller's `with:`, then match against the callee schema.
	workflowCallInputs := map[string]any{}
	if len(wcSpec.Inputs) > 0 || parsedJob.With.Kind != 0 {
		jobResults, err := findJobNeedsAndFillJobResults(ctx, caller)
		if err != nil {
			return fmt.Errorf("find caller needs: %w", err)
		}
		parentInputs, err := getInputsForJobWithAncestors(ctx, run, caller, ancestors)
		if err != nil {
			return err
		}
		callerGitCtx := GenerateGiteaContext(ctx, run, attempt, caller)
		workflowCallInputs, err = jobparser.ResolveCallerInputs(caller.JobID, parsedJob, wcSpec, callerGitCtx, jobResults, vars, parentInputs)
		if err != nil {
			return fmt.Errorf("caller %q inputs: %w", caller.JobID, err)
		}
	}
	jobInputs, err := calledWorkflowInputs(ctx, run, caller, ancestors, workflowCallInputs)
	if err != nil {
		return err
	}

	// 7. Build CallPayload (persisted in step 9).
	callPayload, err := (&api.WorkflowCallPayload{
		Workflow:   run.WorkflowID,
		Ref:        run.Ref,
		Repository: convert.ToRepo(ctx, run.Repo, access_model.Permission{AccessMode: perm_model.AccessModeNone}),
		Sender:     convert.ToUserWithAccessMode(ctx, run.TriggerUser, perm_model.AccessModeNone),
		Inputs:     workflowCallInputs,
	}).JSONPayload()
	if err != nil {
		return fmt.Errorf("build call payload: %w", err)
	}

	// 8. Claim the expansion by flipping is_expanded false->true BEFORE inserting any children.
	// Two concurrent expanders serialize on this row: exactly one winner matches (n==1) and owns the expansion.
	// Children are only ever inserted by the claim winner, so no duplicate child rows can arise.
	caller.IsExpanded = true
	n, err := actions_model.UpdateRunJob(ctx, caller, builder.And(
		builder.Eq{"is_expanded": false},
		builder.In("status", actions_model.StatusBlocked, actions_model.StatusWaiting),
	), "is_expanded")
	if err != nil {
		caller.IsExpanded = false // the claim was not established
		return fmt.Errorf("claim caller %d expansion: %w", caller.ID, err)
	}
	if n == 0 {
		// Another writer won the expansion, or the caller has been moved to a terminal status (e.g. failed/cancelled).
		return nil
	}

	// 9. We own the expansion: insert the direct children.
	if err := insertCallerChildren(ctx, run, attempt, caller, cmp.Or(parsedJob.CacheMode, callerWorkflow.CacheMode), source, vars, jobInputs, priorChildren); err != nil {
		// On failure, undo the partial expansion so an error return always leaves the caller unexpanded and childless.
		return errors.Join(err, undoExpansion(ctx, caller))
	}

	// 10. Persist the remaining caller metadata (the row is already ours via the claim above).
	caller.CallPayload = string(callPayload)
	caller.ReusableWorkflowRef = cmp.Or(priorRef, source.ref) // set after inserting children, they inherit a pin only from an already pinned caller
	if _, err := actions_model.UpdateRunJob(ctx, caller, nil, "call_secrets", "reusable_workflow_content", "reusable_workflow_ref", "call_payload"); err != nil {
		return errors.Join(fmt.Errorf("persist caller %d expansion metadata: %w", caller.ID, err), undoExpansion(ctx, caller))
	}
	return nil
}

// insertCallerChildren parses the called workflow with the caller's resolved inputs and inserts each parsed job.
func insertCallerChildren(ctx context.Context, run *actions_model.ActionRun, attempt *actions_model.ActionRunAttempt, caller *actions_model.ActionRunJob, callerCacheMode string, source *reusableWorkflowSource, vars map[string]string, inputs map[string]any, priorChildren map[string]map[string]*actions_model.ActionRunJob) error {
	callerPermissions := caller.TokenPermissions
	if callerPermissions == nil {
		actionsUnit, err := run.Repo.GetUnit(ctx, unit.TypeActions)
		if err != nil {
			return fmt.Errorf("load caller repository Actions settings: %w", err)
		}
		if config := actionsUnit.ActionsConfig(); config.OverrideOwnerConfig {
			callerPermissions = new(config.GetDefaultTokenPermissions())
		} else {
			ownerConfig, err := actions_model.GetOwnerActionsConfig(ctx, run.OwnerID)
			if err != nil {
				return fmt.Errorf("load caller owner Actions settings: %w", err)
			}
			callerPermissions = new(ownerConfig.GetDefaultTokenPermissions())
		}
	}

	gitCtx := GenerateGiteaContext(ctx, run, attempt, nil)
	childWorkflows, err := jobparser.Parse(source.content,
		jobparser.WithVars(vars),
		jobparser.WithGitContext(gitCtx.ToGitHubContext()),
		jobparser.WithInputs(inputs),
	)
	if err != nil {
		return fmt.Errorf("parse called workflow for caller %d: %w", caller.ID, err)
	}
	if len(childWorkflows) == 0 {
		return fmt.Errorf("called workflow for caller %d (uses %q) has no jobs", caller.ID, caller.CallUses)
	}

	if err := checkRunJobLimit(ctx, run.ID, attempt.ID, len(childWorkflows)); err != nil {
		return err
	}

	for _, sw := range childWorkflows {
		jobID, parsedChild := sw.Job()
		if parsedChild == nil {
			continue
		}
		needs := parsedChild.Needs()
		isMatrixDeferred := jobparser.HasDeferredMatrix(parsedChild)
		if parsedChild.CacheMode, err = childCacheMode(callerCacheMode, sw.CacheMode, jobID, parsedChild.CacheMode); err != nil {
			return err
		}
		if err := sw.SetJob(jobID, parsedChild.EraseNeeds()); err != nil {
			return err
		}
		payload, err := sw.Marshal()
		if err != nil {
			return fmt.Errorf("marshal child %q under caller %d: %w", jobID, caller.ID, err)
		}

		parsedChild.Name = parsedChild.DisplayName()

		// AttemptJobID: prefer a prior-attempt match and fall back to a fresh allocator value for newly-appearing logical jobs.
		var attemptJobID int64
		prior := matchPriorChild(priorChildren[jobID], parsedChild.Name, isMatrixDeferred)
		if prior != nil {
			attemptJobID = prior.AttemptJobID
		} else {
			attemptJobID, err = actions_model.GetNextAttemptJobID(ctx, run.ID)
			if err != nil {
				return fmt.Errorf("alloc attempt_job_id for child %q: %w", jobID, err)
			}
		}
		child := &actions_model.ActionRunJob{
			RunID:                   run.ID,
			RunAttemptID:            attempt.ID,
			RepoID:                  run.RepoID,
			OwnerID:                 run.OwnerID,
			CommitSHA:               run.CommitSHA,
			IsForkPullRequest:       run.IsForkPullRequest,
			Name:                    parsedChild.Name,
			Attempt:                 attempt.Attempt,
			WorkflowPayload:         payload,
			JobID:                   jobID,
			AttemptJobID:            attemptJobID,
			Needs:                   needs,
			RunsOn:                  parsedChild.RunsOn(),
			RunsOnGroup:             parsedChild.RunsOnGroup(),
			ContinueOnError:         parsedChild.GetContinueOnError(),
			MaxParallel:             parseMaxParallel(jobID, parsedChild.Strategy.MaxParallelString),
			Status:                  util.Iif(len(needs) > 0, actions_model.StatusPending, actions_model.StatusBlocked),
			ParentJobID:             caller.ID,
			WorkflowSourceRepoID:    source.repoID,
			WorkflowSourceCommitSHA: source.commitSHA,
			IsMatrixDeferred:        isMatrixDeferred,
		}
		if isMatrixDeferred {
			// Expansion overwrites WorkflowPayload; keep the raw payload so a rerun can re-derive the matrix.
			child.DeferredMatrixPayload = payload
		}
		if perms := ExtractJobPermissionsFromWorkflow(sw, parsedChild); perms != nil {
			child.TokenPermissions = new(repo_model.ClampActionsTokenPermissions(*perms, *callerPermissions))
		} else {
			child.TokenPermissions = callerPermissions
		}
		if parsedChild.Uses != "" {
			child.IsReusableCaller = true
			child.CallUses = parsedChild.Uses
			if caller.ReusableWorkflowRef != "" && prior != nil {
				child.ReusableWorkflowRef = prior.ReusableWorkflowRef
			}
		}
		if parsedChild.RawConcurrency != nil {
			rawConcurrency, err := yaml.Marshal(parsedChild.RawConcurrency)
			if err != nil {
				return fmt.Errorf("marshal raw concurrency of child %q under caller %d: %w", jobID, caller.ID, err)
			}
			child.RawConcurrency = string(rawConcurrency)
		}
		if err := db.Insert(ctx, child); err != nil {
			return fmt.Errorf("insert child %q under caller %d: %w", jobID, caller.ID, err)
		}
	}
	return nil
}

// childCacheMode resolves a called job's cache-mode, rejecting a job or even overridden workflow one beyond its caller's like GitHub.
func childCacheMode(caller, workflow, jobID, job string) (string, error) {
	if caller != "" && caller != "write" {
		allowed := []string{"", "none", caller}
		if !slices.Contains(allowed, workflow) {
			return "", fmt.Errorf("cache-mode: The workflow is requesting '%s', but is only allowed '%s'", workflow, caller)
		}
		if !slices.Contains(allowed, job) {
			return "", fmt.Errorf("cache-mode: The nested job '%s' is requesting '%s', but is only allowed '%s'", jobID, job, caller)
		}
	}
	return cmp.Or(job, workflow, caller), nil
}

// ResolveUses normalizes and parses a reusable workflow `uses:` value.
// It first rewrites an absolute URL pointing to this instance into the cross-repo form (rejecting external URLs),
// then validates the syntax via model.ParseReusableWorkflowUses.
func ResolveUses(ctx context.Context, uses string) (*model.ReusableWorkflowUses, error) {
	// Rewrite a local-instance URL to the equivalent cross-repo form "owner/repo/.gitea/workflows/file.yml@ref".
	if strings.HasPrefix(uses, "http://") || strings.HasPrefix(uses, "https://") {
		// ParseGiteaSiteURL returns nil for URLs that do not belong to this instance.
		gsu := httplib.ParseGiteaSiteURL(ctx, uses)
		if gsu == nil {
			return nil, fmt.Errorf("unsupported reusable workflow URL %q: an absolute URL must point to this Gitea instance (%s)", uses, setting.AppURL)
		}
		// RoutePath is the instance-relative path (AppSubURL already stripped), e.g. "/owner/repo/.gitea/workflows/file.yml@ref".
		uses = strings.TrimPrefix(gsu.RoutePath, "/")
	}
	ref, err := model.ParseReusableWorkflowUses(uses)
	if err != nil {
		return nil, err
	}
	if !actions_module.IsWorkflowOrScopedWorkflow(ref.Path) {
		return nil, fmt.Errorf(`"uses:" path %q must be under a configured workflow directory (WORKFLOW_DIRS or SCOPED_WORKFLOW_DIRS)`, ref.Path)
	}
	return ref, nil
}

// undoExpansion rolls back a partial expansion owned by the current transaction:
// it removes the inserted children and releases the is_expanded claim itself.
func undoExpansion(ctx context.Context, caller *actions_model.ActionRunJob) error {
	if err := actions_model.DeleteDirectChildJobsByParent(ctx, caller); err != nil {
		return fmt.Errorf("delete children of caller %d: %w", caller.ID, err)
	}
	caller.IsExpanded = false
	if _, err := actions_model.UpdateRunJob(ctx, caller, nil, "is_expanded"); err != nil {
		return fmt.Errorf("release caller %d expansion claim: %w", caller.ID, err)
	}
	return nil
}

// priorCalleeCommit returns the callee commit of the previous expansion, all its direct children share it.
func priorCalleeCommit(priorChildren map[string]map[string]*actions_model.ActionRunJob) string {
	for _, jobs := range priorChildren {
		for _, child := range jobs {
			return child.WorkflowSourceCommitSHA
		}
	}
	return ""
}

func matchPriorChild(priorSameJobID map[string]*actions_model.ActionRunJob, name string, isMatrixDeferred bool) *actions_model.ActionRunJob {
	if isMatrixDeferred {
		for _, prior := range priorSameJobID {
			if len(prior.DeferredMatrixPayload) > 0 {
				return prior
			}
		}
		return nil
	}
	return priorSameJobID[name]
}
