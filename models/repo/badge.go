// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"

	badge_model "gitea.dev/models/badge"
	"gitea.dev/models/db"
	"gitea.dev/modules/util"

	"xorm.io/xorm/schemas"
)

// RepoBadge links a reusable badge definition to a repository.
type RepoBadge struct { //nolint:revive // export stutter
	ID      int64 `xorm:"pk autoincr"`
	BadgeID int64
	RepoID  int64
}

// TableIndices implements xorm's TableIndices interface
func (n *RepoBadge) TableIndices() []*schemas.Index {
	index := schemas.NewIndex("unique_repo_badge", schemas.UniqueType)
	index.AddColumn("repo_id", "badge_id")
	return []*schemas.Index{index}
}

func init() {
	db.RegisterModel(new(RepoBadge))
}

// GetRepoBadges returns the repo's badges.
func GetRepoBadges(ctx context.Context, repo *Repository) ([]*badge_model.Badge, error) {
	badges := make([]*badge_model.Badge, 0, 8)
	err := db.GetEngine(ctx).
		Select("`badge`.*").
		Join("INNER", "repo_badge", "`repo_badge`.badge_id=badge.id").
		Where("repo_badge.repo_id=?", repo.ID).
		Find(&badges)
	return badges, err
}

// AddRepoBadge adds a badge to a repository.
func AddRepoBadge(ctx context.Context, repo *Repository, b *badge_model.Badge) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		has, err := db.GetEngine(ctx).Where("slug=?", b.Slug).Get(b)
		if err != nil {
			return err
		} else if !has {
			return util.NewNotExistErrorf("badge does not exist [slug: %s]", b.Slug)
		}

		repoBadge := &RepoBadge{BadgeID: b.ID, RepoID: repo.ID}
		if err := db.Insert(ctx, repoBadge); err != nil {
			if exists, existErr := db.GetEngine(ctx).Exist(repoBadge); existErr == nil && exists {
				return util.NewAlreadyExistErrorf("repo badge already exists [repo_id: %d, badge_id: %d]", repo.ID, b.ID)
			}
			return err
		}
		return nil
	})
}

// RemoveRepoBadge removes a badge from a repository.
func RemoveRepoBadge(ctx context.Context, repo *Repository, b *badge_model.Badge) error {
	has, err := db.GetEngine(ctx).Where("slug=?", b.Slug).Get(b)
	if err != nil {
		return err
	}
	if !has {
		return nil
	}
	_, err = db.GetEngine(ctx).Delete(&RepoBadge{BadgeID: b.ID, RepoID: repo.ID})
	return err
}

// GetBadgeReposOptions contains options for getting repos with a specific badge
type GetBadgeReposOptions struct {
	db.ListOptions
	BadgeSlug string
}

// GetBadgeRepos returns the repos that have a specific badge with pagination support.
func GetBadgeRepos(ctx context.Context, opts *GetBadgeReposOptions) ([]*Repository, int64, error) {
	sess := db.GetEngine(ctx).
		Select("`repository`.*").
		Join("INNER", "repo_badge", "`repo_badge`.repo_id=`repository`.id").
		Join("INNER", "badge", "`repo_badge`.badge_id=badge.id").
		Where("badge.slug=?", opts.BadgeSlug).
		OrderBy("`repository`.lower_name ASC, `repository`.id ASC")

	if opts.Page > 0 {
		db.SetSessionPagination(sess, opts)
	}

	repos := make([]*Repository, 0, opts.PageSize)
	count, err := sess.FindAndCount(&repos)
	return repos, count, err
}

// CountBadgeRepos returns the number of repositories with a specific badge.
func CountBadgeRepos(ctx context.Context, slug string) (int64, error) {
	return db.GetEngine(ctx).
		Join("INNER", "repo_badge", "repo_badge.repo_id = `repository`.id").
		Join("INNER", "badge", "repo_badge.badge_id = badge.id").
		Where("badge.slug = ?", slug).Count(new(Repository))
}
