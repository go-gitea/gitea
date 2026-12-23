// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"unicode/utf8"

	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/git"
	"gitea.dev/modules/lfs"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	asymkey_service "gitea.dev/services/asymkey"
)

const CodeSuggestionsBatchCommitMessage = "Apply batched suggestions from code review"

const (
	codeSuggestionReasonPrefix = "repo.diff.suggestion.not_appliable."
	maxCodeSuggestions         = 50
)

var ErrCodeSuggestionHeadChanged = util.ErrorWrapTranslatable(util.ErrAlreadyExist, codeSuggestionReasonPrefix+"head_changed")

type codeSuggestionRejection string

func (reason codeSuggestionRejection) Error() string { return string(reason) }

func (reason codeSuggestionRejection) Unwrap() error { return util.ErrUnprocessableContent }

func rejectCodeSuggestion(reason string) error {
	rejection := codeSuggestionRejection(codeSuggestionReasonPrefix + reason)
	return util.ErrorWrapTranslatable(rejection, string(rejection))
}

type CodeSuggestionVersion struct {
	CommentID      int64
	ContentVersion int
}

type CodeSuggestionFileChange struct {
	Path    string
	BlobID  string
	Content []byte
}

type CodeSuggestionChanges struct {
	Files         []CodeSuggestionFileChange
	Comments      issues_model.CommentList
	Conversations issues_model.CommentList
}

type codeSuggestionPath struct {
	commitID string
	path     string
}

type codeSuggestionBlob struct {
	id        string
	content   []byte
	rejection error
}

type codeSuggestionLoader struct {
	pr            *issues_model.PullRequest
	headRepo      *git.Repository
	headCommitID  string
	canPushToPath func(string) bool
	cache         *cache.EphemeralCache
}

