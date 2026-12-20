// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues

import (
	"context"
	"fmt"
	"strings"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// CommitComment links a Comment of type CommentTypeCommitComment to a repository commit.
// Keeping this mapping in a dedicated table avoids adding repo_id/commit_sha indexes to the
// main comment table on instances that do not use commit comments.
type CommitComment struct {
	ID        int64  `xorm:"pk autoincr"`
	CommentID int64  `xorm:"UNIQUE NOT NULL"`
	RepoID    int64  `xorm:"INDEX(repo_commit) NOT NULL"`
	CommitSHA string `xorm:"VARCHAR(64) INDEX(repo_commit) NOT NULL"`
}

func init() {
	db.RegisterModel(new(CommitComment))
}

// CreateCommitCommentOpts describes options for creating an inline or general commit comment.
type CreateCommitCommentOpts struct {
	Doer      *user_model.User
	Repo      *repo_model.Repository
	CommitSHA string
	TreePath  string
	Line      int64 // < 0 for old/left side, > 0 for new/right side, 0 for general commit comment
	Content   string
	Patch     string
}

// CreateCommitComment creates a Comment of CommentTypeCommitComment and its CommitComment mapping in a transaction.
func CreateCommitComment(ctx context.Context, opts *CreateCommitCommentOpts) (*Comment, error) {
	if opts == nil || opts.Doer == nil || opts.Repo == nil {
		return nil, util.NewInvalidArgumentErrorf("doer and repo are required")
	}
	commitSHA := strings.TrimSpace(opts.CommitSHA)
	if commitSHA == "" {
		return nil, util.NewInvalidArgumentErrorf("commit sha is required")
	}

	comment := &Comment{
		Type:      CommentTypeCommitComment,
		PosterID:  opts.Doer.ID,
		Poster:    opts.Doer,
		IssueID:   0,
		CommitSHA: commitSHA,
		TreePath:  opts.TreePath,
		Line:      opts.Line,
		Content:   opts.Content,
		Patch:     opts.Patch,
	}

	err := db.WithTx(ctx, func(ctx context.Context) error {
		if err := db.Insert(ctx, comment); err != nil {
			return err
		}
		ref := &CommitComment{
			CommentID: comment.ID,
			RepoID:    opts.Repo.ID,
			CommitSHA: commitSHA,
		}
		return db.Insert(ctx, ref)
	})
	if err != nil {
		return nil, err
	}
	return comment, nil
}

// GetCommitCommentByCommentID returns the CommitComment mapping for a comment ID.
func GetCommitCommentByCommentID(ctx context.Context, commentID int64) (*CommitComment, error) {
	ref := new(CommitComment)
	has, err := db.GetEngine(ctx).Where("comment_id = ?", commentID).Get(ref)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, ErrCommentNotExist{ID: commentID}
	}
	return ref, nil
}

// FindCommitCommentsByCommitSHA returns all commit comments for a repository commit ordered by creation time.
func FindCommitCommentsByCommitSHA(ctx context.Context, repoID int64, commitSHA string) (CommentList, error) {
	comments := make(CommentList, 0, 10)
	err := db.GetEngine(ctx).
		Table("comment").
		Join("INNER", "commit_comment", "commit_comment.comment_id = comment.id").
		Where(builder.Eq{
			"commit_comment.repo_id":    repoID,
			"commit_comment.commit_sha": commitSHA,
			"comment.type":              CommentTypeCommitComment,
		}).
		Asc("comment.created_unix", "comment.id").
		Find(&comments)
	if err != nil {
		return nil, err
	}
	if err := comments.LoadPosters(ctx); err != nil {
		return nil, err
	}
	if err := comments.LoadAttachments(ctx); err != nil {
		return nil, err
	}
	return comments, nil
}

// FetchCommitCodeComments returns inline commit comments grouped by TreePath -> Line -> ordered comments,
// along with any general commit comments (Line == 0 and TreePath == "").
func FetchCommitCodeComments(ctx context.Context, repo *repo_model.Repository, commitSHA string) (map[string]map[int64][]*Comment, []*Comment, error) {
	comments, err := FindCommitCommentsByCommitSHA(ctx, repo.ID, commitSHA)
	if err != nil {
		return nil, nil, err
	}
	if err := comments.loadReactions(ctx, repo); err != nil {
		return nil, nil, err
	}

	inline := make(map[string]map[int64][]*Comment)
	var general []*Comment
	for _, c := range comments {
		if c.TreePath == "" && c.Line == 0 {
			general = append(general, c)
			continue
		}
		if inline[c.TreePath] == nil {
			inline[c.TreePath] = make(map[int64][]*Comment)
		}
		inline[c.TreePath][c.Line] = append(inline[c.TreePath][c.Line], c)
	}
	return inline, general, nil
}

