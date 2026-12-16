// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

// Package namespace keeps the names of an organization's groups and repositories from colliding.
package namespace

import (
	"context"
	"fmt"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// GroupNameMaxLength matches the repository name limit of the web forms
const GroupNameMaxLength = 100

type ErrNameTaken struct {
	OwnerID int64
	Name    string
}

func IsErrNameTaken(err error) bool {
	_, ok := err.(ErrNameTaken)
	return ok
}

func (err ErrNameTaken) Error() string {
	return fmt.Sprintf("name is already used by a group or repository [owner_id: %d, name: %s]", err.OwnerID, err.Name)
}

func (err ErrNameTaken) Unwrap() error {
	return util.ErrAlreadyExist
}

// ValidateGroupName checks a group name against the repository name rules
func ValidateGroupName(name string) error {
	if len(name) > GroupNameMaxLength {
		return util.NewInvalidArgumentErrorf("group name is longer than %d characters", GroupNameMaxLength)
	}
	return repo_model.IsUsableRepoName(name)
}

// CheckGroupName returns ErrNameTaken if a group named name cannot be placed under parentID.
// A group may not share its name with a sibling group or a repository in the same container,
// and a top-level group may not share it with any repository of the owner, whose "/{owner}/{repo}" alias it would shadow.
// excludeGroupID is the group itself when it is renamed or moved.
func CheckGroupName(ctx context.Context, ownerID, parentID int64, name string, excludeGroupID int64) error {
	lowerName := strings.ToLower(name)
	cond := builder.Eq{"owner_id": ownerID, "parent_id": parentID, "lower_name": lowerName}.And(builder.Neq{"id": excludeGroupID})
	if has, err := db.GetEngine(ctx).Where(cond).Exist(new(organization.Group)); err != nil {
		return err
	} else if has {
		return ErrNameTaken{OwnerID: ownerID, Name: name}
	}

	repoCond := builder.Eq{"owner_id": ownerID, "lower_name": lowerName}
	if parentID != 0 {
		repoCond["group_id"] = parentID
	}
	if has, err := db.GetEngine(ctx).Where(repoCond).Exist(new(repo_model.Repository)); err != nil {
		return err
	} else if has {
		return ErrNameTaken{OwnerID: ownerID, Name: name}
	}
	return nil
}

// CheckRepoName returns ErrNameTaken if a repository named name in groupID would collide with a group:
// a top-level group, which its alias would shadow, or a group in its own container.
// Repository names themselves stay unique per owner, which the caller checks as before.
func CheckRepoName(ctx context.Context, ownerID, groupID int64, name string) error {
	has, err := db.GetEngine(ctx).
		Where(builder.Eq{"owner_id": ownerID, "lower_name": strings.ToLower(name)}.And(builder.In("parent_id", 0, groupID))).
		Exist(new(organization.Group))
	if err != nil {
		return err
	} else if has {
		return ErrNameTaken{OwnerID: ownerID, Name: name}
	}
	return nil
}
