// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"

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

// ImmutableTag reserves the tag name of an immutable release for the lifetime of its repository.
type ImmutableTag struct {
	RepoID  int64  `xorm:"pk"`
	TagName string `xorm:"pk"`
}

func init() {
	db.RegisterModel(new(ImmutableTag))
}

// LockRelease must run in the transaction writing the release, so row and claim commit together.
func LockRelease(ctx context.Context, rel *Release) error {
	if rel.IsImmutable || rel.IsDraft || !rel.Repo.IsImmutableReleasesEnabled(ctx) {
		return nil
	}
	rel.IsImmutable = true
	return db.Insert(ctx, &ImmutableTag{RepoID: rel.RepoID, TagName: rel.TagName})
}

func CheckTagMutable(ctx context.Context, repoID int64, tagName string) error {
	immutable, err := db.Exist[ImmutableTag](ctx, builder.Eq{"repo_id": repoID, "tag_name": tagName})
	if err != nil || !immutable {
		return err
	}
	return ErrImmutableTag
}

func IsImmutableReleaseTag(ctx context.Context, repoID int64, tagName string) (bool, error) {
	return db.Exist[Release](ctx, builder.Eq{"repo_id": repoID, "tag_name": tagName, "is_immutable": true, "is_tag": false})
}

func GetImmutableTagNames(ctx context.Context, repoID int64) (container.Set[string], error) {
	var names []string
	if err := db.GetEngine(ctx).Table("immutable_tag").Where("repo_id = ?", repoID).Cols("tag_name").Find(&names); err != nil {
		return nil, err
	}
	return container.SetOf(names...), nil
}
