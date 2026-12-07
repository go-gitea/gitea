// Copyright 2019 The Gitea Authors.
// All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"uuid"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/gtprof"
	"gitea.dev/modules/httplib"
	"gitea.dev/modules/log"
	"gitea.dev/modules/references"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates/vars"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	issue_service "gitea.dev/services/issue"
	notify_service "gitea.dev/services/notify"
)

// getMergeMessage composes the message used when merging a pull request.
func getMergeMessage(ctx context.Context, baseGitRepo *git.Repository, pr *issues_model.PullRequest, mergeStyle repo_model.MergeStyle, extraVars map[string]string, targets ...*Target) (message, body string, err error) {
	if err := pr.LoadBaseRepo(ctx); err != nil {
		return "", "", err
	}
	if err := pr.LoadHeadRepo(ctx); err != nil {
		return "", "", err
	}
	if err := pr.LoadIssue(ctx); err != nil {
		return "", "", err
	}
	if err := pr.Issue.LoadPoster(ctx); err != nil {
		return "", "", err
	}
	if err := pr.Issue.LoadRepo(ctx); err != nil {
		return "", "", err
	}

	target := &Target{Repo: pr.BaseRepo, Branch: pr.BaseBranch}
	if len(targets) > 0 && targets[0] != nil {
		target = targets[0]
	}
	if target.Repo == nil || target.Branch == "" {
		return "", "", issues_model.ErrInvalidStack
	}
	isExternalTracker := target.Repo.UnitEnabled(ctx, unit.TypeExternalTracker)
	issueReference := "#"
	if isExternalTracker {
		issueReference = "!"
	}

	pullReference := fmt.Sprintf("%s%d", issueReference, pr.Index)
	if target.Repo.ID != pr.BaseRepoID {
		pullReference = httplib.MakeAbsoluteURL(ctx, pr.Issue.Link())
	}
	reviewedOn := "Reviewed-on: " + httplib.MakeAbsoluteURL(ctx, pr.Issue.Link())
	reviewedBy := pr.GetApprovers(ctx)

	if mergeStyle != "" {
		commit, err := baseGitRepo.GetBranchCommit(ctx, target.Repo.DefaultBranch)
		if err != nil {
			return "", "", err
		}
		templateContent, err := resolveMergeMessageTemplate(ctx, baseGitRepo, commit, mergeStyle)
		if err != nil {
			return "", "", err
		}
		if templateContent != "" {
			vars := map[string]string{
				"BaseRepoOwnerName":      target.Repo.OwnerName,
				"BaseRepoName":           target.Repo.Name,
				"BaseBranch":             target.Branch,
				"HeadRepoOwnerName":      "",
				"HeadRepoName":           "",
				"HeadBranch":             pr.HeadBranch,
				"PullRequestTitle":       pr.Issue.Title,
				"PullRequestDescription": pr.Issue.Content,
				"PullRequestPosterName":  pr.Issue.Poster.Name,
				"PullRequestIndex":       strconv.FormatInt(pr.Index, 10),
				"PullRequestReference":   pullReference,
				"ReviewedOn":             reviewedOn,
				"ReviewedBy":             reviewedBy,
			}
			if pr.HeadRepo != nil {
				vars["HeadRepoOwnerName"] = pr.HeadRepo.OwnerName
				vars["HeadRepoName"] = pr.HeadRepo.Name
			}
			maps.Copy(vars, extraVars)
			refs, err := pr.ResolveCrossReferences(ctx)
			if err == nil {
				closeIssueIndexes := make([]string, 0, len(refs))
				closeWord := "close"
				if len(setting.Repository.PullRequest.CloseKeywords) > 0 {
					closeWord = setting.Repository.PullRequest.CloseKeywords[0]
				}
				for _, ref := range refs {
					if ref.RefAction == references.XRefActionCloses {
						if err := ref.LoadIssue(ctx); err != nil {
							return "", "", err
						}
						reference := fmt.Sprintf("%s%d", issueReference, ref.Issue.Index)
						if ref.Issue.RepoID != target.Repo.ID {
							if err := ref.Issue.LoadRepo(ctx); err != nil {
								return "", "", err
							}
							reference = httplib.MakeAbsoluteURL(ctx, ref.Issue.Link())
						}
						closeIssueIndexes = append(closeIssueIndexes, closeWord+" "+reference)
					}
				}
				if len(closeIssueIndexes) > 0 {
					vars["ClosingIssues"] = strings.Join(closeIssueIndexes, ", ")
				} else {
					vars["ClosingIssues"] = ""
				}
			}
			message, body = expandDefaultMergeMessage(templateContent, vars)
			return message, body, nil
		}
	}

	if mergeStyle == repo_model.MergeStyleRebase {
		// for fast-forward rebase, do not amend the last commit if there is no template
		return "", "", nil
	}

	body = fmt.Sprintf("%s\n%s", reviewedOn, reviewedBy)

	// Squash merge has a different from other styles.
	if mergeStyle == repo_model.MergeStyleSquash {
		return fmt.Sprintf("%s (%s)", pr.Issue.Title, pullReference), body, nil
	}

	if target.Repo.ID == pr.HeadRepoID {
		return fmt.Sprintf("Merge pull request '%s' (%s) from %s into %s", pr.Issue.Title, pullReference, pr.HeadBranch, target.Branch), body, nil
	}

	if pr.HeadRepo == nil {
		return fmt.Sprintf("Merge pull request '%s' (%s) from <deleted>:%s into %s", pr.Issue.Title, pullReference, pr.HeadBranch, target.Branch), body, nil
	}

	return fmt.Sprintf("Merge pull request '%s' (%s) from %s:%s into %s", pr.Issue.Title, pullReference, pr.HeadRepo.FullName(), pr.HeadBranch, target.Branch), body, nil
}

