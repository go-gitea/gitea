// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
)

var (
	ErrConflictResolutionOutdated    = util.ErrorWrapTranslatable(util.ErrInvalidArgument, "repo.pulls.conflict_resolution_outdated")
	ErrConflictResolutionUnsupported = util.ErrorWrapTranslatable(util.ErrInvalidArgument, "repo.pulls.conflict_resolution_unsupported")
	ErrConflictMarkersRemain         = util.ErrorWrapTranslatable(util.ErrInvalidArgument, "repo.pulls.conflict_resolution_has_markers")
)

var conflictMarkerRegexp = regexp.MustCompile(`(?m)^(?:<{7}|>{7})(?: |\r?$)`)

// HasConflictMarkers reports whether the content still has "<<<<<<<" or ">>>>>>>" marker lines.
// "=======" is not checked, because it is valid content (e.g. a Markdown heading underline).
func HasConflictMarkers(content string) bool {
	return conflictMarkerRegexp.MatchString(content)
}

// CanResolveConflicts reports whether the doer can resolve the conflicts of the pull request online,
// resolving them means merging the base branch into the head branch, so it follows the "update branch by merge" permission.
func CanResolveConflicts(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User, baseRepoPerm access_model.Permission) (bool, error) {
	if !git.DefaultFeatures().SupportGitMergeTree || pr.HasMerged || !pr.IsFilesConflicted() {
		return false, nil
	}
	if err := pr.LoadHeadRepo(ctx); err != nil {
		return false, err
	}
	if pr.HeadRepo == nil {
		return false, nil
	}
	styles, err := CheckUserAllowedToUpdate(ctx, pr, doer, baseRepoPerm)
	return styles.MergeAllowed, err
}

// ConflictedFiles is the result of merging the head branch with the base branch.
type ConflictedFiles struct {
	// the commits which the conflicts are calculated from, to detect whether the branches were changed afterwards
	HeadCommitID, BaseCommitID string

	Files  []string
	treeID string // the merged tree in the base repository, conflicted files contain conflict markers
}

func GetConflictedFiles(ctx context.Context, pr *issues_model.PullRequest) (*ConflictedFiles, error) {
	if err := pr.LoadBaseRepo(ctx); err != nil {
		return nil, err
	}
	if err := pr.LoadHeadRepo(ctx); err != nil {
		return nil, err
	}
	baseCommitID, err := git.GetFullCommitID(ctx, pr.BaseRepo, git.BranchPrefix+pr.BaseBranch)
	if err != nil {
		return nil, err
	}
	headCommitID, err := git.GetFullCommitID(ctx, pr.HeadRepo, git.BranchPrefix+pr.HeadBranch)
	if err != nil {
		return nil, err
	}
	if !pr.IsSameRepo() {
		if err = fetchHeadCommitIfMissing(ctx, pr, headCommitID); err != nil {
			return nil, err
		}
	}
	// same order as the final merge, then the conflict markers are consistent with the resolved result
	treeID, _, files, err := git.MergeTreeAllConflicts(ctx, pr.BaseRepo, headCommitID, baseCommitID, "")
	if err != nil {
		return nil, err
	}
	return &ConflictedFiles{HeadCommitID: headCommitID, BaseCommitID: baseCommitID, Files: files, treeID: treeID}, nil
}

func fetchHeadCommitIfMissing(ctx context.Context, pr *issues_model.PullRequest, headCommitID string) error {
	baseGitRepo, err := git.OpenRepository(ctx, pr.BaseRepo)
	if err != nil {
		return err
	}
	defer baseGitRepo.Close()
	if baseGitRepo.IsReferenceExist(ctx, headCommitID) {
		return nil
	}
	return git.FetchRemoteTempCommit(ctx, pr.BaseRepo, pr.HeadRepo, headCommitID)
}

// GetConflictedFileContent returns the content of a conflicted file with conflict markers.
func GetConflictedFileContent(ctx context.Context, pr *issues_model.PullRequest, filePath string) (string, error) {
	conflicts, err := GetConflictedFiles(ctx, pr)
	if err != nil {
		return "", err
	}
	if !slices.Contains(conflicts.Files, filePath) {
		return "", util.ErrNotExist
	}
	content, _, err := gitcmd.NewCommand("cat-file", "blob").
		AddDynamicArguments(conflicts.treeID + ":" + filePath).
		WithRepo(pr.BaseRepo).RunStdBytes(ctx)
	if err != nil {
		return "", fmt.Errorf("GetConflictedFileContent: %w", err)
	}
	// Conflicts without markers (binary files, modify/delete, ...) can't be resolved by editing the text.
	if !HasConflictMarkers(string(content)) {
		return "", ErrConflictResolutionUnsupported
	}
	// merge-tree labels the sides with the given commit IDs, show the branch names instead
	labels := strings.NewReplacer(
		"<<<<<<< "+conflicts.HeadCommitID, "<<<<<<< "+pr.HeadBranch,
		">>>>>>> "+conflicts.BaseCommitID, ">>>>>>> "+pr.BaseBranch,
	)
	return labels.Replace(string(content)), nil
}

// ConflictResolution is the resolved content of all conflicted files, calculated from the given commits.
type ConflictResolution struct {
	HeadCommitID, BaseCommitID string
	Files                      map[string]string // file path => resolved content
}