func openCodeSuggestionLoader(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest) (_ *codeSuggestionLoader, errRet error) {
	if doer == nil || pr.Flow != issues_model.PullRequestFlowGithub || pr.HeadBranch == "" {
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

	headRepo, err := git.OpenRepositoryFromContext(ctx, pr.HeadRepo)
	if errors.Is(err, util.ErrNotExist) {
		return nil, util.ErrPermissionDenied
	} else if err != nil {
		return nil, err
	}
	defer func() {
		if errRet != nil {
			headRepo.Close()
		}
	}()
	headCommitID, err := headRepo.GetBranchCommitID(ctx, pr.HeadBranch)
	if errors.Is(err, util.ErrNotExist) {
		return nil, ErrCodeSuggestionHeadChanged
	} else if err != nil {
		return nil, err
	}

	if err := pr.LoadIssue(ctx); err != nil {
		return nil, err
	}
	loader := &codeSuggestionLoader{
		pr: pr, headRepo: headRepo, headCommitID: headCommitID, cache: cache.NewEphemeralCache(),
	}
	protectedBranch, err := git_model.GetFirstMatchProtectedBranchRule(ctx, pr.HeadRepoID, pr.HeadBranch)
	if err != nil {
		return nil, err
	}
	if protectedBranch != nil {
		if protectedBranch.RequireSignedCommits {
			if _, _, _, err := asymkey_service.SignCRUDAction(ctx, doer, headRepo, pr.HeadBranch); asymkey_service.IsErrWontSign(err) {
				return nil, util.ErrPermissionDenied
			} else if err != nil {
				return nil, err
			}
		}
		canPush := protectedBranch.CanUserPush(ctx, doer, permission)
		protectedPaths, unprotectedPaths := protectedBranch.GetProtectedFilePatterns(), protectedBranch.GetUnprotectedFilePatterns()
		loader.canPushToPath = func(path string) bool {
			return (canPush || protectedBranch.IsUnprotectedFile(unprotectedPaths, path)) && !protectedBranch.IsProtectedFile(protectedPaths, path)
		}
	}
	return loader, nil
}

func (loader *codeSuggestionLoader) getBlob(ctx context.Context, key codeSuggestionPath) (codeSuggestionBlob, error) {
	blob, err := cache.GetWithEphemeralCache(ctx, loader.cache, "blob", key, loader.readBlob)
	return blob, cmp.Or(err, blob.rejection)
}

func (loader *codeSuggestionLoader) readBlob(ctx context.Context, key codeSuggestionPath) (codeSuggestionBlob, error) {
	commit, err := loader.headRepo.GetCommit(ctx, key.commitID)
	var entry *git.TreeEntry
	if err == nil {
		entry, err = commit.GetTreeEntryByPath(ctx, loader.headRepo, key.path)
	}
	switch {
	case errors.Is(err, util.ErrNotExist):
		return codeSuggestionBlob{rejection: rejectCodeSuggestion("outdated")}, nil
	case err != nil:
		return codeSuggestionBlob{}, err
	case !entry.IsRegular() && !entry.IsExecutable(), entry.GetSize(ctx, loader.headRepo) > setting.UI.MaxDisplayFileSize:
		return codeSuggestionBlob{rejection: rejectCodeSuggestion("unsupported_file")}, nil
	}

	content, err := entry.Blob(loader.headRepo).GetBlobBytes(ctx, setting.UI.MaxDisplayFileSize+1)
	if err != nil {
		return codeSuggestionBlob{}, err
	}
	_, pointerErr := lfs.ReadPointerFromBuffer(content)
	if !isCodeSuggestionText(content) || pointerErr == nil {
		return codeSuggestionBlob{rejection: rejectCodeSuggestion("unsupported_file")}, nil
	}
	return codeSuggestionBlob{id: entry.ID.String(), content: content}, nil
}

func isCodeSuggestionText(content []byte) bool {
	return utf8.Valid(content) && bytes.IndexByte(content, 0) < 0
}

type codeSuggestionEdit struct {
	start, end  int
	replacement []byte
}

func (loader *codeSuggestionLoader) getReview(ctx context.Context, comment *issues_model.Comment) (*issues_model.Review, error) {
	if comment.Review != nil {
		return comment.Review, nil
	}
	return cache.GetWithEphemeralCache(ctx, loader.cache, "review", comment.ReviewID, issues_model.GetReviewByID)
}

func (loader *codeSuggestionLoader) validate(ctx context.Context, comment *issues_model.Comment, suggestions []string) (codeSuggestionEdit, *issues_model.Comment, error) {
	switch {
	case loader.pr.HasMerged || loader.pr.Issue.IsClosed:
		return codeSuggestionEdit{}, nil, rejectCodeSuggestion("closed")
	case comment.Line <= 0 || comment.CodeStartLine() <= 0:
		return codeSuggestionEdit{}, nil, rejectCodeSuggestion("deleted_line")
	case len(suggestions) != 1:
		return codeSuggestionEdit{}, nil, rejectCodeSuggestion("multiple")
	}
	review, err := loader.getReview(ctx, comment)
	if err != nil {
		return codeSuggestionEdit{}, nil, err
	} else if review.Type == issues_model.ReviewTypePending {
		return codeSuggestionEdit{}, nil, rejectCodeSuggestion("pending")
	}
	conversation, err := issues_model.FindComments(ctx, &issues_model.FindCommentsOptions{
		ReviewID: comment.ReviewID, TreePath: comment.TreePath, Line: comment.Line, Type: issues_model.CommentTypeCode,
	})
	if err != nil || len(conversation) == 0 {
		return codeSuggestionEdit{}, nil, cmp.Or(err, rejectCodeSuggestion("outdated"))
	} else if conversation[0].IsResolved() {
		return codeSuggestionEdit{}, nil, rejectCodeSuggestion("resolved")
	}

	edit, err := loader.validateEdit(ctx, comment, suggestions[0])
	return edit, conversation[0], err
}

func (loader *codeSuggestionLoader) validateEdit(ctx context.Context, comment *issues_model.Comment, suggestion string) (codeSuggestionEdit, error) {
	anchor := codeSuggestionPath{comment.CodeCommitID(), comment.TreePath}
	original, err := loader.getBlob(ctx, anchor)
	if err != nil {
		return codeSuggestionEdit{}, err
	}
	blob, err := loader.getBlob(ctx, codeSuggestionPath{loader.headCommitID, comment.TreePath})
	if err != nil {
		return codeSuggestionEdit{}, err
	}
	startLine, endLine := comment.CodeStartLine(), comment.Line
	if original.id != blob.id {
		hunks, err := cache.GetWithEphemeralCache(ctx, loader.cache, "diffHunks", anchor,
			func(ctx context.Context, key codeSuggestionPath) ([]git.FileDiffHunk, error) {
				return git.GetFileDiffHunks(ctx, loader.headRepo, key.commitID, loader.headCommitID, key.path)
			})
		if err != nil {
			return codeSuggestionEdit{}, err
		}
		shift, changed := codeSuggestionLineShift(hunks, startLine, endLine)
		if changed {
			return codeSuggestionEdit{}, rejectCodeSuggestion("outdated")
		}
		startLine, endLine = startLine+shift, endLine+shift
	}
	return validateSuggestionLines(blob.content, startLine, endLine, suggestion)
}

func codeSuggestionLineShift(hunks []git.FileDiffHunk, startLine, endLine int64) (shift int64, changed bool) {
	for _, hunk := range hunks {
		if hunk.OldStart+hunk.OldCount <= startLine {
			shift += hunk.NewCount - hunk.OldCount
		} else if hunk.OldStart <= endLine {
			return 0, true
		}
	}
	return shift, false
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
	if lineNumber != endLine || start == end {
		return codeSuggestionEdit{}, rejectCodeSuggestion("outdated")
	}

	lines := head[start:end]
	replacement := []byte(suggestion)
	if len(replacement) != 0 {
		if end == len(head) && head[end-1] != '\n' {
			replacement = bytes.TrimSuffix(replacement, []byte("\n"))
		} else if replacement[len(replacement)-1] != '\n' {
			replacement = append(replacement, '\n')
		}
		firstNewline := bytes.IndexByte(lines, '\n')
		if firstNewline > 0 && lines[firstNewline-1] == '\r' || firstNewline == -1 && bytes.HasSuffix(head[:start], []byte("\r\n")) {
			replacement = bytes.ReplaceAll(replacement, []byte("\n"), []byte("\r\n"))
		}
	}
	if !isCodeSuggestionText(replacement) {
		return codeSuggestionEdit{}, rejectCodeSuggestion("unsupported_file")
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
	if doer == nil || !issue.IsPull {
		return
	}

	var loader *codeSuggestionLoader
	for _, comment := range comments {
		if comment.Type != issues_model.CommentTypeCode || comment.IssueID != issue.ID || comment.CodeCommitID() == "" {
			continue
		}
		suggestions := markdown.ParseCodeSuggestions(comment.Content)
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
				if !errors.Is(err, util.ErrPermissionDenied) && !errors.Is(err, ErrCodeSuggestionHeadChanged) {
					log.Error("LoadCodeSuggestionStates: open loader for pull request %d: %v", issue.PullRequest.ID, err)
				}
				return
			}
			defer loader.headRepo.Close()
		}
		if loader.canPushToPath != nil && !loader.canPushToPath(comment.TreePath) {
			continue
		}
		_, _, err := loader.validate(ctx, comment, suggestions)
		var state issues_model.CodeSuggestionState
		if rejection, ok := errors.AsType[codeSuggestionRejection](err); ok {
			state.Reason = string(rejection)
		} else if err != nil {
			log.Error("LoadCodeSuggestionStates: validate comment %d: %v", comment.ID, err)
			continue
		} else if err := comment.LoadPoster(ctx); err != nil {
			log.Error("LoadCodeSuggestionStates: load poster for comment %d: %v", comment.ID, err)
			continue
		}
		comment.CodeSuggestion = &state
	}
}

