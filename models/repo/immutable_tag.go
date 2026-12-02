// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/models/unit"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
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
	immutable, err := db.Exist[ImmutableTag](ctx, immutableTagCond(repo).And(builder.Eq{"tag_name": tagName}))
	if err != nil || !immutable {
		return err
	}
	return ErrImmutableTag
}

func IsImmutableReleaseTag(ctx context.Context, repoID int64, tagName string) (bool, error) {
	return db.Exist[Release](ctx, builder.Eq{"repo_id": repoID, "tag_name": tagName, "is_immutable": true, "is_tag": false})
}

func GetImmutableTagNames(ctx context.Context, repo *Repository) (container.Set[string], error) {
	var names []string
	if err := db.GetEngine(ctx).Table("immutable_tag").Where(immutableTagCond(repo)).Cols("tag_name").Find(&names); err != nil {
		return nil, err
	}
	return container.SetOf(names...), nil
}

// CheckImmutableTagPaths rejects writing refs whose paths the repository's filesystem maps onto a reserved tag.
func CheckImmutableTagPaths(ctx context.Context, repo *Repository, written ...git.RefName) error {
	names, err := GetImmutableTagNames(ctx, repo)
	if err != nil {
		return err
	}
	return CheckTagPaths(written, names.Values())
}

func CheckTagPaths(written []git.RefName, reservedTags []string) error {
	collides, err := git.HasTagPathCollision(setting.RepoRootPath, written, reservedTags)
	if err != nil || !collides {
		return err
	}
	return ErrImmutableTag
}

// CheckImmutableTagConflicts rejects a repository arriving at a path where another repository claimed one of its tag names, or any name for a pull mirror.
func CheckImmutableTagConflicts(ctx context.Context, repo *Repository, ownerName, repoName string) error {
	pathCond := builder.Eq{
		"lower_owner_name": strings.ToLower(ownerName),
		"lower_repo_name":  strings.ToLower(repoName),
	}.And(builder.Neq{"repo_id": repo.ID})
	cond := pathCond
	if !repo.IsMirror {
		cond = cond.And(builder.In("tag_name", builder.Select("tag_name").From("`release`").Where(builder.Eq{"repo_id": repo.ID})))
	}
	conflict, err := db.Exist[ImmutableTag](ctx, cond)
	if err != nil {
		return err
	} else if conflict {
		return ErrImmutableTag
	} else if repo.IsMirror {
		return nil
	}
	var claimed, tags []string
	if err := db.GetEngine(ctx).Table("immutable_tag").Where(pathCond).Cols("tag_name").Find(&claimed); err != nil || len(claimed) == 0 {
		return err
	}
	if err := db.GetEngine(ctx).Table(new(Release)).Where(builder.Eq{"repo_id": repo.ID}).Cols("tag_name").Find(&tags); err != nil {
		return err
	}
	written := make([]git.RefName, 0, len(tags))
	for _, tag := range tags {
		written = append(written, git.RefNameFromTag(tag))
	}
	return CheckTagPaths(written, claimed)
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