// resolveMergeMessageTemplate returns the content of the merge message template for the given
// merge style. It first looks for a style-specific template ({STYLE}_TEMPLATE.md), and falls back
// to the generic DEFAULT_TEMPLATE.md if the style-specific one is not found.
func resolveMergeMessageTemplate(ctx context.Context, baseGitRepo *git.Repository, commit *git.Commit, mergeStyle repo_model.MergeStyle) (string, error) {
	templateFilepath := fmt.Sprintf(".gitea/default_merge_message/%s_TEMPLATE.md", strings.ToUpper(string(mergeStyle)))
	templateContent, err := commit.GetFileContent(ctx, baseGitRepo, templateFilepath, setting.Repository.PullRequest.DefaultMergeMessageSize)
	if err == nil {
		return templateContent, nil
	}
	if !git.IsErrNotExist(err) {
		return "", err
	}
	templateContent, err = commit.GetFileContent(ctx, baseGitRepo, ".gitea/default_merge_message/DEFAULT_TEMPLATE.md", setting.Repository.PullRequest.DefaultMergeMessageSize)
	if err == nil || git.IsErrNotExist(err) {
		return templateContent, nil
	}
	return "", err
}

func expandDefaultMergeMessage(template string, varsMap map[string]string) (message, body string) {
	message = strings.TrimSpace(template)
	if splits := strings.SplitN(message, "\n", 2); len(splits) == 2 {
		message = splits[0]
		body = strings.TrimSpace(splits[1])
	}
	return vars.ExpandShellLike(message, varsMap), vars.ExpandShellLike(body, varsMap)
}

// GetDefaultMergeMessage returns default message used when merging pull request
func GetDefaultMergeMessage(ctx context.Context, baseGitRepo *git.Repository, pr *issues_model.PullRequest, mergeStyle repo_model.MergeStyle, targets ...*Target) (message, body string, err error) {
	return getMergeMessage(ctx, baseGitRepo, pr, mergeStyle, nil, targets...)
}

// ErrInvalidMergeStyle represents an error if merging with disabled merge strategy
type ErrInvalidMergeStyle struct {
	ID    int64
	Style repo_model.MergeStyle
}

// IsErrInvalidMergeStyle checks if an error is a ErrInvalidMergeStyle.
func IsErrInvalidMergeStyle(err error) bool {
	_, ok := err.(ErrInvalidMergeStyle)
	return ok
}

func (err ErrInvalidMergeStyle) Error() string {
	return fmt.Sprintf("merge strategy is not allowed or is invalid [repo_id: %d, strategy: %s]",
		err.ID, err.Style)
}

func (err ErrInvalidMergeStyle) Unwrap() error {
	return util.ErrInvalidArgument
}

func addTestPullRequestTaskAfterWebOperation(pr *issues_model.PullRequest, doer *user_model.User) {
	// This is a duplicated call to AddTestPullRequestTask (it will also be called by the post-receive hook, via a push queue).
	// This call will do some operations (push to base repo, sync commit divergence, add PR conflict check queue task, etc)
	// immediately instead of waiting for the "push queue"'s task. The code is from https://github.com/go-gitea/gitea/pull/7082.
	// But it's really questionable whether it's worth to do it ahead without waiting for the "push queue" task to run.
	// TODO: DUPLICATE-PR-TASK: maybe can try to remove this in 1.26 to see if there is any issue.
	go AddTestPullRequestTask(TestPullRequestOptions{
		RepoID:      pr.BaseRepoID,
		Doer:        doer,
		Branch:      pr.BaseBranch,
		IsSync:      false,
		IsForcePush: false,
		OldCommitID: "",
		NewCommitID: "",
	})
}

func recordMergeIntent(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User, commitID string, wasAutoMerged bool) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		pr.MergedUnix = timeutil.TimeStampNow()
		pr.MergedCommitID = commitID
		pr.MergerID = doer.ID
		_, err := db.GetEngine(ctx).ID(pr.ID).Cols("merged_unix", "merged_commit_id", "merged_base_commit_id", "merged_repo_id", "merged_branch", "merge_base", "merger_id").Update(pr)
		if err != nil {
			return err
		}
		if wasAutoMerged {
			hasScheduledMerge, scheduledMerge, err := pull_model.GetScheduledMergeByPullID(ctx, pr.ID)
			if err != nil {
				return err
			}
			if hasScheduledMerge {
				scheduledMerge.MergedCommitID = commitID
				_, err := db.GetEngine(ctx).ID(scheduledMerge.ID).Cols("merged_commit_id").Update(scheduledMerge)
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// clearMergeIntent reverts recordMergeIntent after the merged commit failed to reach the base repo
func clearMergeIntent(ctx context.Context, pr *issues_model.PullRequest) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		pr.MergedUnix, pr.MergedCommitID, pr.MergerID = 0, "", 0
		if _, err := db.GetEngine(ctx).NoAutoTime().ID(pr.ID).Cols("merged_unix", "merged_commit_id", "merger_id").Update(pr); err != nil {
			return err
		}
		_, err := db.GetEngine(ctx).Where("pull_id=?", pr.ID).Cols("merged_commit_id").Update(&pull_model.AutoMerge{})
		return err
	})
}

func clearUnmergedIntent(ctx context.Context, pr *issues_model.PullRequest) {
	if merged, err := hasPullRequestCommitBeenMerged(ctx, pr); err == nil && !merged && pr.MergedCommitID != "" { // clear the intent only if the commit verifiably didn't reach the base branch
		if err := clearMergeIntent(ctx, pr); err != nil {
			log.Error("Unable to clear merge intent of %-v: %v", pr, err)
		}
	}
}

