// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues

import (
	"context"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

type CommitComment struct {
	CommentID int64  `xorm:"pk"`
	RepoID    int64  `xorm:"INDEX(s) NOT NULL"`
	CommitSHA string `xorm:"VARCHAR(64) INDEX(s) NOT NULL"`
}

func init() {
	db.RegisterModel(new(CommitComment))
}

func CreateCommitComment(ctx context.Context, repoID int64, commitSHA string, comment *Comment, attachmentUUIDs []string) error {
	comment.Type = CommentTypeCommitComment
	return db.WithTx(ctx, func(ctx context.Context) error {
		if err := db.Insert(ctx, comment); err != nil {
			return err
		}
		comment.CommitComment = &CommitComment{CommentID: comment.ID, RepoID: repoID, CommitSHA: commitSHA}
		if err := db.Insert(ctx, comment.CommitComment); err != nil {
			return err
		}
		return UpdateCommentAttachments(ctx, comment, attachmentUUIDs)
	})
}

func findCommitComments(ctx context.Context, repo *repo_model.Repository, commitSHA string, cond builder.Cond) (CommentList, error) {
	var comments CommentList
	if err := db.GetEngine(ctx).
		Join("INNER", "commit_comment", "commit_comment.comment_id = comment.id").
		Where(builder.Eq{"commit_comment.repo_id": repo.ID, "commit_comment.commit_sha": commitSHA}.And(cond)).
		Asc("comment.created_unix", "comment.id").
		Find(&comments); err != nil {
		return nil, err
	}
	return comments, comments.loadCodeCommentContent(ctx, repo)
}

func FetchCommitCodeComments(ctx context.Context, repo *repo_model.Repository, commitSHA string, treePaths ...string) (CodeComments, error) {
	comments, err := findCommitComments(ctx, repo, commitSHA, builder.If(len(treePaths) > 0, builder.In("comment.tree_path", treePaths)))
	if err != nil {
		return nil, err
	}
	return groupCodeComments(comments), nil
}

func FetchCommitCodeCommentsByLine(ctx context.Context, repo *repo_model.Repository, commitSHA, treePath string, line int64) (CommentList, error) {
	return findCommitComments(ctx, repo, commitSHA, builder.Eq{"comment.tree_path": treePath, "comment.line": line})
}

func GetLatestCommitComment(ctx context.Context, repoID int64, commitSHA string) (*Comment, bool, error) {
	var comment Comment
	found, err := db.GetEngine(ctx).Select("comment.id, comment.type, comment.tree_path").
		Join("INNER", "commit_comment", "commit_comment.comment_id = comment.id").
		Where(builder.Eq{"commit_comment.repo_id": repoID, "commit_comment.commit_sha": commitSHA, "comment.type": CommentTypeCommitComment}).
		Desc("comment.created_unix", "comment.id").Get(&comment)
	return &comment, found, err
}

func GetCommitCommentPosterIDs(ctx context.Context, repoID int64, commitSHA string) ([]int64, error) {
	var posterIDs []int64
	err := db.GetEngine(ctx).Table("comment").
		Join("INNER", "commit_comment", "commit_comment.comment_id = comment.id").
		Where(builder.Eq{"commit_comment.repo_id": repoID, "commit_comment.commit_sha": commitSHA}).
		Distinct("comment.poster_id").
		Find(&posterIDs)
	return posterIDs, err
}

func GetRepoCommentByID(ctx context.Context, repoID, commentID int64) (*Comment, error) {
	comment, err := GetCommentByID(ctx, commentID)
	if err != nil {
		return nil, err
	}
	commentRepoID, err := comment.getRepoID(ctx)
	if err != nil {
		return nil, err
	}
	if commentRepoID != repoID {
		return nil, ErrCommentNotExist{commentID, 0}
	}
	return comment, nil
}

func (c *Comment) getRepoID(ctx context.Context) (int64, error) {
	if !c.IsCommitComment() {
		if err := c.LoadIssue(ctx); err != nil {
			return 0, err
		}
		return c.Issue.RepoID, nil
	}
	if err := c.LoadCommitComment(ctx); err != nil {
		return 0, err
	}
	return c.CommitComment.RepoID, nil
}

func (c *Comment) LoadCommitComment(ctx context.Context) error {
	if c.CommitComment != nil {
		return nil
	}
	commitComment, has, err := db.GetByID[CommitComment](ctx, c.ID)
	if err != nil {
		return err
	}
	if !has {
		return ErrCommentNotExist{c.ID, 0}
	}
	c.CommitComment = commitComment
	return nil
}

func (c *Comment) UnitType() unit.Type {
	if c.IsCommitComment() {
		return unit.TypeCode
	}
	return util.Iif(c.Issue.IsPull, unit.TypePullRequests, unit.TypeIssues)
}

func CountCommitComments(ctx context.Context, repoID int64, commitSHAs []string) (map[string]int64, error) {
	type commitCommentCount struct {
		CommitSHA string
		Count     int64
	}
	counts := make(map[string]int64, len(commitSHAs))
	err := db.QueryAndProcessByChunk(commitSHAs, func(chunk []string) (rows []commitCommentCount, err error) {
		err = db.GetEngine(ctx).Table("commit_comment").Select("commit_sha, COUNT(*) AS count").
			Where(builder.Eq{"repo_id": repoID}.And(builder.In("commit_sha", chunk))).
			GroupBy("commit_sha").Find(&rows)
		return rows, err
	}, func(row commitCommentCount) error {
		counts[row.CommitSHA] = row.Count
		return nil
	})
	return counts, err
}

func DeleteCommitCommentsByRepoID(ctx context.Context, repoID int64) error {
	commentIDs := builder.Select("comment_id").From("commit_comment").Where(builder.Eq{"repo_id": repoID})
	for _, bean := range []any{&Reaction{}, &ContentHistory{}} {
		if _, err := db.GetEngine(ctx).In("comment_id", commentIDs).Delete(bean); err != nil {
			return err
		}
	}
	if _, err := db.GetEngine(ctx).In("id", commentIDs).Delete(&Comment{}); err != nil {
		return err
	}
	return db.DeleteBeans(ctx, &CommitComment{RepoID: repoID})
}

func FindCommitComments(ctx context.Context, repoID int64, commitSHA string, opts db.ListOptions) (CommentList, int64, error) {
	cond := builder.Eq{"commit_comment.repo_id": repoID, "comment.type": CommentTypeCommitComment}
	if commitSHA != "" {
		cond["commit_comment.commit_sha"] = commitSHA
	}
	var rows []struct {
		Comment         `xorm:"extends"`
		ScopedCommitSHA string
	}
	sess := db.GetEngine(ctx).Table("comment").Select("comment.*, commit_comment.commit_sha AS scoped_commit_sha").
		Join("INNER", "commit_comment", "commit_comment.comment_id = comment.id").Where(cond).Asc("comment.id")
	db.SetSessionPagination(sess, &opts)
	count, err := sess.FindAndCount(&rows)
	if err != nil {
		return nil, 0, err
	}
	comments := make(CommentList, 0, len(rows))
	for _, row := range rows {
		row.CommitComment = &CommitComment{CommentID: row.ID, RepoID: repoID, CommitSHA: row.ScopedCommitSHA}
		comments = append(comments, &row.Comment)
	}
	return comments, count, comments.LoadPosters(ctx)
}
