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
	"gitea.dev/modules/util"
)

// FollowCodeLines returns the lines of a code comment in the other commit, none if the first or last one changed, intact also covers those in between
func FollowCodeLines(ctx context.Context, gitRepo *git.Repository, comment *issues_model.Comment, commitID string) (lines issues_model.CodeLines, intact bool, _ error) {
	lines = comment.CodeLines()
	if lines.CommitID == commitID {
		return lines, true, nil
	}
	if !git.IsStringValidObjectID(nil, commitID) {
		return issues_model.CodeLines{}, false, nil
	}
	type hunksKey struct{ oldCommitID, newCommitID, path string }
	hunks, err := cache.GetWithContextCache(ctx, "diffHunks", hunksKey{lines.CommitID, commitID, comment.TreePath},
		func(ctx context.Context, key hunksKey) ([]git.FileDiffHunk, error) {
			return git.GetFileDiffHunks(ctx, gitRepo, key.oldCommitID, key.newCommitID, key.path)
		})
	if gitcmd.IsStderr(err, gitcmd.StderrBadObject) {
		return issues_model.CodeLines{}, false, nil
	} else if err != nil {
		return issues_model.CodeLines{}, false, err
	}
	startLine, endLine, intact := followCodeRange(hunks, lines.Start, lines.End)
	return issues_model.CodeLines{CommitID: commitID, Start: startLine, End: endLine}, intact, nil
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

// FollowCodeComments groups the code comments of a file by their lines in the displayed commits
func FollowCodeComments(ctx context.Context, gitRepo *git.Repository, lineComments map[int64]issues_model.CommentList, beforeCommitID, afterCommitID string, showOutdated bool) (map[int64]issues_model.CommentList, error) {
	followed := make(map[int64]issues_model.CommentList)
	for line, comments := range lineComments {
		for _, comment := range comments {
			if comment.CodeCommitID() != "" && !(comment.Invalidated && showOutdated) {
				lines, intact, err := FollowCodeLines(ctx, gitRepo, comment, util.Iif(line < 0, beforeCommitID, afterCommitID))
				if err != nil {
					return nil, err
				}
				comment.MoveCodeLines(lines, intact)
			}
			if !comment.Invalidated || showOutdated {
				followed[comment.Line] = append(followed[comment.Line], comment)
			}
		}
	}
	return followed, nil
}