func hasPullRequestCommitBeenMerged(ctx context.Context, pr *issues_model.PullRequest) (bool, error) {
	if pr.MergedCommitID == "" {
		return false, nil
	}
	if err := pr.LoadBaseRepo(ctx); err != nil {
		return false, err
	}
	repo, branch, err := pr.GetMergedTarget(ctx)
	if err != nil {
		return false, err
	}
	return git.IsCommitInBranch(ctx, repo, pr.MergedCommitID, branch)
}

// Merge merges pull request to base repository.
// Caller should check PR is ready to be merged (review and status checks)
func Merge(outerCtx context.Context, prID int64, doer *user_model.User, mergeStyle repo_model.MergeStyle, expectedHeadCommitID, message string, wasAutoMerged bool) error {
	outerCtxId := uuid.NewV4().String()

	_, outerSpan := gtprof.GetTracer().Start(outerCtx, gtprof.TraceSpanContext)
	outerSpan.SetAttributeString("context.trace-id", outerCtxId) // this attribute is only used internally for debugging purpose
	defer outerSpan.End()

	// TODO: in the future, the contexts from graceful.GetManager() should be wrapped with gtprof tracing, refactor the code to framework-level support
	ctx := graceful.GetManager().HammerContext() // don't abort the git operation even if the user's request is canceled

	ctx, span := gtprof.GetTracer().Start(ctx, gtprof.TraceSpanContext)
	span.SetAttributeString(gtprof.TraceAttrGeneralName, "merge-pull-request")
	span.SetAttributeString(gtprof.TraceAttrGeneralDesc, fmt.Sprintf("merge pull request %d with merge style %s", prID, mergeStyle))
	span.SetAttributeString("context.trace-id-outer", outerCtxId) // this attribute is only used internally for debugging purpose
	defer span.End()

	err := globallock.LockAndDo(ctx, getPullWorkingLockKey(prID), func(ctx context.Context) error {
		pr, err := issues_model.GetPullRequestByID(ctx, prID)
		if err != nil {
			return err
		}
		if err := pr.LoadBaseRepo(ctx); err != nil {
			return fmt.Errorf("unable to load base repo: %w", err)
		} else if err := pr.LoadHeadRepo(ctx); err != nil {
			return fmt.Errorf("unable to load head repo: %w", err)
		} else if err := pr.LoadIssue(ctx); err != nil {
			return fmt.Errorf("unable to load issue: %w", err)
		}

		if err := checkOrdinaryStackMutation(ctx, pr); err != nil {
			return err
		}

		prConfig := pr.BaseRepo.MustGetUnit(ctx, unit.TypePullRequests).PullRequestsConfig()

		// Check if merge style is correct and allowed
		if !prConfig.IsMergeStyleAllowed(mergeStyle) {
			return ErrInvalidMergeStyle{ID: pr.BaseRepo.ID, Style: mergeStyle}
		}

		hasCommitBeenMerged, err := hasPullRequestCommitBeenMerged(ctx, pr)
		if err != nil {
			return err
		}

		if !hasCommitBeenMerged {
			_, err = doMergeAndPush(ctx, pr, doer, mergeStyle, message, mergeAndPushOptions{
				expectedHeadCommitID: expectedHeadCommitID,
				onMergeCommitCreated: func(commitID string) error {
					return recordMergeIntent(ctx, pr, doer, commitID, wasAutoMerged)
				},
			})
			if err != nil {
				clearUnmergedIntent(ctx, pr)
				return err
			}
		}

		_, err = MarkAsMerged(ctx, pr, pr.MergedCommitID, pr.MergedUnix, doer, pr.Status)
		if err != nil {
			return err
		}

		return err
	})
	if err != nil {
		return err
	}

	pr, err := issues_model.GetPullRequestByID(ctx, prID)
	if err != nil {
		return err
	}
	addTestPullRequestTaskAfterWebOperation(pr, doer) // keep the same behavior as old code: always call AddTestPullRequestTask
	return nil
}

func markAsMergedPostProcess(ctx context.Context, prID int64, doer *user_model.User, wasAutoMerged bool) error {
	pr, err := issues_model.GetPullRequestByID(ctx, prID)
	if err != nil {
		return err
	}

	if err := pr.LoadIssue(ctx); err != nil {
		log.Error("LoadIssue %-v: %v", pr, err)
	}

	if err := pr.Issue.LoadRepo(ctx); err != nil {
		log.Error("pr.Issue.LoadRepo %-v: %v", pr, err)
	}
	if err := pr.Issue.Repo.LoadOwner(ctx); err != nil {
		log.Error("LoadOwner for %-v: %v", pr, err)
	}

	if wasAutoMerged {
		notify_service.AutoMergePullRequest(ctx, doer, pr)
	} else {
		notify_service.MergePullRequest(ctx, doer, pr)
	}

	// Reset cached commit count
	targetRepo, targetBranch, err := pr.GetMergedTarget(ctx)
	if err != nil {
		return err
	}
	git.RemoveCommitsCountCache(targetRepo, git.RefNameFromBranch(targetBranch))
	return handleCloseCrossReferences(ctx, pr, doer)
}

func handleCloseCrossReferences(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User) error {
	// Resolve cross-references
	refs, err := pr.ResolveCrossReferences(ctx)
	if err != nil {
		log.Error("ResolveCrossReferences: %v", err)
		return nil
	}

	for _, ref := range refs {
		if err = ref.LoadIssue(ctx); err != nil {
			return err
		}
		if err = ref.Issue.LoadRepo(ctx); err != nil {
			return err
		}
		if ref.RefAction == references.XRefActionCloses && !ref.Issue.IsClosed {
			if err = issue_service.CloseIssue(ctx, ref.Issue, doer, pr.MergedCommitID); err != nil {
				// Allow ErrDependenciesLeft
				if !issues_model.IsErrDependenciesLeft(err) {
					return err
				}
			}
		} else if ref.RefAction == references.XRefActionReopens && ref.Issue.IsClosed {
			if err = issue_service.ReopenIssue(ctx, ref.Issue, doer, pr.MergedCommitID); err != nil {
				return err
			}
		}
	}
	return nil
}

