// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mergequeue

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/json"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	actions_service "gitea.dev/services/actions"
	"gitea.dev/services/convert"
	issue_service "gitea.dev/services/issue"
	pull_service "gitea.dev/services/pull"
)

const (
	maxLandingAttempts = 3
	maxLandingFiles    = 100
	maxLandingFileSize = 1024 * 1024
	maxLandingTags     = 100
)

// awaitLandingWorkflow reports whether the landing workflow has decided how the landing lands, asking it first. A
// submitted result counts once the run attempt that submitted it succeeded in time, since a later step may still fail.
func (s *queueState) awaitLandingWorkflow(ctx context.Context, group []*QueueEntry) (bool, error) {
	landing := s.landing
	if landing.Workflow != "" && landing.Workflow != s.rule.MergeQueue.LandingWorkflow {
		landing.Attempt, landing.Workflow = 0, "" // the new workflow gets every attempt
		return false, s.failLandingAttempt(ctx, "the branch's landing workflow changed")
	}
	switch landing.Outcome {
	case pull_model.MergeQueueLandingFailed:
		return true, nil
	case pull_model.MergeQueueLandingPrepared:
		return false, s.dispatchLanding(ctx, group[len(group)-1])
	case pull_model.MergeQueueLandingDispatching: // the dispatch was interrupted
		return false, s.recoverDispatch(ctx)
	}
	wait := func() (bool, error) {
		if landing.DeadlineUnix <= timeutil.TimeStampNow() {
			return false, s.failLandingAttempt(ctx, "the landing workflow timed out")
		}
		return false, nil
	}
	if landing.Outcome == pull_model.MergeQueueLandingPending {
		run, err := actions_model.GetRunByRepoAndID(ctx, s.repo.ID, landing.RunID)
		if errors.Is(err, util.ErrNotExist) {
			return false, s.failLandingAttempt(ctx, "the landing workflow run was deleted")
		} else if err != nil {
			return false, err
		} else if !run.Status.IsDone() {
			return wait()
		}
		return false, s.failLandingAttempt(ctx, fmt.Sprintf("the landing workflow run ended %s without a result", run.Status))
	}
	attempt, err := actions_model.GetRunAttemptByRepoAndID(ctx, s.repo.ID, landing.RunAttemptID) // a rerun leaves the submitting attempt as it was
	switch {
	case errors.Is(err, util.ErrNotExist):
		return false, s.failLandingAttempt(ctx, "the landing workflow run was deleted")
	case err != nil:
		return false, err
	case !attempt.Status.IsDone():
		return wait()
	case attempt.Stopped > landing.DeadlineUnix:
		return false, s.failLandingAttempt(ctx, "the landing workflow timed out")
	case attempt.Status != actions_model.StatusSuccess:
		return false, s.failLandingAttempt(ctx, fmt.Sprintf("the landing workflow run ended %s after submitting its result", attempt.Status))
	}
	return true, nil
}

func (s *queueState) dispatchLanding(ctx context.Context, last *QueueEntry) error {
	landing := s.landing
	if landing.Attempt >= maxLandingAttempts {
		return s.failLandingAttempt(ctx, landing.FailureReason)
	}
	landing.Attempt++
	landing.Outcome, landing.Workflow = pull_model.MergeQueueLandingDispatching, s.rule.MergeQueue.LandingWorkflow
	landing.DeadlineUnix = timeutil.TimeStampNow().AddDuration(s.rule.MergeQueue.LandingTimeout())
	if err := pull_model.UpdateMergeQueueLandingCols(ctx, landing, "attempt", "outcome", "workflow", "deadline_unix"); err != nil { // before the run exists, so recovery can find it
		return err
	}
	if key, _ := git.GetSigningKey(ctx); key == nil && s.rule.RequireSignedCommits {
		landing.Attempt = maxLandingAttempts // no attempt can succeed
		return s.failLandingAttempt(ctx, "the branch requires signed commits, and the server has no key to sign the landing commit")
	}
	payload, err := convert.ToMergeGroupLandingPayload(ctx, last.Enqueuer, s.repo, landing)
	if err != nil {
		log.Error("ToMergeGroupLandingPayload %d: %v", landing.ID, err)
		return s.failLandingAttempt(ctx, "the landing workflow could not start")
	}
	runID, err := actions_service.DispatchMergeQueueLanding(ctx, last.Enqueuer, s.repo, landing.Workflow, payload)
	if errors.Is(err, util.ErrNotExist) || errors.Is(err, util.ErrInvalidArgument) {
		return s.failLandingAttempt(ctx, err.Error())
	} else if err != nil {
		log.Error("DispatchMergeQueueLanding %d: %v", landing.ID, err) // pull requests see no internal error
		return s.recoverDispatch(ctx)                                  // the run may exist anyway
	}
	return s.recordLandingRun(ctx, runID) // on failure, the next pass resumes the run whether or not it was recorded
}

