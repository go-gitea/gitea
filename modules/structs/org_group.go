// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package structs

// GroupVisibility is the visibility of an organization group
//   - "public": visible like the organization
//   - "private": visible only to those with access to it, its subgroups and repositories must be private too
//
// swagger:enum GroupVisibility
type GroupVisibility string

const (
	GroupVisibilityPublic  GroupVisibility = "public"
	GroupVisibilityPrivate GroupVisibility = "private"
)

// OrgGroup represents a group of repositories and subgroups in an organization
type OrgGroup struct {
	ID int64 `json:"id"`
	// the parent group, 0 at the organization's top level
	ParentID int64  `json:"parent_id"`
	Name     string `json:"name"`
	// the group names from the top level down, joined by "/"
	FullPath    string          `json:"full_path"`
	Description string          `json:"description"`
	Visibility  GroupVisibility `json:"visibility"`
	HTMLURL     string          `json:"html_url"`
}

// CreateOrgGroupOption options for creating a group
type CreateOrgGroupOption struct {
	// required: true
	Name string `json:"name" binding:"Required;MaxSize(100)"`
	// the parent group, 0 or omitted for the organization's top level
	ParentID    int64           `json:"parent_id"`
	Description string          `json:"description" binding:"MaxSize(255)"`
	Visibility  GroupVisibility `json:"visibility" binding:"In(,public,private)"`
}

// EditOrgGroupOption options for editing a group
type EditOrgGroupOption struct {
	Name        *string          `json:"name" binding:"MaxSize(100)"`
	Description *string          `json:"description" binding:"MaxSize(255)"`
	Visibility  *GroupVisibility `json:"visibility" binding:"In(,public,private)"`
	// moves the group under another parent group, 0 for the organization's top level
	ParentID *int64 `json:"parent_id"`
}
