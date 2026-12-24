// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"slices"
	"unicode/utf8"

	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

const codeSuggestionReasonPrefix = "repo.diff.suggestion.not_appliable."

func rejectCodeSuggestion(reason string) error {
	key := codeSuggestionReasonPrefix + reason
	return util.ErrorWrapTranslatable(util.ErrorWrap(util.ErrUnprocessableContent, "%s", key), key)
}

type CodeSuggestionVersion struct {
	CommentID      int64
	ContentVersion int
}

type CodeSuggestionChanges struct {
	Files         map[string][]byte
	Comments      issues_model.CommentList
	Conversations issues_model.CommentList
}

type codeSuggestionLoader struct {
	pr         *issues_model.PullRequest
	headRepo   *git.Repository
	headCommit *git.Commit
	cache      *cache.EphemeralCache
}

func openCodeSuggestionLoader(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest) (*codeSuggestionLoader, error) {
	if pr.Flow != issues_model.PullRequestFlowGithub {
		return nil, util.ErrPermissionDenied
	}
	if err := pr.LoadHeadRepo(ctx); err != nil {
		return nil, err
	}
	if pr.HeadRepo == nil || !pr.HeadRepo.CanContentChange() {
		return nil, util.ErrPermissionDenied
	}
	permission, err := access_model.GetDoerRepoPermission(ctx, pr.HeadRepo, doer)
	if err != nil {
		return nil, err
	}
	if !issues_model.CanMaintainerWriteToBranch(ctx, permission, pr.HeadBranch, doer) {
		return nil, util.ErrPermissionDenied
	}
	protectedBranch, err := git_model.GetFirstMatchProtectedBranchRule(ctx, pr.HeadRepoID, pr.HeadBranch)
	if err != nil {
		return nil, err
	}
	if protectedBranch != nil && !protectedBranch.CanUserPush(ctx, doer, permission) {
		return nil, util.ErrPermissionDenied
	}

	headRepo, err := git.OpenRepositoryFromContext(ctx, pr.HeadRepo)
	if err != nil {
		return nil, err
	}
	headCommit, err := headRepo.GetBranchCommit(ctx, pr.HeadBranch)
	if err != nil {
		headRepo.Close()
		return nil, err
	}
	return &codeSuggestionLoader{pr: pr, headRepo: headRepo, headCommit: headCommit, cache: cache.NewEphemeralCache()}, nil
}

func (loader *codeSuggestionLoader) readHeadFile(ctx context.Context, path string) ([]byte, error) {
	return cache.GetWithEphemeralCache(ctx, loader.cache, "headFile", path, func(ctx context.Context, path string) ([]byte, error) {
		entry, err := loader.headCommit.GetTreeEntryByPath(ctx, loader.headRepo, path)
		switch {
		case errors.Is(err, util.ErrNotExist):
			return nil, rejectCodeSuggestion("outdated")
		case err != nil:
			return nil, err
		case !entry.IsRegular() && !entry.IsExecutable(), entry.GetSize(ctx, loader.headRepo) > setting.UI.MaxDisplayFileSize:
			return nil, rejectCodeSuggestion("unsupported_file")
		}
		content, err := entry.Blob(loader.headRepo).GetBlobBytes(ctx, setting.UI.MaxDisplayFileSize+1)
		if err == nil && !utf8.Valid(content) {
			err = rejectCodeSuggestion("unsupported_file")
		}
		return content, err
	})
}

type codeSuggestionEdit struct {
	start, end  int
	replacement []byte
}