type mergeAndPushOptions struct {
	expectedHeadCommitID string
	onMergeCommitCreated func(commitID string) error
}

// doMergeAndPush performs the merge operation without changing any pull information in database and pushes it up to the base repository
func doMergeAndPush(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User, mergeStyle repo_model.MergeStyle, message string, opts mergeAndPushOptions) (string, error) { //nolint:unparam // non-error result is never used
	if git.DefaultFeatures().SupportGitMergeTree && (mergeStyle == repo_model.MergeStyleMerge || mergeStyle == repo_model.MergeStyleSquash) {
		return doMergeTreeAndPush(ctx, pr, doer, mergeStyle, message, opts)
	}

	// Clone base repo.
	mergeCtx, cancel, err := createTemporaryRepoForMerge(ctx, pr, doer, opts.expectedHeadCommitID)
	if err != nil {
		return "", err
	}
	defer cancel()

	// Merge commits.
	if err := doMergeStyle(mergeCtx, mergeStyle, message); err != nil {
		return "", err
	}

	mergeCommitID, err := git.GetFullCommitID(ctx, mergeCtx.tmpRepo, tmpRepoBaseBranch)
	if err != nil {
		return "", fmt.Errorf("failed to get full commit id for the new merge: %w", err)
	}
	baseCommitID, err := git.GetFullCommitID(ctx, mergeCtx.tmpRepo, git.BranchPrefix+"original_"+tmpRepoBaseBranch)
	if err != nil {
		return "", fmt.Errorf("doMergeAndPush: get original base commit: %w", err)
	}
	return pushMergeCommit(ctx, pr, doer, mergeCtx.tmpRepo, mergeCommitID, baseCommitID, opts)
}

// doMergeTreeAndPush merges or squashes in the base repo, without a temp repo
func doMergeTreeAndPush(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User, mergeStyle repo_model.MergeStyle, message string, opts mergeAndPushOptions) (string, error) {
	baseGitRepo, err := git.OpenRepository(ctx, pr.BaseRepo)
	if err != nil {
		return "", err
	}
	defer baseGitRepo.Close()

	baseCommitID, err := baseGitRepo.GetBranchCommitID(ctx, pr.BaseBranch)
	if err != nil {
		return "", err
	}
	headCommitID, err := git.GetFullCommitID(ctx, pr.HeadRepo, getPullHeadRef(pr))
	if err != nil {
		return "", err
	}
	if opts.expectedHeadCommitID != "" && headCommitID != opts.expectedHeadCommitID {
		return "", ErrSHADoesNotMatch{GivenSHA: opts.expectedHeadCommitID, CurrentSHA: headCommitID}
	}
	if !pr.IsSameRepo() && !baseGitRepo.IsReferenceExist(ctx, headCommitID) {
		if err := git.FetchRemoteTempCommit(ctx, pr.BaseRepo, pr.HeadRepo, headCommitID); err != nil {
			return "", err
		}
	}

	author := doer.NewGitSig()
	committer, signKey := getMergeCommitter(ctx, pr, doer, baseGitRepo, baseCommitID, headCommitID, pr.BaseRepo)
	parents := []string{baseCommitID}
	if mergeStyle == repo_model.MergeStyleSquash {
		if author, err = getAuthorSignatureSquash(ctx, pr, baseGitRepo, git.RefName(baseCommitID), git.RefName(headCommitID)); err != nil {
			return "", err
		}
		message = squashCommitMessage(message, author, committer)
	} else {
		parents = append(parents, headCommitID)
	}

	treeID, hasConflicts, conflictFiles, err := git.MergeTree(ctx, pr.BaseRepo, baseCommitID, headCommitID, "")
	if gitcmd.IsStderr(err, gitcmd.StderrUnrelatedHistories) {
		return "", ErrMergeUnrelatedHistories{Style: mergeStyle, Err: err}
	} else if err != nil {
		return "", err
	} else if hasConflicts {
		return "", ErrMergeConflicts{Style: mergeStyle, StdOut: strings.Join(conflictFiles, "\n")}
	}
	mergeCommitID, err := git.CommitTree(ctx, pr.BaseRepo, author, committer, treeID, git.CommitTreeOpts{
		Parents:   parents,
		Message:   message,
		Key:       signKey,
		NoGPGSign: signKey == nil,
	})
	if err != nil {
		return "", err
	}
	return pushMergeCommit(ctx, pr, doer, pr.BaseRepo, mergeCommitID.String(), baseCommitID, opts)
}

