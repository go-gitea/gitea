// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migration

import "go.yaml.in/yaml/v4"

// Assignee represents a user assigned to an issue/pr.
type Assignee struct {
	UserID   int64  `yaml:"user_id" json:"user_id"`
	UserName string `yaml:"user_name" json:"user_name"`
}

// GetExternalName ExternalUserMigrated interface
func (a *Assignee) GetExternalName() string { return a.UserName }

// GetExternalID ExternalUserMigrated interface
func (a *Assignee) GetExternalID() int64 { return a.UserID }

// UnmarshalYAML also reads the plain user names of older dumps
func (a *Assignee) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&a.UserName)
	}
	type plain Assignee
	return node.Decode((*plain)(a))
}
