// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package files

import (
	"bytes"
	"context"

	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	pull_service "gitea.dev/services/pull"
)

func ApplyCodeSuggestions(ctx context.Context, doer *user_model.User, doerPerm access_model.Permission, pr *issues_model.PullRequest, changes *pull_service.CodeSuggestionChanges, headCommitID, message string) error {
	files := make([]*ChangeRepoFile, 0, len(changes.Files))
	for path, content := range changes.Files {
		files = append(files, &ChangeRepoFile{Operation: "update", TreePath: path, ContentReader: bytes.NewReader(content)})
	}
	if setting.Repository.PullRequest.AddCoCommitterTrailers {
		coAuthors := container.SetOf(doer.ID)
		for _, comment := range changes.Comments {
			if !comment.Poster.IsGhost() && coAuthors.Add(comment.Poster.ID) {
				message = git.CommitMessageAddTrailer(message, git.CoAuthoredByTrailer, comment.Poster.NewGitSig().String())
			}
		}
	}
	if _, err := ChangeRepoFiles(ctx, pr.HeadRepo, doer, &ChangeRepoFilesOptions{
		OldBranch: pr.HeadBranch, LastCommitID: headCommitID, Files: files, Message: message,
	}); err != nil {
		return err
	}

	// the commit exists from here on, failing would tell the user otherwise
	canResolve, err := issues_model.CanMarkConversation(ctx, pr.Issue, doer, doerPerm)
	if err != nil {
		log.Error("ApplyCodeSuggestions: CanMarkConversation for %-v: %v", pr, err)
	}
	if !canResolve {
		return nil
	}
	for _, conversation := range changes.Conversations {
		if err := issues_model.MarkConversation(ctx, conversation, doer, true); err != nil {
			log.Error("ApplyCodeSuggestions: MarkConversation %d: %v", conversation.ID, err)
		}
	}
	return nil
}
