// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package gitdiff

import (
	"context"
	"slices"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
)

// FollowCodeLines returns the lines of a code comment in another commit, or zeros if the first or last one changed. They are intact if those in between didn't change either.
func FollowCodeLines(ctx context.Context, gitRepo *git.Repository, hunkCache *cache.EphemeralCache, comment *issues_model.Comment, commitID string) (startLine, endLine int64, intact bool, _ error) {
	if comment.CodeCommitID() == commitID {
		return comment.CodeStartLine(), comment.Line, true, nil
	}
	type hunksKey struct{ oldCommitID, newCommitID, path string }
	hunks, err := cache.GetWithEphemeralCache(ctx, hunkCache, "diffHunks", hunksKey{comment.CodeCommitID(), commitID, comment.TreePath},
		func(ctx context.Context, key hunksKey) ([]git.FileDiffHunk, error) {
			return git.GetFileDiffHunks(ctx, gitRepo, key.oldCommitID, key.newCommitID, key.path)
		})
	if gitcmd.IsStderr(err, gitcmd.StderrBadObject) {
		return 0, 0, false, nil
	} else if err != nil {
		return 0, 0, false, err
	}
	startLine, endLine, intact = followCodeRange(hunks, comment.CodeStartLine(), comment.Line)
	return startLine, endLine, intact, nil
}

func followCodeRange(hunks []git.FileDiffHunk, oldStartLine, oldEndLine int64) (startLine, endLine int64, intact bool) {
	if oldEndLine < 0 {
		startLine, endLine, intact = followCodeRange(hunks, -oldStartLine, -oldEndLine)
		return -startLine, -endLine, intact
	}
	startLine, endLine = oldStartLine, followCodeLine(hunks, oldEndLine)
	if oldStartLine > 0 { // the start of a range across both sides refers to the merge base
		startLine = followCodeLine(hunks, oldStartLine)
	}
	if startLine == 0 || endLine == 0 {
		return 0, 0, false
	}
	return startLine, endLine, !slices.ContainsFunc(hunks, func(hunk git.FileDiffHunk) bool {
		return hunk.OldStart <= oldEndLine && hunk.OldStart+hunk.OldCount > oldStartLine
	})
}

func followCodeLine(hunks []git.FileDiffHunk, line int64) int64 {
	current := line
	for _, hunk := range hunks {
		if hunk.OldStart+hunk.OldCount <= line {
			current += hunk.NewCount - hunk.OldCount
		} else if hunk.OldStart <= line {
			return 0
		}
	}
	return current
}

// FollowCodeComments groups the code comments of a file by their lines in the displayed commit. Those it doesn't have are left out or outdated.
func FollowCodeComments(ctx context.Context, gitRepo *git.Repository, lineComments map[int64]issues_model.CommentList, commitID string, showOutdated bool) (map[int64]issues_model.CommentList, error) {
	followed, hunkCache := make(map[int64]issues_model.CommentList), cache.NewEphemeralCache()
	for line, comments := range lineComments {
		for _, comment := range comments {
			displayedLine := line
			if line > 0 && !comment.Invalidated && comment.CodeCommitID() != "" {
				startLine, endLine, intact, err := FollowCodeLines(ctx, gitRepo, hunkCache, comment, commitID)
				switch {
				case err != nil:
					return nil, err
				case intact:
					comment.Line, comment.CommentMetaData.CodeStartLine, comment.CommentMetaData.CodeCommitID = endLine, startLine, commitID
				case endLine == 0 && !showOutdated:
					continue
				case endLine == 0:
					endLine, comment.Invalidated = line, true
				}
				displayedLine = endLine
			}
			followed[displayedLine] = append(followed[displayedLine], comment)
		}
	}
	return followed, nil
}