// FindCommitCommentPosterIDs returns distinct poster IDs who have commented on the given commit.
func FindCommitCommentPosterIDs(ctx context.Context, repoID int64, commitSHA string) ([]int64, error) {
	var posterIDs []int64
	err := db.GetEngine(ctx).
		Table("comment").
		Distinct("comment.poster_id").
		Join("INNER", "commit_comment", "commit_comment.comment_id = comment.id").
		Where(builder.Eq{
			"commit_comment.repo_id":    repoID,
			"commit_comment.commit_sha": commitSHA,
			"comment.type":              CommentTypeCommitComment,
		}).
		Find(&posterIDs)
	return posterIDs, err
}

// CountCommitCommentsBySHAs returns a map of commit SHA -> comment count for the given repository.
func CountCommitCommentsBySHAs(ctx context.Context, repoID int64, commitSHAs []string) (map[string]int64, error) {
	res := make(map[string]int64, len(commitSHAs))
	if len(commitSHAs) == 0 {
		return res, nil
	}
	uniqueSHAs := container.SetOf(commitSHAs...).Values()
	type shaCount struct {
		CommitSHA string `xorm:"commit_sha"`
		Count     int64  `xorm:"cnt"`
	}
	const chunkSize = 100
	for start := 0; start < len(uniqueSHAs); start += chunkSize {
		end := min(start+chunkSize, len(uniqueSHAs))
		var rows []shaCount
		err := db.GetEngine(ctx).
			Table("commit_comment").
			Select("commit_sha, COUNT(*) AS cnt").
			Where(builder.Eq{"repo_id": repoID}.And(builder.In("commit_sha", uniqueSHAs[start:end]))).
			GroupBy("commit_sha").
			Find(&rows)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			res[r.CommitSHA] = r.Count
		}
	}
	return res, nil
}

// DeleteCommitComment deletes a commit comment, its junction entry, attachments, reactions, and content history.
func DeleteCommitComment(ctx context.Context, repoID, commentID int64) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		e := db.GetEngine(ctx)
		deleted, err := e.Where(builder.Eq{"repo_id": repoID, "comment_id": commentID}).Delete(new(CommitComment))
		if err != nil {
			return err
		}
		if deleted == 0 {
			return ErrCommentNotExist{ID: commentID}
		}
		if _, err := e.Where("comment_id = ?", commentID).Delete(new(Reaction)); err != nil {
			return err
		}
		if _, err := e.Where("comment_id = ?", commentID).Delete(new(ContentHistory)); err != nil {
			return err
		}
		if _, err := repo_model.DeleteAttachmentsByComment(ctx, commentID, true); err != nil {
			return err
		}
		if _, err := e.ID(commentID).Delete(new(Comment)); err != nil {
			return err
		}
		return nil
	})
}

// DeleteCommitCommentsByRepoID deletes all commit comments belonging to a repository (called on repo deletion).
func DeleteCommitCommentsByRepoID(ctx context.Context, repoID int64) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		var commentIDs []int64
		if err := db.GetEngine(ctx).Table("commit_comment").Cols("comment_id").Where("repo_id = ?", repoID).Find(&commentIDs); err != nil {
			return err
		}
		if len(commentIDs) == 0 {
			return nil
		}
		e := db.GetEngine(ctx)
		const chunkSize = 100
		for start := 0; start < len(commentIDs); start += chunkSize {
			end := min(start+chunkSize, len(commentIDs))
			chunk := commentIDs[start:end]
			for _, cid := range chunk {
				if _, err := repo_model.DeleteAttachmentsByComment(ctx, cid, true); err != nil {
					return err
				}
			}
			if _, err := e.In("comment_id", chunk).Delete(new(Reaction)); err != nil {
				return err
			}
			if _, err := e.In("comment_id", chunk).Delete(new(ContentHistory)); err != nil {
				return err
			}
			if _, err := e.In("id", chunk).Delete(new(Comment)); err != nil {
				return err
			}
		}
		if _, err := e.Where("repo_id = ?", repoID).Delete(new(CommitComment)); err != nil {
			return err
		}
		return nil
	})
}

// CommitCommentHashTag returns the HTML anchor ID for a commit comment.
func CommitCommentHashTag(id int64) string {
	return fmt.Sprintf("commitcomment-%d", id)
}