func pushMergeCommit(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User, fromRepo git.RepositoryFacade, mergeCommitID, mergeBase string, opts mergeAndPushOptions) (string, error) {
	// Now it's questionable about where this should go - either after or before the push
	// I think in the interests of data safety - failures to push to the lfs should prevent
	// the merge as you can always remerge.
	if setting.LFS.StartServer {
		if err := LFSPush(ctx, fromRepo, mergeCommitID, mergeBase, pr); err != nil {
			return "", err
		}
	}

	var headUser *user_model.User
	if err := pr.HeadRepo.LoadOwner(ctx); err != nil {
		if !user_model.IsErrUserNotExist(err) {
			log.Error("Can't find user: %d for head repository in %-v: %v", pr.HeadRepo.OwnerID, pr, err)
			return "", err
		}
		log.Warn("Can't find user: %d for head repository in %-v - defaulting to doer: %s - %v", pr.HeadRepo.OwnerID, pr, doer.Name, err)
		headUser = doer
	} else {
		headUser = pr.HeadRepo.Owner
	}

	pr.MergedBaseCommitID = mergeBase
	if opts.onMergeCommitCreated != nil {
		if err := opts.onMergeCommitCreated(mergeCommitID); err != nil {
			return "", err
		}
	}

	// Push back to upstream.
	// This cause an api call to "/api/internal/hook/post-receive/...",
	// If it's merge, all db transaction and operations should be there but not here to prevent deadlock.
	if err := git.PushManaged(ctx, fromRepo, pr.BaseRepo, git.PushOptions{
		Branch: mergeCommitID + ":" + git.BranchPrefix + pr.BaseBranch,
		Env:    repo_module.FullPushingEnvironment(headUser, doer, pr.BaseRepo, pr.BaseRepo.Name, pr.ID, pr.Index),
	}); err != nil {
		return "", err
	}
	return mergeCommitID, nil
}

func doMergeStyle(mergeCtx *mergeContext, mergeStyle repo_model.MergeStyle, message string) error {
	switch mergeStyle {
	case repo_model.MergeStyleMerge:
		return doMergeStyleMerge(mergeCtx, message)
	case repo_model.MergeStyleRebase, repo_model.MergeStyleRebaseMerge:
		return doMergeStyleRebase(mergeCtx, mergeStyle, message)
	case repo_model.MergeStyleSquash:
		return doMergeStyleSquash(mergeCtx, message)
	case repo_model.MergeStyleFastForwardOnly:
		return doMergeStyleFastForwardOnly(mergeCtx)
	default:
		return ErrInvalidMergeStyle{ID: mergeCtx.target.Repo.ID, Style: mergeStyle}
	}
}

// publishMergeObjects returns the base the merge started from and its result, after uploading the LFS objects the result needs.
func publishMergeObjects(mergeCtx *mergeContext) (mergeBaseSHA, mergeCommitID string, err error) {
	mergeBaseSHA, err = git.GetFullCommitID(mergeCtx, mergeCtx.tmpRepo, "original_"+tmpRepoBaseBranch)
	if err != nil {
		return "", "", fmt.Errorf("failed to get full commit id for origin/%s: %w", mergeCtx.target.Branch, err)
	}
	mergeCommitID, err = git.GetFullCommitID(mergeCtx, mergeCtx.tmpRepo, tmpRepoBaseBranch)
	if err != nil {
		return "", "", fmt.Errorf("failed to get full commit id for the new merge: %w", err)
	}

	// Now it's questionable about where this should go - either after or before the push
	// I think in the interests of data safety - failures to push to the lfs should prevent
	// the merge as you can always remerge.
	if setting.LFS.StartServer {
		if err := LFSPush(mergeCtx, mergeCtx.tmpRepo, mergeCommitID, mergeBaseSHA, mergeCtx.pr, mergeCtx.target); err != nil {
			return "", "", err
		}
	}
	return mergeBaseSHA, mergeCommitID, nil
}

// pushMergeToTarget pushes the temporary base branch to the target branch, with the push attributed to the context's pull request.
// A stack landing passes the trunk commit it built on, so the push fails if the trunk moved and the pre-receive hook fences it.
func pushMergeToTarget(mergeCtx *mergeContext, doer *user_model.User, stackBaseSHA string) error {
	pr := mergeCtx.pr
	var headUser *user_model.User
	err := pr.HeadRepo.LoadOwner(mergeCtx)
	if err != nil {
		if !user_model.IsErrUserNotExist(err) {
			log.Error("Can't find user: %d for head repository in %-v: %v", pr.HeadRepo.OwnerID, pr, err)
			return err
		}
		log.Warn("Can't find user: %d for head repository in %-v - defaulting to doer: %s - %v", pr.HeadRepo.OwnerID, pr, doer.Name, err)
		headUser = doer
	} else {
		headUser = pr.HeadRepo.Owner
	}

	mergeCtx.env = repo_module.FullPushingEnvironment(
		headUser,
		doer,
		mergeCtx.target.Repo,
		mergeCtx.target.Repo.Name,
		pr.ID,
		pr.Index,
	)
	pushCmd := gitcmd.NewCommand("push", "origin").AddDynamicArguments(tmpRepoBaseBranch + ":" + git.BranchPrefix + mergeCtx.target.Branch)
	if stackBaseSHA != "" {
		mergeCtx.env = append(mergeCtx.env, repo_module.EnvPushTrigger+"="+string(repo_module.PushTriggerPRMergeToBase))
		pushCmd.AddOptionFormat("--force-with-lease=%s", git.BranchPrefix+mergeCtx.target.Branch+":"+stackBaseSHA)
	}

	// Push back to upstream.
	// This cause an api call to "/api/internal/hook/post-receive/...",
	if err := mergeCtx.PrepareGitCmd(pushCmd).RunWithStderr(mergeCtx); err != nil {
		if strings.Contains(err.Stderr(), "non-fast-forward") || strings.Contains(err.Stderr(), "stale info") {
			return &git.ErrPushOutOfDate{
				StdOut: mergeCtx.outbuf.String(),
				StdErr: err.Stderr(),
				Err:    err,
			}
		} else if strings.Contains(err.Stderr(), "! [remote rejected]") {
			err := &git.ErrPushRejected{
				StdOut: mergeCtx.outbuf.String(),
				StdErr: err.Stderr(),
				Err:    err,
			}
			err.GenerateMessage()
			return err
		}
		return fmt.Errorf("git push: %s", err.Stderr())
	}
	mergeCtx.outbuf.Reset()
	return nil
}