func PrepareCodeSuggestionChanges(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest, versions []CodeSuggestionVersion, expectedHead string) (*CodeSuggestionChanges, error) {
	if len(versions) > maxCodeSuggestions {
		return nil, util.ErrorWrapTranslatable(util.ErrInvalidArgument, codeSuggestionReasonPrefix+"batch_limit", maxCodeSuggestions)
	}
	loader, err := openCodeSuggestionLoader(ctx, doer, pr)
	if err != nil {
		return nil, err
	}
	defer loader.headRepo.Close()
	if loader.headCommitID != expectedHead {
		return nil, ErrCodeSuggestionHeadChanged
	}

	ids := make([]int64, len(versions))
	for index, version := range versions {
		ids[index] = version.CommentID
	}
	commentsByID, err := issues_model.FindCodeCommentsByIDs(ctx, pr.IssueID, ids)
	if err != nil {
		return nil, err
	}
	changes := &CodeSuggestionChanges{Comments: make(issues_model.CommentList, 0, len(ids))}
	files := make(map[string][]codeSuggestionEdit)
	for _, version := range versions {
		comment := commentsByID[version.CommentID]
		if comment == nil {
			return nil, util.ErrNotExist
		}
		if comment.Review, err = loader.getReview(ctx, comment); err != nil {
			return nil, err
		} else if comment.Review.Type == issues_model.ReviewTypePending && comment.Review.ReviewerID != doer.ID {
			return nil, util.ErrNotExist
		}
		if loader.canPushToPath != nil && !loader.canPushToPath(comment.TreePath) {
			return nil, util.ErrPermissionDenied
		}
		if version.ContentVersion != comment.ContentVersion {
			return nil, rejectCodeSuggestion("edited")
		}
		suggestions := markdown.ParseCodeSuggestions(comment.Content)
		if len(suggestions) == 0 || comment.CodeCommitID() == "" {
			return nil, rejectCodeSuggestion("missing_suggestion")
		}
		edit, conversation, err := loader.validate(ctx, comment, suggestions)
		if err != nil {
			return nil, err
		}
		files[comment.TreePath] = append(files[comment.TreePath], edit)
		changes.Comments = append(changes.Comments, comment)
		changes.Conversations = append(changes.Conversations, conversation)
	}
	if err := changes.Comments.LoadPosters(ctx); err != nil {
		return nil, err
	}
	for _, path := range slices.Sorted(maps.Keys(files)) {
		blob, _ := loader.getBlob(ctx, codeSuggestionPath{loader.headCommitID, path})
		content, err := spliceCodeSuggestions(blob.content, files[path])
		if err != nil {
			return nil, err
		}
		changes.Files = append(changes.Files, CodeSuggestionFileChange{Path: path, BlobID: blob.id, Content: content})
	}
	return changes, nil
}
