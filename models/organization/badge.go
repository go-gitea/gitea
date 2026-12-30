// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package organization

import (
	"context"

	badge_model "gitea.dev/models/badge"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"

	"xorm.io/xorm/schemas"
)

// OrgBadge links a reusable badge definition to an organization.
type OrgBadge struct {
	ID      int64 `xorm:"pk autoincr"`
	BadgeID int64
	OrgID   int64
}

// TableIndices implements xorm's TableIndices interface
func (n *OrgBadge) TableIndices() []*schemas.Index {
	index := schemas.NewIndex("unique_org_badge", schemas.UniqueType)
	index.AddColumn("org_id", "badge_id")
	return []*schemas.Index{index}
}

func init() {
	db.RegisterModel(new(OrgBadge))
}

// GetOrgBadges returns the org's badges.
func GetOrgBadges(ctx context.Context, org *Organization) ([]*badge_model.Badge, error) {
	badges := make([]*badge_model.Badge, 0, 8)
	err := db.GetEngine(ctx).
		Select("`badge`.*").
		Join("INNER", "org_badge", "`org_badge`.badge_id=badge.id").
		Where("org_badge.org_id=?", org.ID).
		Find(&badges)
	return badges, err
}

// LoadBadges loads badges for a list of organization records represented as users.
func LoadBadges(ctx context.Context, users []*user_model.User) error {
	orgIDs := make([]int64, 0, len(users))
	for _, user := range users {
		orgIDs = append(orgIDs, user.ID)
	}
	badgeMap, err := badge_model.GetBadgesMap(ctx, "org_badge", "org_id", orgIDs)
	if err != nil {
		return err
	}
	for _, user := range users {
		user.Badges = badgeMap[user.ID]
	}
	return nil
}

// AddOrgBadge adds a badge to an organization.
func AddOrgBadge(ctx context.Context, org *Organization, b *badge_model.Badge) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		has, err := db.GetEngine(ctx).Where("slug=?", b.Slug).Get(b)
		if err != nil {
			return err
		} else if !has {
			return util.NewNotExistErrorf("badge does not exist [slug: %s]", b.Slug)
		}

		orgBadge := &OrgBadge{BadgeID: b.ID, OrgID: org.ID}
		if err := db.Insert(ctx, orgBadge); err != nil {
			if exists, existErr := db.GetEngine(ctx).Exist(orgBadge); existErr == nil && exists {
				return util.NewAlreadyExistErrorf("org badge already exists [org_id: %d, badge_id: %d]", org.ID, b.ID)
			}
			return err
		}
		return nil
	})
}

// RemoveOrgBadge removes a badge from an organization.
func RemoveOrgBadge(ctx context.Context, org *Organization, b *badge_model.Badge) error {
	has, err := db.GetEngine(ctx).Where("slug=?", b.Slug).Get(b)
	if err != nil {
		return err
	}
	if !has {
		return nil
	}
	_, err = db.GetEngine(ctx).Delete(&OrgBadge{BadgeID: b.ID, OrgID: org.ID})
	return err
}

// GetBadgeOrgsOptions contains options for getting orgs with a specific badge
type GetBadgeOrgsOptions struct {
	db.ListOptions
	BadgeSlug string
}

// GetBadgeOrgs returns the orgs that have a specific badge with pagination support.
func GetBadgeOrgs(ctx context.Context, opts *GetBadgeOrgsOptions) ([]*Organization, int64, error) {
	sess := db.GetEngine(ctx).
		Select("`user`.*").
		Join("INNER", "org_badge", "`org_badge`.org_id=`user`.id").
		Join("INNER", "badge", "`org_badge`.badge_id=badge.id").
		Where("badge.slug=?", opts.BadgeSlug).
		OrderBy("`user`.lower_name ASC")

	if opts.Page > 0 {
		db.SetSessionPagination(sess, opts)
	}

	orgs := make([]*Organization, 0, opts.PageSize)
	count, err := sess.FindAndCount(&orgs)
	return orgs, count, err
}

// CountBadgeOrgs returns the number of organizations with a specific badge.
func CountBadgeOrgs(ctx context.Context, slug string) (int64, error) {
	return db.GetEngine(ctx).
		Join("INNER", "org_badge", "org_badge.org_id = `user`.id").
		Join("INNER", "badge", "org_badge.badge_id = badge.id").
		Where("badge.slug = ?", slug).Count(new(Organization))
}
