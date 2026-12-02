// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/models/unit"
	"gitea.dev/modules/container"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// pull mirrors follow upstream refs, so they cannot lock tags
func (repo *Repository) IsImmutableReleasesEnabled(ctx context.Context) bool {
	return !repo.IsMirror && repo.MustGetUnit(ctx, unit.TypeReleases).ReleasesConfig().ImmutableReleases
}

var ErrImmutableTag = util.ErrorWrapTranslatable(util.ErrorWrap(util.ErrUnprocessableContent, "tag_name was used by an immutable release"), "repo.release.tag_name_immutable")

// ImmutableTag permanently claims a tag name for a repository and a path.
type ImmutableTag struct {
	ID             int64  `xorm:"pk autoincr"`
	RepoID         int64  `xorm:"INDEX(r) NOT NULL"`
	LowerOwnerName string `xorm:"UNIQUE(s) NOT NULL"`
	LowerRepoName  string `xorm:"UNIQUE(s) NOT NULL"`
	TagName        string `xorm:"UNIQUE(s) INDEX(r) NOT NULL"`
}

func init() {
	db.RegisterModel(new(ImmutableTag))
}

// LockRelease must run in the transaction writing the release, so row and claim commit together.
func LockRelease(ctx context.Context, repo *Repository, rel *Release) error {
	if rel.IsImmutable || rel.IsDraft || !repo.IsImmutableReleasesEnabled(ctx) {
		return nil
	}
	rel.IsImmutable = true
	return db.Insert(ctx, &ImmutableTag{
		RepoID:         repo.ID,
		LowerOwnerName: strings.ToLower(repo.OwnerName),
		LowerRepoName:  repo.LowerName,
		TagName:        rel.TagName,
	})
}

func immutableTagCond(repo *Repository) builder.Cond {
	return builder.Or(
		builder.Eq{"repo_id": repo.ID},
		builder.Eq{"lower_owner_name": strings.ToLower(repo.OwnerName), "lower_repo_name": repo.LowerName},
	)
}

func CheckTagMutable(ctx context.Context, repo *Repository, tagName string) error {
	names, err := GetImmutableTagNames(ctx, repo)
	if err != nil || !names.Contains(strings.ToLower(tagName)) {
		return err
	}
	return ErrImmutableTag
}

// IsImmutableReleaseTag matches case-insensitively like GetImmutableTagNames.
func IsImmutableReleaseTag(ctx context.Context, repoID int64, tagName string) (bool, error) {
	return db.Exist[Release](ctx, builder.Eq{"repo_id": repoID, "is_immutable": true, "is_tag": false}.And(db.BuildCaseInsensitiveIn("tag_name", []string{tagName})))
}

// GetImmutableTagNames returns lowercased names, since case-insensitive filesystems resolve V1 and v1 to the same ref.
func GetImmutableTagNames(ctx context.Context, repo *Repository) (container.Set[string], error) {
	var names []string
	if err := db.GetEngine(ctx).Table("immutable_tag").Where(immutableTagCond(repo)).Cols("tag_name").Find(&names); err != nil {
		return nil, err
	}
	lowerNames := make(container.Set[string], len(names))
	for _, name := range names {
		lowerNames.Add(strings.ToLower(name))
	}
	return lowerNames, nil
}

// CheckImmutableTagConflicts rejects a repository arriving at a path where another repository claimed one of its tag names, or any name for a pull mirror.
func CheckImmutableTagConflicts(ctx context.Context, repo *Repository, ownerName, repoName string) error {
	cond := builder.Eq{
		"lower_owner_name": strings.ToLower(ownerName),
		"lower_repo_name":  strings.ToLower(repoName),
	}.And(builder.Neq{"repo_id": repo.ID})
	if !repo.IsMirror {
		cond = cond.And(builder.In("LOWER(tag_name)", builder.Select("LOWER(tag_name)").From("`release`").Where(builder.Eq{"repo_id": repo.ID})))
	}
	conflict, err := db.Exist[ImmutableTag](ctx, cond)
	if err != nil || !conflict {
		return err
	}
	return ErrImmutableTag
}

// ReserveImmutableTagsAtPath copies the claims of a repository and its current path to its new path, which the old one redirects to.
func ReserveImmutableTagsAtPath(ctx context.Context, repo *Repository, ownerName, repoName string) error {
	return copyImmutableTags(ctx, immutableTagCond(repo), func(tag *ImmutableTag) {
		tag.LowerOwnerName, tag.LowerRepoName = strings.ToLower(ownerName), strings.ToLower(repoName)
	})
}

// ReserveImmutableTagsForOwner copies all claims under an owner's old name to its new name, which the old name redirects to.
func ReserveImmutableTagsForOwner(ctx context.Context, oldOwnerName, newOwnerName string) error {
	return copyImmutableTags(ctx, builder.Eq{"lower_owner_name": strings.ToLower(oldOwnerName)}, func(tag *ImmutableTag) {
		tag.LowerOwnerName = strings.ToLower(newOwnerName)
	})
}

func copyImmutableTags(ctx context.Context, cond builder.Cond, move func(*ImmutableTag)) error {
	var tags []*ImmutableTag
	if err := db.GetEngine(ctx).Where(cond).Find(&tags); err != nil {
		return err
	}
	for _, tag := range tags {
		tag.ID = 0
		move(tag)
		exists, err := db.Exist[ImmutableTag](ctx, builder.Eq{"lower_owner_name": tag.LowerOwnerName, "lower_repo_name": tag.LowerRepoName, "tag_name": tag.TagName})
		if err != nil {
			return err
		}
		if !exists {
			if err := db.Insert(ctx, tag); err != nil {
				return err
			}
		}
	}
	return nil
}
