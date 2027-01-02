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

// FollowCodeLines follows the side of the last line when only one commit is known.
func FollowCodeLines(ctx context.Context, gitRepo *git.Repository, comment *issues_model.Comment, commitID string) (issues_model.CodeLines, bool, error) {
	if comment.Line < 0 {
		return FollowCodeLinesInDiff(ctx, gitRepo, comment, commitID, "")
	}
	return FollowCodeLinesInDiff(ctx, gitRepo, comment, "", commitID)
}

// FollowCodeLinesInDiff returns no lines if the first or last one changed, intact also covers those in between
func FollowCodeLinesInDiff(ctx context.Context, gitRepo *git.Repository, comment *issues_model.Comment, before, after string) (lines issues_model.CodeLines, intact bool, _ error) {
	hunksFor := func(line int64, from string) (string, []git.FileDiffHunk, error) {
		to, head := after, ""
		if line < 0 {
			to, head = before, after
		}
		if from == to {
			return to, nil, nil
		}
		if !git.IsStringValidObjectID(nil, to) {
			return "", nil, git.ErrNotExist{ID: to}
		}
		type hunksKey struct{ from, to, path, head string }
		hunks, err := cache.GetWithContextCache(ctx, "diffHunks", hunksKey{from, to, comment.TreePath, head},
			func(ctx context.Context, key hunksKey) ([]git.FileDiffHunk, error) {
				paths, err := codeCommentPaths(ctx, gitRepo, key.from, key.to, key.path, key.head)
				if err != nil {
					return nil, err
				}
				return git.GetFileDiffHunks(ctx, gitRepo, key.from, key.to, paths)
			})
		return to, hunks, err
	}

	lines = comment.CodeLines()
	commitID, hunks, err := hunksFor(lines.End, lines.CommitID)
	var startHunks []git.FileDiffHunk
	if err == nil && lines.StartCommitID != "" && before != "" && after != "" {
		lines.StartCommitID, startHunks, err = hunksFor(lines.Start, lines.StartCommitID)
	}
	if git.IsErrNotExist(err) || gitcmd.IsStderr(err, gitcmd.StderrBadObject) {
		return issues_model.CodeLines{}, false, nil
	} else if err != nil {
		return issues_model.CodeLines{}, false, err
	}
	sign := util.Iif[int64](lines.End < 0, -1, 1)
	start, end, intact := followCodeRange(hunks, startHunks, sign*lines.Start, sign*lines.End)
	lines.Start, lines.End, lines.CommitID = sign*start, sign*end, commitID
	return lines, intact, nil
}

func followCodeRange(hunks, startHunks []git.FileDiffHunk, oldStartLine, oldEndLine int64) (startLine, endLine int64, intact bool) {
	endLine = followCodeLine(hunks, oldEndLine)
	if oldStartLine < 0 { // the start belongs to the other commit
		startLine = -followCodeLine(startHunks, -oldStartLine)
	} else {
		startLine = followCodeLine(hunks, oldStartLine)
	}
	if startLine == 0 || endLine == 0 {
		return 0, 0, false
	}
	return startLine, endLine, oldStartLine < 0 || !slices.ContainsFunc(hunks, func(hunk git.FileDiffHunk) bool {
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
	for _, comments := range lineComments {
		for _, comment := range comments {
			if comment.CodeCommitID() != "" && !(comment.Invalidated && showOutdated) {
				lines, intact, err := FollowCodeLinesInDiff(ctx, gitRepo, comment, beforeCommitID, afterCommitID)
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