func commitAndSignNoAuthor(ctx *mergeContext, message string) error {
	cmdCommit := gitcmd.NewCommand("commit")
	if err := git.AddObjectMessageArgument(cmdCommit, git.ObjectCommit, message); err != nil {
		return err
	}
	addCommitSigningOptions(cmdCommit, ctx.signKey)
	if err := ctx.PrepareGitCmd(cmdCommit).RunWithStderr(ctx); err != nil {
		return fmt.Errorf("git commit %v: %w\n%s", ctx.pr, err, ctx.outbuf.String())
	}
	return nil
}

func addCommitSigningOptions(cmd *gitcmd.Command, signKey *git.SigningKey) {
	if signKey == nil {
		cmd.AddArguments("--no-gpg-sign")
		return
	}
	if signKey.Format != "" {
		cmd.AddConfig("gpg.format", signKey.Format)
	}
	cmd.AddOptionFormat("--gpg-sign=%s", signKey.KeyID)
}

// ErrMergeConflicts represents an error if merging fails with a conflict
type ErrMergeConflicts struct {
	Style  repo_model.MergeStyle
	StdOut string
	StdErr string
	Err    error
}

// IsErrMergeConflicts checks if an error is a ErrMergeConflicts.
func IsErrMergeConflicts(err error) bool {
	_, ok := err.(ErrMergeConflicts)
	return ok
}

func (err ErrMergeConflicts) Error() string {
	return fmt.Sprintf("Merge Conflict Error: %v: %s\n%s", err.Err, err.StdErr, err.StdOut)
}

// ErrMergeUnrelatedHistories represents an error if merging fails due to unrelated histories
type ErrMergeUnrelatedHistories struct {
	Style  repo_model.MergeStyle
	StdOut string
	StdErr string
	Err    error
}

// IsErrMergeUnrelatedHistories checks if an error is a ErrMergeUnrelatedHistories.
func IsErrMergeUnrelatedHistories(err error) bool {
	_, ok := err.(ErrMergeUnrelatedHistories)
	return ok
}

func (err ErrMergeUnrelatedHistories) Error() string {
	return fmt.Sprintf("Merge UnrelatedHistories Error: %v: %s\n%s", err.Err, err.StdErr, err.StdOut)
}

// ErrMergeDivergingFastForwardOnly represents an error if a fast-forward-only merge fails because the branches diverge
type ErrMergeDivergingFastForwardOnly struct {
	StdOut string
	StdErr string
	Err    error
}

// IsErrMergeDivergingFastForwardOnly checks if an error is a ErrMergeDivergingFastForwardOnly.
func IsErrMergeDivergingFastForwardOnly(err error) bool {
	_, ok := err.(ErrMergeDivergingFastForwardOnly)
	return ok
}

func (err ErrMergeDivergingFastForwardOnly) Error() string {
	return fmt.Sprintf("Merge DivergingFastForwardOnly Error: %v: %s\n%s", err.Err, err.StdErr, err.StdOut)
}

func runMergeCommand(ctx *mergeContext, mergeStyle repo_model.MergeStyle, cmd *gitcmd.Command) error {
	if err := ctx.PrepareGitCmd(cmd).RunWithStderr(ctx); err != nil {
		// Merge will leave a MERGE_HEAD file in the .git folder if there is a conflict
		if _, statErr := os.Stat(filepath.Join(ctx.tmpBasePath, ".git", "MERGE_HEAD")); statErr == nil {
			// We have a merge conflict error
			log.Debug("MergeConflict %-v: %v\n%s\n%s", ctx.pr, err, ctx.outbuf.String(), err.Stderr())
			return ErrMergeConflicts{
				Style:  mergeStyle,
				StdOut: ctx.outbuf.String(),
				StdErr: err.Stderr(),
				Err:    err,
			}
		} else if strings.Contains(err.Stderr(), "refusing to merge unrelated histories") {
			log.Debug("MergeUnrelatedHistories %-v: %v\n%s\n%s", ctx.pr, err, ctx.outbuf.String(), err.Stderr())
			return ErrMergeUnrelatedHistories{
				Style:  mergeStyle,
				StdOut: ctx.outbuf.String(),
				StdErr: err.Stderr(),
				Err:    err,
			}
		} else if mergeStyle == repo_model.MergeStyleFastForwardOnly && strings.Contains(err.Stderr(), "Not possible to fast-forward, aborting") {
			log.Debug("MergeDivergingFastForwardOnly %-v: %v\n%s\n%s", ctx.pr, err, ctx.outbuf.String(), err.Stderr())
			return ErrMergeDivergingFastForwardOnly{
				StdOut: ctx.outbuf.String(),
				StdErr: err.Stderr(),
				Err:    err,
			}
		}
		log.Error("git merge %-v: %v\n%s\n%s", ctx.pr, err, ctx.outbuf.String(), err.Stderr())
		return fmt.Errorf("git merge %v: %w\n%s\n%s", ctx.pr, err, ctx.outbuf.String(), err.Stderr())
	}
	ctx.outbuf.Reset()
	return nil
}

var escapedSymbols = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`([*[?! \\])`)
})

// IsUserAllowedToMerge check if user is allowed to merge PR with given permissions and branch protections
func IsUserAllowedToMerge(ctx context.Context, pr *issues_model.PullRequest, p access_model.Permission, user *user_model.User) (bool, error) {
	repoID, branch, err := issues_model.ResolvePullRequestPolicyTarget(ctx, pr)
	if err != nil {
		return false, err
	}
	if repoID != pr.BaseRepoID {
		repo, err := repo_model.GetRepositoryByID(ctx, repoID)
		if err != nil {
			return false, err
		}
		p, err = access_model.GetDoerRepoPermission(ctx, repo, user)
		if err != nil {
			return false, err
		}
	}
	return isUserAllowedToMergeInRepoBranch(ctx, repoID, branch, p, user)
}

