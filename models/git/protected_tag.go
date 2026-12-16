// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	"gitea.dev/modules/glob"
	"gitea.dev/modules/timeutil"

	"xorm.io/builder"
)

// ProtectedTag struct
type ProtectedTag struct {
	ID                 int64 `xorm:"pk autoincr"`
	RepoID             int64
	NamePattern        string
	RegexPattern       *regexp.Regexp `xorm:"-"`
	GlobPattern        glob.Glob      `xorm:"-"`
	ProtectedTagConfig `xorm:"'config' JSON LONGTEXT"`

	CreatedUnix timeutil.TimeStamp `xorm:"created"`
	UpdatedUnix timeutil.TimeStamp `xorm:"updated"`
}

// ProtectedTagConfig stores protection settings in a single JSON column.
type ProtectedTagConfig struct {
	// AllowlistUserIDs and AllowlistTeamIDs are allowed to create matching tags
	AllowlistUserIDs   []int64 `json:"allowlist_user_ids,omitzero"`
	AllowlistTeamIDs   []int64 `json:"allowlist_team_ids,omitzero"`
	AllowCreateWriters bool    `json:"allow_create_writers,omitzero"` // everyone with write access may create

	// Delete is nil for rules saved before deleting had its own permission, they use the create permission for deleting
	Delete *ProtectedTagDeleteConfig `json:"delete,omitempty"`
}

// ProtectedTagDeleteConfig is the permission to delete matching tags.
type ProtectedTagDeleteConfig struct {
	AllowlistUserIDs []int64 `json:"allowlist_user_ids,omitzero"`
	AllowlistTeamIDs []int64 `json:"allowlist_team_ids,omitzero"`
	AllowWriters     bool    `json:"allow_writers,omitzero"` // everyone with write access may delete
}

// EffectiveDelete returns the permission used for deleting tags.
func (c *ProtectedTagConfig) EffectiveDelete() ProtectedTagDeleteConfig {
	if c.Delete == nil {
		return ProtectedTagDeleteConfig{AllowlistUserIDs: c.AllowlistUserIDs, AllowlistTeamIDs: c.AllowlistTeamIDs, AllowWriters: c.AllowCreateWriters}
	}
	return *c.Delete
}

// TagOperation is the kind of change a user wants to make to a protected tag
type TagOperation int

const (
	TagOperationCreate TagOperation = iota
	TagOperationDelete
)

func init() {
	db.RegisterModel(new(ProtectedTag))
}

// EnsureCompiledPattern ensures the glob pattern is compiled
func (pt *ProtectedTag) EnsureCompiledPattern() error {
	if pt.RegexPattern != nil || pt.GlobPattern != nil {
		return nil
	}

	var err error
	if len(pt.NamePattern) >= 2 && strings.HasPrefix(pt.NamePattern, "/") && strings.HasSuffix(pt.NamePattern, "/") {
		pt.RegexPattern, err = regexp.Compile(pt.NamePattern[1 : len(pt.NamePattern)-1])
	} else {
		pt.GlobPattern, err = glob.Compile(pt.NamePattern)
	}
	return err
}

func (pt *ProtectedTag) matchString(name string) bool {
	if pt.RegexPattern != nil {
		return pt.RegexPattern.MatchString(name)
	}
	return pt.GlobPattern.Match(name)
}

// InsertProtectedTag inserts a protected tag to database
func InsertProtectedTag(ctx context.Context, pt *ProtectedTag) error {
	_, err := db.GetEngine(ctx).Insert(pt)
	return err
}

// UpdateProtectedTag updates the protected tag
func UpdateProtectedTag(ctx context.Context, pt *ProtectedTag) error {
	_, err := db.GetEngine(ctx).ID(pt.ID).AllCols().Update(pt)
	return err
}

// DeleteProtectedTag deletes a protected tag by ID
func DeleteProtectedTag(ctx context.Context, pt *ProtectedTag) error {
	_, err := db.GetEngine(ctx).ID(pt.ID).Delete(&ProtectedTag{})
	return err
}

// IsUserAllowedModifyTag returns true if the user is allowed to perform the operation on tags matching the rule.
// canWrite tells whether the user has write access to the repository.
func IsUserAllowedModifyTag(ctx context.Context, pt *ProtectedTag, op TagOperation, userID int64, canWrite bool) (bool, error) {
	userIDs, teamIDs, writers := pt.AllowlistUserIDs, pt.AllowlistTeamIDs, pt.AllowCreateWriters
	if op == TagOperationDelete {
		del := pt.EffectiveDelete()
		userIDs, teamIDs, writers = del.AllowlistUserIDs, del.AllowlistTeamIDs, del.AllowWriters
	}

	if (writers && canWrite) || slices.Contains(userIDs, userID) {
		return true, nil
	}

	if len(teamIDs) == 0 {
		return false, nil
	}
	return organization.IsUserInTeams(ctx, userID, teamIDs)
}

// GetProtectedTags gets all protected tags of the repository
func GetProtectedTags(ctx context.Context, repoID int64) ([]*ProtectedTag, error) {
	tags := make([]*ProtectedTag, 0)
	return tags, db.GetEngine(ctx).Find(&tags, &ProtectedTag{RepoID: repoID})
}

// GetProtectedTagByID gets the protected tag with the specific id
func GetProtectedTagByID(ctx context.Context, id int64) (*ProtectedTag, error) {
	tag := new(ProtectedTag)
	has, err := db.GetEngine(ctx).ID(id).Get(tag)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, nil //nolint:nilnil // return nil to indicate that the object does not exist
	}
	return tag, nil
}

// GetProtectedTagByNamePattern gets protected tag by name_pattern
func GetProtectedTagByNamePattern(ctx context.Context, repoID int64, pattern string) (*ProtectedTag, error) {
	tag, has, err := db.Get[ProtectedTag](ctx, builder.Eq{"name_pattern": pattern, "repo_id": repoID})
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, nil //nolint:nilnil // return nil to indicate that the object does not exist
	}
	return tag, nil
}

// IsUserAllowedToCreateTag checks if a user can create the specific tag.
// It returns true if the tag name is not protected or the user is allowed to create it.
func IsUserAllowedToCreateTag(ctx context.Context, tags []*ProtectedTag, tagName string, userID int64, canWrite bool) (bool, error) {
	return isUserAllowedToControlTag(ctx, tags, tagName, TagOperationCreate, userID, canWrite)
}

// IsUserAllowedToDeleteTag checks if a user can delete the specific tag.
// It returns true if the tag name is not protected or the user is allowed to delete it.
func IsUserAllowedToDeleteTag(ctx context.Context, tags []*ProtectedTag, tagName string, userID int64, canWrite bool) (bool, error) {
	return isUserAllowedToControlTag(ctx, tags, tagName, TagOperationDelete, userID, canWrite)
}

func isUserAllowedToControlTag(ctx context.Context, tags []*ProtectedTag, tagName string, op TagOperation, userID int64, canWrite bool) (bool, error) {
	isAllowed := true
	for _, tag := range tags {
		err := tag.EnsureCompiledPattern()
		if err != nil {
			return false, err
		}

		if !tag.matchString(tagName) {
			continue
		}

		isAllowed, err = IsUserAllowedModifyTag(ctx, tag, op, userID, canWrite)
		if err != nil {
			return false, err
		}
		if isAllowed {
			break
		}
	}

	return isAllowed, nil
}
