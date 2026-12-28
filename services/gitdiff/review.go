// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package gitdiff

import (
	"context"
	"fmt"
	"slices"

	pull_model "gitea.dev/models/pull"
	"gitea.dev/modules/base"
	"gitea.dev/modules/git"
)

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
	return getDiffTree(ctx, gitRepo, false, opts.BeforeCommitID, opts.AfterCommitID, opts.WhitespaceBehavior, review)
}