// ResolveConflicts merges the base branch into the head branch with the resolved files, like the "update branch by merge" action.
func ResolveConflicts(pr *issues_model.PullRequest, doer *user_model.User, resolution *ConflictResolution) error {
	ctx := graceful.GetManager().HammerContext() // don't abort the git operation even if the user's request is canceled
	if err := resolveConflictsLocked(ctx, pr, doer, resolution); err != nil {
		return err
	}
	// the hook checks it asynchronously, the page after redirecting must not show the outdated conflicts
	// (it needs the pull request lock, so it must run after the lock is released)
	StartPullRequestCheckImmediately(ctx, pr)
	return nil
}

func resolveConflictsLocked(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User, resolution *ConflictResolution) error {
	if err := issues_model.CheckBranchNotQueuedForMerge(ctx, pr.HeadRepoID, pr.HeadBranch); err != nil {
		return err
	}

	releaser, err := globallock.Lock(ctx, getPullWorkingLockKey(pr.ID))
	if err != nil {
		return fmt.Errorf("resolveConflictsLocked: lock: %w", err)
	}
	defer releaser()

	if err = pr.LoadBaseRepo(ctx); err != nil {
		return err
	}
	if err = pr.LoadHeadRepo(ctx); err != nil {
		return err
	}
	headCommitID, err := git.GetFullCommitID(ctx, pr.HeadRepo, git.BranchPrefix+pr.HeadBranch)
	if err != nil {
		return err
	}
	if headCommitID != resolution.HeadCommitID {
		return ErrConflictResolutionOutdated
	}

	reversePR := newReversePullRequest(pr)
	message := fmt.Sprintf("Merge branch '%s' into %s", pr.BaseBranch, pr.HeadBranch)
	_, err = doMergeTreeAndPush(ctx, reversePR, doer, repo_model.MergeStyleMerge, message, mergeAndPushOptions{
		expectedHeadCommitID: resolution.BaseCommitID, // the head of the reversed pull request is the base branch
		resolveConflicts: func(treeID string, conflictFiles []string) (string, error) {
			return writeResolvedTree(ctx, pr.HeadRepo, treeID, conflictFiles, resolution.Files)
		},
	})
	if IsErrSHADoesNotMatch(err) {
		return ErrConflictResolutionOutdated
	} else if err != nil {
		return err
	}
	// the push hook already moved the head ref, so the page doesn't offer the update again before the push is synchronized
	if err = syncCommitDivergence(ctx, pr); err != nil {
		log.Error("syncCommitDivergence %-v: %v", pr, err)
	}
	return nil
}

// writeResolvedTree replaces the conflicted files of the merged tree with the resolved content, and returns the new tree ID.
func writeResolvedTree(ctx context.Context, repo git.RepositoryFacade, treeID string, conflictFiles []string, resolved map[string]string) (string, error) {
	// every conflicted file must be resolved, and no other file can be changed
	if len(resolved) != len(conflictFiles) || slices.ContainsFunc(conflictFiles, func(f string) bool { _, ok := resolved[f]; return !ok }) {
		return "", ErrConflictResolutionOutdated
	}
	for _, content := range resolved {
		if HasConflictMarkers(content) {
			return "", ErrConflictMarkersRemain
		}
	}

	gitRepo, err := git.OpenRepository(ctx, repo)
	if err != nil {
		return "", err
	}
	defer gitRepo.Close()
	indexFilename, _, cancel, err := gitRepo.ReadTreeToTemporaryIndex(ctx, treeID)
	if err != nil {
		return "", err
	}
	defer cancel()
	env := append(os.Environ(), "GIT_INDEX_FILE="+indexFilename)

	// keep the file modes, "ls-files --stage -z" outputs: <mode> SP <object> SP <stage> TAB <path> NUL
	stdout, _, err := gitcmd.NewCommand("ls-files", "--stage", "-z").AddDashesAndList(conflictFiles...).WithRepo(gitRepo).WithEnv(env).RunStdBytes(ctx)
	if err != nil {
		return "", fmt.Errorf("writeResolvedTree: ls-files: %w", err)
	}
	fileModes := map[string]string{}
	for entry := range bytes.SplitSeq(stdout, []byte{0}) {
		if info, filePath, ok := strings.Cut(string(entry), "\t"); ok {
			fileModes[filePath], _, _ = strings.Cut(info, " ")
		}
	}

	var indexInfo bytes.Buffer
	for filePath, content := range resolved {
		blobID, err := gitRepo.HashObjectBytes(ctx, []byte(content))
		if err != nil {
			return "", fmt.Errorf("writeResolvedTree: hash-object: %w", err)
		}
		fmt.Fprintf(&indexInfo, "%s blob %s\t%s\x00", util.IfZero(fileModes[filePath], "100644"), blobID, filePath)
	}
	err = gitcmd.NewCommand("update-index", "--replace", "-z", "--index-info").
		WithRepo(gitRepo).WithEnv(env).WithStdinBytes(indexInfo.Bytes()).RunWithStderr(ctx)
	if err != nil {
		return "", fmt.Errorf("writeResolvedTree: update-index: %w", err)
	}
	newTreeID, _, err := gitcmd.NewCommand("write-tree").WithRepo(gitRepo).WithEnv(env).RunStdString(ctx)
	if err != nil {
		return "", fmt.Errorf("writeResolvedTree: write-tree: %w", err)
	}
	return strings.TrimSpace(newTreeID), nil
}