// recoverDispatch adopts the run an interrupted dispatch of the current attempt started, or fails the attempt.
func (s *queueState) recoverDispatch(ctx context.Context) error {
	landing := s.landing
	runs, err := db.Find[actions_model.ActionRun](ctx, actions_model.FindRunOptions{
		RepoID: s.repo.ID, Ref: landing.Builds[len(landing.Builds)-1].Ref, CommitSHA: landing.CandidateSHA,
	})
	if err != nil {
		return err
	}
	for _, run := range runs {
		if payload := actions_service.MergeQueueLandingPayload(run); payload != nil && payload.MergeGroup.LandingID == landing.ID && payload.MergeGroup.LandingAttempt == landing.Attempt &&
			run.WorkflowID == landing.Workflow && !run.Status.IsDone() { // a run that ended without recording failed either way
			return s.recordLandingRun(ctx, run.ID)
		}
	}
	return s.failLandingAttempt(ctx, "the landing workflow could not start")
}

func (s *queueState) recordLandingRun(ctx context.Context, runID int64) error {
	landing := s.landing
	landing.Outcome, landing.RunID = pull_model.MergeQueueLandingPending, runID
	return pull_model.UpdateMergeQueueLandingCols(ctx, landing, "outcome", "run_id")
}

// failLandingAttempt asks the landing workflow again, or lands without a landing commit once every attempt failed.
// A landing failure never dequeues the group, since its pull requests passed their checks.
func (s *queueState) failLandingAttempt(ctx context.Context, reason string) error {
	landing := s.landing
	log.Warn("Merge queue landing %d of repo %d branch %s, attempt %d: %s", landing.ID, s.repo.ID, s.branch, landing.Attempt, reason)
	if landing.RunID != 0 {
		s.cancelLandingRun(ctx, landing.RunID)
	}
	landing.Outcome = util.Iif(landing.Attempt >= maxLandingAttempts, pull_model.MergeQueueLandingFailed, pull_model.MergeQueueLandingPrepared)
	landing.RunID, landing.RunAttemptID, landing.LandingSHA, landing.Tags, landing.ResultDigest, landing.FailureReason = 0, 0, "", nil, "", reason
	if err := pull_model.UpdateMergeQueueLandingCols(ctx, landing, "outcome", "attempt", "workflow", "run_id", "run_attempt_id", "landing_sha", "tags", "result_digest", "failure_reason"); err != nil {
		return err
	}
	if err := s.removeLandingRefs(ctx, landing.RefPrefix()+"landing", landing.RefPrefix()+"tags/"); err != nil {
		log.Error("Remove landing commit refs of merge queue landing %d: %v", landing.ID, err) // retiring the landing removes them
	}
	addToQueue(s.repo.ID, s.branch)
	return nil
}

// cancelLandingRun cancels a landing workflow run whose result is no longer wanted.
func (s *queueState) cancelLandingRun(ctx context.Context, runID int64) {
	run, err := actions_model.GetRunByRepoAndID(ctx, s.repo.ID, runID)
	if err != nil || run.Status.IsDone() {
		return
	}
	if jobs, err := actions_model.GetLatestAttemptJobsByRun(ctx, run); err != nil {
		log.Error("GetLatestAttemptJobsByRun %d: %v", run.ID, err)
	} else if _, err := actions_service.CancelRun(ctx, run, jobs); err != nil {
		log.Error("Cancel landing workflow run %d: %v", run.ID, err)
	}
}

// landingPush returns how the landing lands the group on base, and whether the rule still allows its landing commit.
func (s *queueState) landingPush(ctx context.Context, group []*QueueEntry, base string) (*pull_service.MergeQueueLandingPush, bool, error) {
	landing := s.landing
	push := &pull_service.MergeQueueLandingPush{BaseSHA: base, Ref: landing.Builds[len(landing.Builds)-1].Ref, Builds: landing.Builds}
	if landing.Outcome != pull_model.MergeQueueLandingCommit {
		return push, true, nil
	}
	// the rule may have changed since the landing workflow submitted the commit
	if s.rule.MergeQueue.LandingWorkflow == "" {
		return nil, false, nil
	} else if ok, err := s.rebuiltAsTested(ctx, group[len(group)-1], base, landing.LandingSHA); err != nil || !ok {
		return nil, false, err
	}
	tagGlobs, err := s.rule.MergeQueue.LandingTagGlobs()
	if err != nil {
		return nil, false, err
	}
	push.Ref = landing.RefPrefix() + "landing"
	for _, tag := range landing.Tags {
		if !matchesAny(tagGlobs, tag) {
			return nil, false, nil
		}
		push.ExtraRefspecs = append(push.ExtraRefspecs, landing.RefPrefix()+"tags/"+tag+":"+git.TagPrefix+tag)
	}
	return push, true, nil
}

