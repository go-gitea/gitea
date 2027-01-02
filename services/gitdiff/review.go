// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package gitdiff

import (
	"context"
	"errors"
	"fmt"
	"slices"

	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	"gitea.dev/modules/base"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
)

func GetViewedFiles(ctx context.Context, gitRepo *git.Repository, issue *issues_model.Issue, userID int64, baseTip string) ([]pull_model.ReviewViewedFile, error) {
	legacy, err := pull_model.GetLegacyReview(ctx, userID, issue.PullRequest.ID)
	if err != nil {
		return nil, err
	}
	if legacy != nil {
		files, err := restoreViewedFiles(ctx, gitRepo, issue, legacy, baseTip)
		if err != nil {
			log.Warn("Cannot reconstruct legacy review %d, will retry: %v", legacy.ID, err)
		} else if err := legacy.Migrate(ctx, files); err != nil {
			return nil, err
		}
	}
	return pull_model.GetViewedFiles(ctx, userID, issue.PullRequest.ID)
}

func restoreViewedFiles(ctx context.Context, gitRepo *git.Repository, issue *issues_model.Issue, legacy *pull_model.ReviewState, baseTip string) ([]pull_model.ReviewViewedFile, error) {
	pr := issue.PullRequest
	if pr.HasMerged || legacy.CommitSHA == "" || baseTip == "" {
		return nil, nil
	}
	// Marks could be inherited from any earlier visit, not just the last update.
	branch, err := git_model.GetBranchExisting(ctx, pr.BaseRepoID, pr.BaseBranch)
	if git_model.IsErrBranchNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if branch.CommitID != baseTip || branch.UpdatedUnix == 0 || branch.UpdatedUnix >= issue.CreatedUnix {
		return nil, nil
	}
	changes, err := issues_model.CountComments(ctx, &issues_model.FindCommentsOptions{IssueID: issue.ID, Type: issues_model.CommentTypeChangeTargetBranch})
	if err != nil || changes != 0 {
		return nil, err
	}
	remaining := 0
	for _, state := range legacy.UpdatedFiles {
		if state == pull_model.Viewed {
			remaining++
		}
	}
	if remaining == 0 {
		return nil, nil
	}
	// Reconstruct the unfiltered comparison at the recorded head, never at today's head.
	var files []pull_model.ReviewViewedFile
	_, err = getDiffTree(ctx, gitRepo, true, baseTip, legacy.CommitSHA, nil, func(file *DiffTreeRecord) bool {
		if legacy.UpdatedFiles[file.HeadPath] == pull_model.Viewed {
			files = append(files, pull_model.ReviewViewedFile{
				UserID: legacy.UserID, PullID: legacy.PullID, UpdatedUnix: legacy.UpdatedUnix,
				Path: file.HeadPath, DiffHash: file.reviewHash(),
			})
			remaining--
		}
		return remaining > 0
	})
	if errors.Is(err, util.ErrNotExist) { // the reviewed head was garbage collected
		return nil, nil
	}
	return files, err
}

func (file *DiffTreeRecord) reviewHash() string {
	return base.EncodeSha256(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d\x00%d", file.BasePath, file.HeadPath, file.BaseBlobID, file.HeadBlobID, file.BaseMode, file.HeadMode))
}

type DiffReview struct {
	ViewedFiles map[string]pull_model.ViewedState
	rendered    map[string]*DiffFile
	byPath      map[string][]string
}

func NewDiffReview(diff *Diff, viewed []pull_model.ReviewViewedFile) *DiffReview {
	r := &DiffReview{ViewedFiles: make(map[string]pull_model.ViewedState), rendered: make(map[string]*DiffFile, len(diff.Files)), byPath: make(map[string][]string)}
	for _, file := range diff.Files {
		r.rendered[file.GetDiffFileName()] = file
	}
	for _, file := range viewed {
		r.byPath[file.Path] = append(r.byPath[file.Path], file.DiffHash)
	}
	return r
}

func (r *DiffReview) apply(record *DiffTreeRecord) {
	path := record.HeadPath
	file, hashes := r.rendered[path], r.byPath[path]
	if file == nil && len(hashes) == 0 {
		return
	}
	delete(r.rendered, path)
	delete(r.byPath, path)
	hash := record.reviewHash()
	viewed := slices.Contains(hashes, hash)
	if viewed {
		r.ViewedFiles[path] = pull_model.Viewed
	}
	if file != nil {
		file.ReviewDiffHash = hash
		file.IsViewed = viewed
		file.HasChangedSinceLastReview = !viewed && len(hashes) != 0
	}
}

func GetPullDiffTree(ctx context.Context, gitRepo *git.Repository, opts *DiffCommonOptions, review *DiffReview) (*DiffTree, error) {
	return getDiffTree(ctx, gitRepo, false, opts.BeforeCommitID, opts.AfterCommitID, opts.WhitespaceBehavior, func(file *DiffTreeRecord) bool {
		if review == nil {
			return false
		}
		review.apply(file)
		return len(review.rendered) != 0 || len(review.byPath) != 0
	})
}
