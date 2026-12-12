// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package project

import (
	"context"

	"gitea.dev/models/db"
)

// CountColumns returns the total number of columns for a project
func CountColumns(ctx context.Context, projectID int64) (int64, error) {
	return db.GetEngine(ctx).Where("project_id=?", projectID).Count(&Column{})
}

// GetColumns returns a list of columns for a project with pagination
func GetColumns(ctx context.Context, projectID int64, opts db.ListOptions) (ColumnList, error) {
	columns := make([]*Column, 0, opts.PageSize)
	s := db.GetEngine(ctx).Where("project_id=?", projectID).OrderBy("sorting, id")
	if !opts.IsListAll() {
		db.SetSessionPagination(s, &opts)
	}
	if err := s.Find(&columns); err != nil {
		return nil, err
	}
	return columns, nil
}

// GetColumnsByProjectIDs returns all columns for the given project IDs grouped by project ID.
func GetColumnsByProjectIDs(ctx context.Context, projectIDs []int64) (map[int64]ColumnList, error) {
	result := make(map[int64]ColumnList, len(projectIDs))
	if len(projectIDs) == 0 {
		return result, nil
	}
	var columns ColumnList
	if err := db.GetEngine(ctx).In("project_id", projectIDs).OrderBy("sorting, id").Find(&columns); err != nil {
		return nil, err
	}
	for _, col := range columns {
		result[col.ProjectID] = append(result[col.ProjectID], col)
	}
	return result, nil
}

func GetColumnsByIDs(ctx context.Context, projectID int64, columnsIDs []int64) (ColumnList, error) {
	columns := make([]*Column, 0, 5)
	if len(columnsIDs) == 0 {
		return columns, nil
	}
	if err := db.GetEngine(ctx).
		Where("project_id =?", projectID).
		In("id", columnsIDs).
		OrderBy("sorting").Find(&columns); err != nil {
		return nil, err
	}
	return columns, nil
}
