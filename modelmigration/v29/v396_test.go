// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddNotificationSubjectIdentity(t *testing.T) {
	type Notification struct {
		ID          int64  `xorm:"pk autoincr"`
		UserID      int64  `xorm:"INDEX NOT NULL"`
		RepoID      int64  `xorm:"INDEX NOT NULL"`
		Status      uint8  `xorm:"SMALLINT INDEX NOT NULL"`
		Source      uint8  `xorm:"SMALLINT INDEX NOT NULL"`
		IssueID     int64  `xorm:"INDEX NOT NULL"`
		CommitID    string `xorm:"INDEX"`
		CommentID   int64
		UpdatedBy   int64              `xorm:"INDEX NOT NULL"`
		CreatedUnix timeutil.TimeStamp `xorm:"created INDEX NOT NULL"`
		UpdatedUnix timeutil.TimeStamp `xorm:"updated INDEX NOT NULL"`
	}

	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(Notification))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.NoAutoTime().Insert([]*Notification{
		{UserID: 1, RepoID: 1, Status: 1, Source: 1, IssueID: 42},
		{UserID: 1, RepoID: 1, Status: 2, Source: 2, IssueID: 43},
		{UserID: 1, RepoID: 1, Status: 1, Source: 4},
		{UserID: 1, RepoID: 2, Status: 1, Source: 4},
		{UserID: 1, RepoID: 2, Status: 2, Source: 3, CommitID: "abc", UpdatedUnix: 100},
		{UserID: 1, RepoID: 2, Status: 1, Source: 3, CommitID: "abc", UpdatedUnix: 200},
		{UserID: 1, RepoID: 2, Status: 3, Source: 3, CommitID: "abc", UpdatedUnix: 150},
	})
	require.NoError(t, err)

	for range 2 { // it must be possible to run it again after an interruption
		require.NoError(t, AddNotificationSubjectIdentity(t.Context(), x))
		var rows []*notificationV396
		require.NoError(t, x.Asc("id").Find(&rows))
		assert.Equal(t, []*notificationV396{
			{ID: 1, UserID: 1, RepoID: 1, Status: 1, Source: 1, SubjectID: 42},
			{ID: 2, UserID: 1, RepoID: 1, Status: 2, Source: 2, SubjectID: 43},
			{ID: 3, UserID: 1, RepoID: 1, Status: 1, Source: 4},
			{ID: 4, UserID: 1, RepoID: 2, Status: 1, Source: 4},
			{ID: 6, UserID: 1, RepoID: 2, Status: 3, Source: 3, SubjectRef: "abc", UpdatedUnix: 200},
		}, rows)
	}
	_, err = x.Insert(&notificationV396{UserID: 1, RepoID: 1, Status: 1, Source: 1, SubjectID: 42})
	assert.Error(t, err, "the unique index must exist")
}