func (loader *codeSuggestionLoader) validate(ctx context.Context, comment *issues_model.Comment, suggestions []string) (codeSuggestionEdit, *issues_model.Comment, error) {
	switch {
	case loader.pr.Issue.IsClosed:
		return codeSuggestionEdit{}, nil, rejectCodeSuggestion("closed")
	case comment.Invalidated:
		return codeSuggestionEdit{}, nil, rejectCodeSuggestion("outdated")
	case comment.Line <= 0 || comment.CodeStartLine() <= 0:
		return codeSuggestionEdit{}, nil, rejectCodeSuggestion("deleted_line")
	case len(suggestions) != 1:
		return codeSuggestionEdit{}, nil, rejectCodeSuggestion("multiple")
	}
	if err := comment.LoadReview(ctx); err != nil {
		return codeSuggestionEdit{}, nil, err
	} else if comment.Review.Type == issues_model.ReviewTypePending {
		return codeSuggestionEdit{}, nil, rejectCodeSuggestion("pending")
	}
	comments, err := cache.GetWithEphemeralCache(ctx, loader.cache, "reviewComments", comment.ReviewID, func(ctx context.Context, reviewID int64) (issues_model.CommentList, error) {
		return issues_model.FindComments(ctx, &issues_model.FindCommentsOptions{ReviewID: reviewID, Type: issues_model.CommentTypeCode})
	})
	conversation := comments.CodeConversation(comment)
	if err != nil || len(conversation) == 0 {
		return codeSuggestionEdit{}, nil, cmp.Or(err, rejectCodeSuggestion("outdated"))
	} else if conversation[0].IsResolved() {
		return codeSuggestionEdit{}, nil, rejectCodeSuggestion("resolved")
	}

	edit, err := loader.validateEdit(ctx, comment, suggestions[0])
	return edit, conversation[0], err
}

func (loader *codeSuggestionLoader) validateEdit(ctx context.Context, comment *issues_model.Comment, suggestion string) (codeSuggestionEdit, error) {
	content, err := loader.readHeadFile(ctx, comment.TreePath)
	if err != nil {
		return codeSuggestionEdit{}, err
	}
	startLine, endLine, intact, err := followCodeLines(ctx, loader.headRepo, loader.cache, comment, loader.headCommit.ID.String())
	if err != nil {
		return codeSuggestionEdit{}, err
	} else if !intact { // the comment shows the lines of its commit, others must not be replaced unseen
		return codeSuggestionEdit{}, rejectCodeSuggestion("outdated")
	}
	return validateSuggestionLines(content, startLine, endLine, suggestion)
}