func isUserAllowedToMergeInRepoBranch(ctx context.Context, repoID int64, branch string, p access_model.Permission, user *user_model.User) (bool, error) {
	if user == nil {
		return false, nil
	}

	pb, err := git_model.GetFirstMatchProtectedBranchRule(ctx, repoID, branch)
	if err != nil {
		return false, err
	}

	if (p.CanWrite(unit.TypeCode) && pb == nil) || (pb != nil && git_model.IsUserMergeWhitelisted(ctx, pb, user.ID, p)) {
		return true, nil
	}

	return false, nil
}

// CheckPullBranchProtections checks whether the PR is ready to be merged (reviews and status checks)
func CheckPullBranchProtections(ctx context.Context, pr *issues_model.PullRequest, skipProtectedFilesCheck bool) (err error) {
	if err = pr.LoadBaseRepo(ctx); err != nil {
		return fmt.Errorf("LoadBaseRepo: %w", err)
	}

	pb, err := getPullProtectedBranch(ctx, pr)
	if err != nil {
		return fmt.Errorf("LoadProtectedBranch: %v", err)
	}
	if pb == nil {
		return nil
	}

	isPass, err := IsPullCommitStatusPass(ctx, pr)
	if err != nil {
		return err
	}
	if !isPass {
		return util.ErrorWrap(ErrNotReadyToMerge, "Not all required status checks successful")
	}

	backMerge := IsBackMerge(pb, pr)
	if !backMerge {
		if err := checkPullReviews(ctx, pb, pr); err != nil {
			return err
		}
	}

	outdated, err := isPullBranchOutdated(ctx, pb, pr)
	if err != nil {
		return err
	}
	if outdated {
		return util.ErrorWrap(ErrNotReadyToMerge, "The head branch is behind the base branch")
	}

	if !backMerge && !issue_service.HasAllRequiredCodeownerReviews(ctx, pb, pr) {
		return util.ErrorWrap(ErrNotReadyToMerge, "There are missing code owner reviews")
	}

	if skipProtectedFilesCheck {
		return nil
	}

	stack, err := issues_model.GetPullRequestStack(ctx, pr.ID)
	if err != nil {
		return err
	}
	if stack != nil {
		repository, closer, err := git.RepositoryFromContextOrOpen(ctx, pr.BaseRepo)
		if err != nil {
			return err
		}
		defer closer.Close()
		boundary, err := issues_model.StackComparisonBase(ctx, pr)
		if err != nil {
			return err
		}
		files, err := CheckFileProtection(ctx, repository, pr.HeadBranch, boundary, pr.GetGitHeadRefName(), pb.GetProtectedFilePatterns(), 10, os.Environ())
		if err != nil && !IsErrFilePathProtected(err) {
			return err
		}
		if pb.MergeBlockedByProtectedFiles(files) {
			return util.ErrorWrap(ErrNotReadyToMerge, "Changed protected files")
		}
		return nil
	}
	if pb.MergeBlockedByProtectedFiles(pr.ChangedProtectedFiles) {
		return util.ErrorWrap(ErrNotReadyToMerge, "Changed protected files")
	}

	return nil
}

func checkPullReviews(ctx context.Context, pb *git_model.ProtectedBranch, pr *issues_model.PullRequest) error {
	switch {
	case !issues_model.HasEnoughApprovals(ctx, pb, pr):
		return util.ErrorWrap(ErrNotReadyToMerge, "Does not have enough approvals")
	case issues_model.MergeBlockedByRejectedReview(ctx, pb, pr):
		return util.ErrorWrap(ErrNotReadyToMerge, "There are requested changes")
	case issues_model.MergeBlockedByOfficialReviewRequests(ctx, pb, pr):
		return util.ErrorWrap(ErrNotReadyToMerge, "There are official review requests")
	}
	return nil
}

// MergedManually mark pr as merged manually
func MergedManually(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User, baseGitRepo *git.Repository, mergeCommitRef string) error {
	return globallock.LockAndDo(ctx, getPullWorkingLockKey(pr.ID), func(ctx context.Context) error {
		return db.WithTx(ctx, func(ctx context.Context) error {
			stack, err := issues_model.GetPullRequestStack(ctx, pr.ID)
			if err != nil {
				return err
			}
			if stack != nil {
				if stack.ActiveOperationID != 0 || stack.RepoID != pr.BaseRepoID {
					return ErrPullRequestStacked
				}
				// The row write serializes marking a merge with operation reservation.
				if err := issues_model.AdvanceStackRevision(ctx, stack.ID, stack.Revision); err != nil {
					return err
				}
			}
			if err := checkStackMergeOrder(ctx, pr); err != nil {
				return err
			}
			if err := pr.LoadBaseRepo(ctx); err != nil {
				return err
			}
			prUnit, err := pr.BaseRepo.GetUnit(ctx, unit.TypePullRequests)
			if err != nil {
				return err
			}
			prConfig := prUnit.PullRequestsConfig()

			// Check if merge style is correct and allowed
			if !prConfig.IsMergeStyleAllowed(repo_model.MergeStyleManuallyMerged) {
				return ErrInvalidMergeStyle{ID: pr.BaseRepo.ID, Style: repo_model.MergeStyleManuallyMerged}
			}

			commit, err := baseGitRepo.GetCommit(ctx, mergeCommitRef)
			if err != nil {
				if git.IsErrNotExist(err) {
					return util.NewInvalidArgumentErrorf("commit not found in base repository")
				}
				return err
			}
			mergeCommitRef = commit.ID.String()

			ok, err := git.IsCommitInBranch(ctx, baseGitRepo, mergeCommitRef, pr.BaseBranch)
			if err != nil {
				return err
			}
			if !ok {
				return util.NewInvalidArgumentErrorf("commit not found in base branch")
			}

			_, err = MarkAsMerged(ctx, pr, mergeCommitRef, timeutil.TimeStamp(commit.Author.When.Unix()), doer, issues_model.PullRequestStatusManuallyMerged)
			if err != nil {
				return err
			}
			if stack != nil {
				return issues_model.RecordStackManualMerge(ctx, stack.ID, stack.Revision+1, pr)
			}
			return nil
		})
	})
}