// noteLandedWithoutCommit tells the pull requests of entries the landing published why they landed without a landing
// commit. It runs before the entries leave the queue, so recovery repeats rather than loses it.
func (s *queueState) noteLandedWithoutCommit(ctx context.Context, entry *QueueEntry) error {
	if s.landing == nil || s.landing.Outcome != pull_model.MergeQueueLandingFailed || !s.landing.Contains(entry.ID) {
		return nil
	}
	pulls, err := entryPulls(ctx, entry.MergeQueueEntry, entry.PullRequest)
	if err != nil {
		return err
	}
	bot := user_model.NewActionsUser()
	for _, pr := range pulls {
		content := fmt.Sprintf("The merge queue landed this pull request without a landing commit: %s.", s.landing.FailureReason)
		if _, err := issue_service.CreateIssueComment(ctx, bot, s.repo, pr.Issue, content, nil); err != nil {
			return err
		}
	}
	return nil
}

// SubmitLanding records the landing workflow's result for a landing: the landing commit and tags, or none.
func SubmitLanding(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, id int64, opts *api.SubmitMergeQueueLandingOption) error {
	landing, err := pull_model.GetMergeQueueLandingByID(ctx, repo.ID, id)
	if err != nil {
		return err
	}
	runID, runAttemptID := landing.RunID, int64(0)
	if taskID, ok := user_model.GetActionsUserTaskID(doer); ok {
		task, err := actions_model.GetTaskByID(ctx, taskID)
		if err != nil {
			return err
		}
		if err := task.LoadJob(ctx); err != nil {
			return err
		}
		if task.Status != actions_model.StatusRunning || task.Job.RunID != landing.RunID || task.RepoID != repo.ID {
			return util.NewPermissionDeniedErrorf("only the landing workflow run of the current attempt can submit its result")
		}
		runAttemptID = task.Job.RunAttemptID
	} else if !access_model.IsUserRepoAdmin(ctx, repo, doer) {
		return util.NewPermissionDeniedErrorf("only the landing workflow or a repository administrator can submit a landing result")
	} else if run, err := actions_model.GetRunByRepoAndID(ctx, repo.ID, landing.RunID); err != nil {
		return err
	} else {
		runAttemptID = run.LatestAttemptID
	}
	if opts.Skip && (opts.Message != "" || len(opts.Files) > 0 || len(opts.Tags) > 0) {
		return util.NewInvalidArgumentErrorf("a skipped landing has no message, files or tags")
	}
	encoded, err := json.Marshal(opts)
	if err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(encoded))
	err = globallock.LockAndDo(ctx, pull_model.MergeQueueLockKey(repo.ID, landing.BaseBranch), func(ctx context.Context) error {
		if landing, err = pull_model.GetMergeQueueLandingByID(ctx, repo.ID, id); err != nil {
			return err
		}
		switch {
		case landing.RunID != runID || landing.CandidateSHA == "":
			return util.NewAlreadyExistErrorf("the landing is not waiting for a result")
		case landing.Outcome != pull_model.MergeQueueLandingPending:
			if landing.ResultDigest == digest { // a retry after a lost response
				return nil
			}
			return util.NewAlreadyExistErrorf("the landing is not waiting for a result")
		case landing.DeadlineUnix <= timeutil.TimeStampNow():
			return util.NewInvalidArgumentErrorf("the landing workflow timed out")
		}
		rule, err := git_model.GetFirstMatchProtectedBranchRule(ctx, repo.ID, landing.BaseBranch)
		if err != nil {
			return err
		} else if rule == nil || !rule.RequireMergeQueue {
			return util.NewInvalidArgumentErrorf("the branch no longer requires a merge queue")
		}
		landing.Outcome, landing.ResultDigest, landing.RunAttemptID = pull_model.MergeQueueLandingSkip, digest, runAttemptID
		if !opts.Skip {
			if landing.LandingSHA, landing.Tags, err = writeLandingCommit(ctx, repo, rule, landing, opts); err != nil {
				return err
			}
			if landing.LandingSHA != "" {
				landing.Outcome = pull_model.MergeQueueLandingCommit
			}
		}
		if submitted, err := pull_model.SubmitMergeQueueLandingResult(ctx, landing, runID); err != nil {
			return err
		} else if !submitted {
			return util.NewAlreadyExistErrorf("the landing is not waiting for a result")
		}
		return nil
	})
	if err != nil {
		return err
	}
	addToQueue(repo.ID, landing.BaseBranch)
	return nil
}

