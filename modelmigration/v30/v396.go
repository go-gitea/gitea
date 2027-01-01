// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v30

import (
	"context"
	"errors"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/timeutil"

	"xorm.io/xorm/schemas"
)

// FixReactionColumnConstraints brings tables upgraded through v363 in line with fresh installs.
// It uses ctx for schema inspection and returns any error reading or migrating the table on x.
func FixReactionColumnConstraints(ctx context.Context, x base.EngineMigration) error {
	_, columns, err := x.Dialect().GetColumns(x.DB(), ctx, "reaction")
	if err != nil {
		return err
	}
	commentID, author := columns["comment_id"], columns["original_author"]
	if commentID == nil || author == nil {
		return errors.New("missing comment_id or original_author in reaction table")
	}
	if !commentID.Nullable && !author.Nullable && author.Default == "''" {
		return nil
	}

	// A reaction without a comment or an imported author uses 0 and the empty string.
	if _, err = x.Exec("UPDATE reaction SET comment_id = COALESCE(comment_id, 0), original_author = COALESCE(original_author, '') WHERE comment_id IS NULL OR original_author IS NULL"); err != nil {
		return err
	}

	switch x.Dialect().URI().DBType {
	case schemas.MYSQL:
		_, err = x.Exec("ALTER TABLE reaction MODIFY COLUMN comment_id BIGINT NOT NULL, MODIFY COLUMN original_author VARCHAR(255) NOT NULL DEFAULT ''")
		return err
	case schemas.POSTGRES:
		_, err = x.Exec("ALTER TABLE reaction ALTER COLUMN comment_id SET NOT NULL, ALTER COLUMN original_author SET NOT NULL, ALTER COLUMN original_author SET DEFAULT ''")
		return err
	}

	// SQLite needs a table rebuild. On MSSQL the indexed columns also have dependent constraints.
	type Reaction struct {
		ID int64 `xorm:"pk autoincr"`

		UserID           int64  `xorm:"UNIQUE(s) NOT NULL"`
		IssueID          int64  `xorm:"UNIQUE(s) INDEX(issue_comment) NOT NULL"`
		CommentID        int64  `xorm:"UNIQUE(s) INDEX(issue_comment) INDEX NOT NULL"`
		ReleaseID        int64  `xorm:"UNIQUE(s) INDEX NOT NULL DEFAULT(0)"`
		OriginalAuthorID int64  `xorm:"UNIQUE(s) NOT NULL DEFAULT(0)"`
		OriginalAuthor   string `xorm:"UNIQUE(s) NOT NULL DEFAULT('')"`
		Type             string `xorm:"UNIQUE(s) NOT NULL"`

		CreatedUnix timeutil.TimeStamp `xorm:"INDEX created"`
	}
	return base.RecreateTables(new(Reaction))(x)
}
