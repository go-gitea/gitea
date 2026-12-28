// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v30

import (
	"context"

	"gitea.dev/modelmigration/base"

	"xorm.io/builder"
	"xorm.io/xorm/schemas"
)

const legacyJSONColumns = `
SELECT 'ALTER TABLE ' || quote_ident(table_name) || ' ALTER COLUMN ' || quote_ident(column_name) || ' TYPE TEXT'
FROM information_schema.columns
WHERE table_schema = CURRENT_SCHEMA() AND data_type = 'json'
	AND table_name IN ('external_login_user', 'pull_request', 'repo_unit', 'repository', 'review_state')`

// indexes are only dropped, the sync after the migrations creates them again
const legacyVarcharColumns = `
WITH col AS (
	SELECT c.object_id, c.column_id, c.default_object_id, c.max_length, c.is_nullable, QUOTENAME(c.name) AS name, 'ALTER TABLE ' + QUOTENAME(t.name) AS alter_table
	FROM sys.columns c INNER JOIN sys.tables t ON t.object_id = c.object_id
	WHERE c.user_type_id = TYPE_ID('varchar') AND t.schema_id = SCHEMA_ID()
), idx AS (
	SELECT DISTINCT i.object_id, i.index_id, i.is_primary_key, QUOTENAME(i.name) AS name, col.alter_table
	FROM col
	INNER JOIN sys.index_columns ic ON ic.object_id = col.object_id AND ic.column_id = col.column_id
	INNER JOIN sys.indexes i ON i.object_id = ic.object_id AND i.index_id = ic.index_id
)
SELECT statement FROM (
	SELECT 1 AS step, 'DROP INDEX ' + name + ' ON ' + QUOTENAME(OBJECT_NAME(object_id)) AS statement FROM idx WHERE is_primary_key = 0
	UNION ALL
	SELECT 2, alter_table + ' DROP CONSTRAINT ' + name FROM idx WHERE is_primary_key = 1
	UNION ALL
	SELECT 2, alter_table + ' DROP CONSTRAINT ' + QUOTENAME(d.name) FROM col INNER JOIN sys.default_constraints d ON d.object_id = col.default_object_id
	UNION ALL
	SELECT 3, alter_table + ' ALTER COLUMN ' + name
		+ ' NVARCHAR(' + CASE WHEN max_length BETWEEN 1 AND 4000 THEN CAST(max_length AS VARCHAR) ELSE 'MAX' END + ')'
		+ CASE is_nullable WHEN 1 THEN ' NULL' ELSE ' NOT NULL' END
	FROM col
	UNION ALL
	SELECT 4, alter_table + ' ADD DEFAULT ' + d.definition + ' FOR ' + col.name FROM col INNER JOIN sys.default_constraints d ON d.object_id = col.default_object_id
	UNION ALL
	SELECT 4, alter_table + ' ADD PRIMARY KEY (' + STUFF((
		SELECT ',' + QUOTENAME(COL_NAME(ic.object_id, ic.column_id)) FROM sys.index_columns ic
		WHERE ic.object_id = idx.object_id AND ic.index_id = idx.index_id ORDER BY ic.key_ordinal FOR XML PATH('')
	), 1, 1, '') + ')'
	FROM idx WHERE is_primary_key = 1
) statements ORDER BY step`

// RepairLegacyColumns gives columns created by old releases the values and types of a new install, which syncing the models never does
func RepairLegacyColumns(ctx context.Context, x base.EngineMigration) error {
	for _, column := range []struct {
		table, name string
		zero        any
	}{
		{"label", "org_id", 0},
		{"lfs_meta_object", "updated_unix", 0},
		{"review", "original_author_id", 0},
		{"user", "keep_email_private", false},
	} {
		if _, err := x.Table(column.table).Where(builder.IsNull{column.name}).Update(map[string]any{column.name: column.zero}); err != nil {
			return err
		}
	}

	switch x.Dialect().URI().DBType {
	case schemas.POSTGRES:
		if _, err := x.Exec("ALTER TABLE review ALTER COLUMN type TYPE INTEGER USING type::integer"); err != nil {
			return err
		}
		return execGenerated(x, legacyJSONColumns)
	case schemas.MYSQL, schemas.MSSQL:
		if err := base.ModifyColumn(ctx, x, "review", &schemas.Column{Name: "type", SQLType: schemas.SQLType{Name: schemas.Int}, Nullable: true, DefaultIsEmpty: true}); err != nil {
			return err
		}
		if x.Dialect().URI().DBType == schemas.MSSQL {
			return execGenerated(x, legacyVarcharColumns)
		}
	}
	return nil
}

func execGenerated(x base.EngineMigration, query string) error {
	return base.EngineTransaction(x, func(sess base.Session) error {
		var statements []string
		if err := sess.SQL(query).Find(&statements); err != nil {
			return err
		}
		for _, statement := range statements {
			if _, err := sess.Exec(statement); err != nil {
				return err
			}
		}
		return nil
	})
}