// writeLandingCommit writes the landing commit on the landing's candidate and its tags under the landing's refs. It
// returns no commit when the files are unchanged.
func writeLandingCommit(ctx context.Context, repo *repo_model.Repository, rule *git_model.ProtectedBranch, landing *pull_model.MergeQueueLanding, opts *api.SubmitMergeQueueLandingOption) (string, []string, error) {
	cfg := rule.MergeQueue
	switch {
	case strings.TrimSpace(opts.Message) == "":
		return "", nil, util.NewInvalidArgumentErrorf("the landing commit needs a message")
	case len(opts.Files) == 0 || len(opts.Files) > maxLandingFiles:
		return "", nil, util.NewInvalidArgumentErrorf("a landing commit changes 1 to %d files", maxLandingFiles)
	case len(opts.Tags) > maxLandingTags:
		return "", nil, util.NewInvalidArgumentErrorf("a landing creates at most %d tags", maxLandingTags)
	case slices.Contains(opts.Files, nil) || slices.Contains(opts.Tags, nil):
		return "", nil, util.NewInvalidArgumentErrorf("files and tags must not be null")
	}
	message, err := git.PrepareObjectMessage(git.ObjectCommit, opts.Message)
	if err != nil {
		return "", nil, err
	}
	tagGlobs, err := cfg.LandingTagGlobs()
	if err != nil {
		return "", nil, err
	}
	tagMessages := map[string]string{}
	for _, tag := range opts.Tags {
		ref := git.TagPrefix + tag.Name
		if _, repeated := tagMessages[tag.Name]; repeated || !git.IsValidRefPattern(ref) {
			return "", nil, util.NewInvalidArgumentErrorf("invalid or repeated tag name %q", tag.Name)
		} else if !matchesAny(tagGlobs, tag.Name) {
			return "", nil, util.NewInvalidArgumentErrorf("tag %q does not match the landing tag patterns", tag.Name)
		} else if git.IsReferenceExist(ctx, repo, ref) {
			return "", nil, util.NewInvalidArgumentErrorf("tag %q already exists", tag.Name)
		}
		if tagMessages[tag.Name], err = git.PrepareObjectMessage(git.ObjectTag, tag.Message); err != nil {
			return "", nil, err
		}
	}
	for name := range tagMessages {
		for other := range tagMessages {
			if strings.HasPrefix(other, name+"/") {
				return "", nil, util.NewInvalidArgumentErrorf("tags %q and %q cannot both exist", name, other)
			}
		}
	}
	neutral, err := cfg.TestNeutralFileGlobs()
	if err != nil {
		return "", nil, err
	}

	tmpDir, cleanup, err := setting.AppDataTempDir("merge-queue").MkdirTempRandom("landing-" + strconv.FormatInt(landing.ID, 10))
	if err != nil {
		return "", nil, err
	}
	defer cleanup()
	env := append(os.Environ(), "GIT_INDEX_FILE="+filepath.Join(tmpDir, "index"))
	if err := gitcmd.NewCommand("read-tree").AddDynamicArguments(landing.CandidateSHA).WithRepo(repo).WithEnv(env).RunWithStderr(ctx); err != nil {
		return "", nil, err
	}
	seen := container.Set[string]{}
	for _, file := range opts.Files {
		p := file.Path
		if p == "" || path.Clean(p) != p || strings.HasPrefix(p, "/") || p == ".." || strings.HasPrefix(p, "../") || strings.ContainsAny(p, "\\\x00") || !seen.Add(p) {
			return "", nil, util.NewInvalidArgumentErrorf("invalid or repeated landing file path %q", p)
		}
		if !matchesAny(neutral, p) {
			return "", nil, util.NewInvalidArgumentErrorf("landing file %q does not match the test-neutral file patterns", p)
		}
		if rule.IsProtectedFile(nil, strings.ToLower(p)) {
			return "", nil, util.NewInvalidArgumentErrorf("landing file %q is protected", p)
		}
		if len(file.Content) > maxLandingFileSize {
			return "", nil, util.NewInvalidArgumentErrorf("landing file %q exceeds %d bytes", p, maxLandingFileSize)
		}
		entry, _, err := gitcmd.NewCommand("ls-tree", "-z").AddDynamicArguments(landing.CandidateSHA).AddDashesAndList(p).WithRepo(repo).RunStdString(ctx)
		if err != nil {
			return "", nil, err
		}
		meta, name, _ := strings.Cut(strings.TrimSuffix(entry, "\x00"), "\t")
		mode, kind, _ := strings.Cut(meta, " ")
		if name != p || (mode != "100644" && mode != "100755") || !strings.HasPrefix(kind, "blob ") {
			return "", nil, util.NewInvalidArgumentErrorf("landing file %q is not an existing regular file", p)
		}
		blob, _, err := gitcmd.NewCommand("hash-object", "-w", "--stdin").WithRepo(repo).WithStdinBytes(file.Content).RunStdString(ctx)
		if err != nil {
			return "", nil, err
		}
		if err := gitcmd.NewCommand("update-index", "--cacheinfo").AddDynamicArguments(mode + "," + strings.TrimSpace(blob) + "," + p).WithRepo(repo).WithEnv(env).RunWithStderr(ctx); err != nil {
			return "", nil, err
		}
	}
	tree, _, err := gitcmd.NewCommand("write-tree").WithRepo(repo).WithEnv(env).RunStdString(ctx)
	if err != nil {
		return "", nil, err
	}
	candidateTree, err := git.GetFullCommitID(ctx, repo, landing.CandidateSHA+"^{tree}")
	if err != nil {
		return "", nil, err
	}
	if tree = strings.TrimSpace(tree); tree == candidateTree {
		if len(tagMessages) > 0 {
			return "", nil, util.NewInvalidArgumentErrorf("tags need a landing commit that changes files")
		}
		return "", nil, nil
	}

	// the queue, not a user, writes the landing commit, so the server signs it whenever it has a key
	bot := user_model.NewActionsUser()
	author := &git.Signature{Name: bot.GitName(), Email: bot.GetPlaceholderEmail(), When: time.Now()}
	committer := author
	cmd := gitcmd.NewCommand("commit-tree").AddDynamicArguments(tree).AddArguments("-p").AddDynamicArguments(landing.CandidateSHA)
	if key, signer := git.GetSigningKey(ctx); key != nil {
		if key.Format != "" {
			cmd.AddConfig("gpg.format", key.Format)
		}
		cmd.AddOptionFormat("-S%s", key.KeyID)
		if repo.GetTrustModel() == repo_model.CommitterTrustModel || repo.GetTrustModel() == repo_model.CollaboratorCommitterTrustModel {
			committer = signer
		}
	} else if rule.RequireSignedCommits {
		return "", nil, util.NewInvalidArgumentErrorf("the branch requires signed commits, and the server has no key to sign the landing commit")
	} else {
		cmd.AddArguments("--no-gpg-sign")
	}
	commitEnv := append(os.Environ(),
		"GIT_AUTHOR_NAME="+author.Name, "GIT_AUTHOR_EMAIL="+author.Email,
		"GIT_COMMITTER_NAME="+committer.Name, "GIT_COMMITTER_EMAIL="+committer.Email)
	stdout := new(bytes.Buffer)
	if err := cmd.WithRepo(repo).WithEnv(commitEnv).WithStdoutBuffer(stdout).WithStdinBytes(message).RunWithStderr(ctx); err != nil {
		return "", nil, fmt.Errorf("writeLandingCommit: %w", err)
	}
	commitID := strings.TrimSpace(stdout.String())

	tags := slices.Sorted(maps.Keys(tagMessages))
	objects := make([]string, len(tags))
	for i, tag := range tags {
		objects[i] = commitID
		if tagMessages[tag] == "" {
			continue
		}
		tagObject := fmt.Sprintf("object %s\ntype commit\ntag %s\ntagger %s <%s> %d +0000\n\n%s", commitID, tag, author.Name, author.Email, author.When.Unix(), tagMessages[tag])
		out, _, err := gitcmd.NewCommand("mktag").WithRepo(repo).WithStdinBytes(tagObject).RunStdString(ctx)
		if err != nil {
			return "", nil, fmt.Errorf("writeLandingCommit: tag %s: %w", tag, err)
		}
		objects[i] = strings.TrimSpace(out)
	}
	for i, tag := range tags { // the refs come before the landing records them, so a crash leaves only refs a retire removes
		if err := git.UpdateRef(ctx, repo, landing.RefPrefix()+"tags/"+tag, objects[i]); err != nil {
			return "", nil, err
		}
	}
	if err := git.UpdateRef(ctx, repo, landing.RefPrefix()+"landing", commitID); err != nil {
		return "", nil, err
	}
	return commitID, tags, nil
}
