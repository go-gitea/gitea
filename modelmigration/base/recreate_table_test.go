// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package base_test

import (
	"testing"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modelmigration/migrationtest"
	"gitea.dev/modules/setting"

	"github.com/stretchr/testify/require"
)

type legacyReview struct {
	ID   int64 `xorm:"pk autoincr"`
	Type string
}

func (legacyReview) TableName() string { return "review_legacy_cast" }

type currentReview struct {
	ID   int64 `xorm:"pk autoincr"`
	Type int
}

func (currentReview) TableName() string { return "review_legacy_cast" }

func TestRecreateTableCastsLegacyStringToInt(t *testing.T) {
	if !setting.Database.Type.IsPostgreSQL() {
		t.Skip("PostgreSQL-specific column cast")
	}

	x, deferable := migrationtest.PrepareTestEnv(t, 0)
	defer deferable()
	require.NoError(t, x.Sync(new(legacyReview)))
	_, err := x.Insert(&legacyReview{Type: "2"})
	require.NoError(t, err)

	sess := x.NewSession()
	require.NoError(t, sess.Begin())
	require.NoError(t, base.RecreateTable(sess, new(currentReview)))
	require.NoError(t, sess.Commit())
	require.NoError(t, sess.Close())

	var got currentReview
	has, err := x.ID(1).Get(&got)
	require.NoError(t, err)
	require.True(t, has)
	require.Equal(t, 2, got.Type)
}

type legacyTopic struct {
	ID    int64 `xorm:"pk autoincr"`
	Topic string
}

func (legacyTopic) TableName() string { return "recreate_topic_lock" }

type currentTopic struct {
	ID    int64 `xorm:"pk autoincr"`
	Topic int
}

func (currentTopic) TableName() string { return "recreate_topic_lock" }

type legacyRepoTopic struct {
	ID   int64 `xorm:"pk autoincr"`
	Repo string
}

func (legacyRepoTopic) TableName() string { return "recreate_repo_topic_lock" }

type currentRepoTopic struct {
	ID   int64 `xorm:"pk autoincr"`
	Repo int
}

func (currentRepoTopic) TableName() string { return "recreate_repo_topic_lock" }

func TestRecreateTableTwoTablesInOneTransaction(t *testing.T) {
	if !setting.Database.Type.IsPostgreSQL() {
		t.Skip("PostgreSQL-specific transaction metadata lock")
	}

	x, deferable := migrationtest.PrepareTestEnv(t, 0)
	defer deferable()
	require.NoError(t, x.Sync(new(legacyTopic), new(legacyRepoTopic)))
	_, err := x.Insert(&legacyTopic{Topic: "2"})
	require.NoError(t, err)
	_, err = x.Insert(&legacyRepoTopic{Repo: "3"})
	require.NoError(t, err)

	sess := x.NewSession()
	require.NoError(t, sess.Begin())
	_, err = sess.Exec("SET LOCAL lock_timeout = '2s'")
	require.NoError(t, err)
	require.NoError(t, base.RecreateTable(sess, new(currentTopic)))
	require.NoError(t, base.RecreateTable(sess, new(currentRepoTopic)))
	require.NoError(t, sess.Commit())
	require.NoError(t, sess.Close())

	var topic currentTopic
	has, err := x.ID(1).Get(&topic)
	require.NoError(t, err)
	require.True(t, has)
	require.Equal(t, 2, topic.Topic)

	var repoTopic currentRepoTopic
	has, err = x.ID(1).Get(&repoTopic)
	require.NoError(t, err)
	require.True(t, has)
	require.Equal(t, 3, repoTopic.Repo)
}

type legacyTextReview struct {
	ID   int64  `xorm:"pk autoincr"`
	Type string `xorm:"text"`
}

func (legacyTextReview) TableName() string { return "review_text_to_varchar" }

type currentVarcharReview struct {
	ID   int64  `xorm:"pk autoincr"`
	Type string `xorm:"varchar(3)"`
}

func (currentVarcharReview) TableName() string { return "review_text_to_varchar" }

func TestRecreateTableDoesNotTruncateToVarchar(t *testing.T) {
	if !setting.Database.Type.IsPostgreSQL() {
		t.Skip("PostgreSQL-specific column cast")
	}

	x, deferable := migrationtest.PrepareTestEnv(t, 0)
	defer deferable()
	require.NoError(t, x.Sync(new(legacyTextReview)))
	_, err := x.Insert(&legacyTextReview{Type: "abcdef"})
	require.NoError(t, err)

	sess := x.NewSession()
	require.NoError(t, sess.Begin())
	err = base.RecreateTable(sess, new(currentVarcharReview))
	require.Error(t, err)
	require.NoError(t, sess.Rollback())
	require.NoError(t, sess.Close())

	var got legacyTextReview
	has, err := x.ID(1).Get(&got)
	require.NoError(t, err)
	require.True(t, has)
	require.Equal(t, "abcdef", got.Type)
}

type legacyIntIDReview struct {
	ID   int `xorm:"pk autoincr"`
	Type string
}

func (legacyIntIDReview) TableName() string { return "review_int_id_to_bigint" }

type currentBigIntIDReview struct {
	ID   int64 `xorm:"pk autoincr"`
	Type string
}

func (currentBigIntIDReview) TableName() string { return "review_int_id_to_bigint" }

func TestRecreateTableCastsAutoIncrementIDToBigInt(t *testing.T) {
	if !setting.Database.Type.IsPostgreSQL() {
		t.Skip("PostgreSQL-specific column cast")
	}

	x, deferable := migrationtest.PrepareTestEnv(t, 0)
	defer deferable()
	require.NoError(t, x.Sync(new(legacyIntIDReview)))
	_, err := x.Insert(&legacyIntIDReview{Type: "value"})
	require.NoError(t, err)

	sess := x.NewSession()
	require.NoError(t, sess.Begin())
	require.NoError(t, base.RecreateTable(sess, new(currentBigIntIDReview)))
	require.NoError(t, sess.Commit())
	require.NoError(t, sess.Close())

	var got currentBigIntIDReview
	has, err := x.ID(1).Get(&got)
	require.NoError(t, err)
	require.True(t, has)
	require.Equal(t, "value", got.Type)
}