// followCodeLines returns the first and last line of a code comment in another commit, or zeros if one of them changed.
// The lines are intact if those in between didn't change either.
func followCodeLines(ctx context.Context, gitRepo *git.Repository, hunkCache *cache.EphemeralCache, comment *issues_model.Comment, commitID string) (startLine, endLine int64, intact bool, _ error) {
	if comment.CodeCommitID() == commitID {
		return comment.CodeStartLine(), comment.Line, true, nil
	}
	type hunksKey struct{ oldCommitID, newCommitID, path string }
	hunks, err := cache.GetWithEphemeralCache(ctx, hunkCache, "diffHunks", hunksKey{comment.CodeCommitID(), commitID, comment.TreePath},
		func(ctx context.Context, key hunksKey) ([]git.FileDiffHunk, error) {
			return git.GetFileDiffHunks(ctx, gitRepo, key.oldCommitID, key.newCommitID, key.path)
		})
	if isErrBlameInvalidated(err) {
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

func validateSuggestionLines(head []byte, startLine, endLine int64, suggestion string) (codeSuggestionEdit, error) {
	var start, end int
	var lineNumber int64
	for line := range bytes.Lines(head) {
		lineNumber++
		if lineNumber < startLine {
			start += len(line)
		}
		end += len(line)
		if lineNumber == endLine {
			break
		}
	}
	if lineNumber != endLine {
		return codeSuggestionEdit{}, rejectCodeSuggestion("outdated")
	}

	if bom := "\ufeff"; start == 0 && bytes.HasPrefix(head, []byte(bom)) {
		start = len(bom) // belongs to the file, not to its first line
	}
	lines := head[start:end]
	replacement := []byte(suggestion)
	if len(replacement) != 0 {
		replacement = bytes.TrimSuffix(replacement, []byte("\n"))
		eolSource := head // the last line of a file can have no line ending
		if head[end-1] == '\n' {
			replacement = append(replacement, '\n')
			eolSource = lines
		}
		if bytes.Contains(eolSource, []byte("\r\n")) {
			replacement = bytes.ReplaceAll(replacement, []byte("\n"), []byte("\r\n"))
		}
	}
	if bytes.Equal(lines, replacement) {
		return codeSuggestionEdit{}, rejectCodeSuggestion("no_changes")
	}
	return codeSuggestionEdit{start, end, replacement}, nil
}

func spliceCodeSuggestions(content []byte, edits []codeSuggestionEdit) ([]byte, error) {
	slices.SortFunc(edits, func(first, second codeSuggestionEdit) int {
		return cmp.Compare(first.start, second.start)
	})
	var result []byte
	previousEnd := 0
	for _, edit := range edits {
		if edit.start < previousEnd {
			return nil, rejectCodeSuggestion("overlap")
		}
		result = append(result, content[previousEnd:edit.start]...)
		result = append(result, edit.replacement...)
		previousEnd = edit.end
	}
	return append(result, content[previousEnd:]...), nil
}

func LoadCodeSuggestionStates(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, comments []*issues_model.Comment) {
	if doer == nil {
		return
	}

	var loader *codeSuggestionLoader
	for _, comment := range comments {
		if comment.CodeCommitID() == "" {
			continue
		}
		suggestions := markdown.ParseCodeSuggestions(ctx, comment.Content)
		if len(suggestions) == 0 {
			continue
		}
		if issue.IsClosed {
			comment.CodeSuggestion = &issues_model.CodeSuggestionState{Reason: codeSuggestionReasonPrefix + "closed"}
			continue
		}
		if loader == nil {
			if err := issue.LoadPullRequest(ctx); err != nil {
				log.Error("LoadCodeSuggestionStates: load pull request for issue %d: %v", issue.ID, err)
				return
			}
			var err error
			loader, err = openCodeSuggestionLoader(ctx, doer, issue.PullRequest)
			if err != nil {
				if !errors.Is(err, util.ErrPermissionDenied) {
					log.Error("LoadCodeSuggestionStates: open loader for pull request %d: %v", issue.PullRequest.ID, err)
				}
				return
			}
			defer loader.headRepo.Close()
		}
		_, _, err := loader.validate(ctx, comment, suggestions)
		if err == nil {
			err = comment.LoadPoster(ctx)
		}
		if err != nil && !errors.Is(err, util.ErrUnprocessableContent) {
			log.Error("LoadCodeSuggestionStates: validate comment %d: %v", comment.ID, err)
			continue
		}
		comment.CodeSuggestion = &issues_model.CodeSuggestionState{}
		if err != nil {
			comment.CodeSuggestion.Reason = err.Error()
		}
	}
}

func PrepareCodeSuggestionChanges(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest, versions []CodeSuggestionVersion, expectedHead string) (*CodeSuggestionChanges, error) {
	loader, err := openCodeSuggestionLoader(ctx, doer, pr)
	if err != nil {
		return nil, err
	}
	defer loader.headRepo.Close()
	if loader.headCommit.ID.String() != expectedHead {
		return nil, util.ErrorWrapTranslatable(util.ErrAlreadyExist, codeSuggestionReasonPrefix+"head_changed")
	}

	changes := &CodeSuggestionChanges{Files: make(map[string][]byte)}
	edits := make(map[string][]codeSuggestionEdit)
	for _, version := range versions {
		comment, err := issues_model.GetCommentByID(ctx, version.CommentID)
		if err != nil {
			return nil, err
		} else if comment.IssueID != pr.IssueID || comment.Type != issues_model.CommentTypeCode {
			return nil, util.ErrNotExist
		}
		if version.ContentVersion != comment.ContentVersion {
			return nil, rejectCodeSuggestion("edited")
		}
		edit, conversation, err := loader.validate(ctx, comment, markdown.ParseCodeSuggestions(ctx, comment.Content))
		if err != nil {
			return nil, err
		}
		edits[comment.TreePath] = append(edits[comment.TreePath], edit)
		changes.Comments = append(changes.Comments, comment)
		changes.Conversations = append(changes.Conversations, conversation)
	}
	if err := changes.Comments.LoadPosters(ctx); err != nil {
		return nil, err
	}
	for path, fileEdits := range edits {
		content, err := loader.readHeadFile(ctx, path)
		if err != nil {
			return nil, err
		}
		if changes.Files[path], err = spliceCodeSuggestions(content, fileEdits); err != nil {
			return nil, err
		}
	}
	return changes, nil
}