// MarkAsMerged sets a pull request to merged and closes the corresponding issue
// To make sure the pull request is marked as merged correctly, the caller uses multiple-stage operations:
//  1. Create a temp repo from base, merge the head into the temp repo, and get the merged commit ID and timestamp,
//  2. The merged commit ID and related information are stored into pull request
//  3. Push the merged commit to the base repo
//  4. Call MarkAsMerged to mark the pull request as merged and do post-processing (notification, close issues, etc)
//
// If failure occurs in step 1/2/3: the pull request is still open, the base repo is not changed, the doer can start a new merge.
// If failure occurs in step 4: the pull request can be marked as merged by the merged commit ID stored in it later.
func MarkAsMerged(ctx context.Context, pr *issues_model.PullRequest, mergedCommitID string, mergedTimeStamp timeutil.TimeStamp, merger *user_model.User, mergeStatus issues_model.PullRequestStatus) (bool, error) {
	if pr.HasMerged {
		return false, fmt.Errorf("PullRequest[%d] already merged", pr.Index)
	}

	pr.HasMerged = true
	pr.MergedCommitID = mergedCommitID
	pr.MergedUnix = mergedTimeStamp
	pr.Merger = merger
	pr.MergerID = merger.ID
	pr.Status = mergeStatus
	// reset the conflicted files as there cannot be any if we're merged
	pr.ConflictedFiles = []string{}

	if pr.MergedCommitID == "" || pr.MergedUnix == 0 || pr.Merger == nil {
		return false, fmt.Errorf("unable to merge PullRequest[%d], some required fields are empty", pr.Index)
	}

	wasAutoMerged := false
	ok, err := db.WithTx2(ctx, func(ctx context.Context) (bool, error) {
		pr.Issue = nil
		if err := pr.LoadIssue(ctx); err != nil {
			return false, err
		}

		if err := pr.Issue.LoadRepo(ctx); err != nil {
			return false, err
		}

		if err := pr.Issue.Repo.LoadOwner(ctx); err != nil {
			return false, err
		}

		// Handle the scheduled auto merge
		_, scheduledAutoMerge, err := pull_model.GetScheduledMergeByPullID(ctx, pr.ID)
		if err != nil {
			return false, err
		}
		if scheduledAutoMerge != nil {
			wasAutoMerged = scheduledAutoMerge.MergedCommitID == pr.MergedCommitID
			if _, err := pull_model.DeleteScheduledAutoMerge(ctx, pr.ID); err != nil {
				return false, fmt.Errorf("DeleteScheduledAutoMerge[%d]: %v", pr.ID, err)
			}
		}

		// Set issue as closed
		if _, err := issues_model.SetIssueAsClosed(ctx, pr.Issue, pr.Merger, true); err != nil {
			return false, fmt.Errorf("ChangeIssueStatus: %w", err)
		}

		// We need to save all of the data used to compute this merge as it may have already been changed by checkPullRequestBranchMergeable. FIXME: need to set some state to prevent checkPullRequestBranchMergeable from running whilst we are merging.
		if cnt, err := db.GetEngine(ctx).Where("id = ?", pr.ID).
			And("has_merged = ?", false).
			Cols("has_merged, status, merge_base, merged_commit_id, merged_base_commit_id, merged_repo_id, merged_branch, merger_id, merged_unix, conflicted_files").
			Update(pr); err != nil {
			return false, fmt.Errorf("failed to update pr[%d]: %w", pr.ID, err)
		} else if cnt != 1 {
			return false, issues_model.ErrIssueAlreadyChanged
		}

		return true, nil
	})
	if err != nil {
		return false, err
	} else if !ok {
		return false, err
	}
	if err := git.UpdateRef(ctx, pr.Issue.Repo, git.MergedRefNameFromPullIndex(pr.Index).String(), pr.MergedCommitID); err != nil {
		log.Error("UpdateRef for merged head: %v", err)
	}
	if err := git.RemoveRef(ctx, pr.Issue.Repo, git.MergeRefNameFromPullIndex(pr.Index).String()); err != nil {
		log.Error("RemoveRef for test merge: %v", err)
	}

	err = markAsMergedPostProcess(ctx, pr.ID, merger, wasAutoMerged)
	if err != nil {
		// the merge has succeeded, so any other errors are not critical (the merge can't be undone), just log them
		log.Error("markAsMergedPostProcess: %v", err)
	}
	return true, nil
}

func ShouldDeleteBranchAfterMerge(ctx context.Context, userOption *bool, repo *repo_model.Repository, pr *issues_model.PullRequest) (bool, error) {
	if pr.Flow != issues_model.PullRequestFlowGithub {
		// only support GitHub workflow (branch-based)
		// for agit workflow, there is no branch, so nothing to delete
		// TODO: maybe in the future, it should delete the "agit reference (refs/for/xxxx)"?
		return false, nil
	}

	// if user has set an option, respect it
	if userOption != nil {
		return *userOption, nil
	}

	// otherwise, use repository default
	prUnit, err := repo.GetUnit(ctx, unit.TypePullRequests)
	if err != nil {
		return false, err
	}
	return prUnit.PullRequestsConfig().DefaultDeleteBranchAfterMerge, nil
}
