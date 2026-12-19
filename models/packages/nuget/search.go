// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package nuget

import (
	"context"
	"strings"

	"gitea.dev/models/db"
	packages_model "gitea.dev/models/packages"

	"github.com/hashicorp/go-version"
	"xorm.io/builder"
)

// SearchVersions gets all versions of packages matching the search options
func SearchVersions(ctx context.Context, opts *packages_model.PackageSearchOptions) ([]*packages_model.PackageVersion, int64, error) {
	cond := toConds(opts)

	e := db.GetEngine(ctx)

	total, err := e.
		Where(cond).
		Count(&packages_model.Package{})
	if err != nil {
		return nil, 0, err
	}

	inner := builder.
		Dialect(db.BuilderDialect()). // builder needs the sql dialect to build the Limit() below
		Select("*").
		From("package").
		Where(cond).
		OrderBy("package.name ASC")
	if opts.Paginator != nil {
		skip, take := opts.Paginator.GetSkipTake()
		inner = inner.Limit(take, skip)
	}

	sess := e.
		Where(opts.ToConds()).
		Table("package_version").
		Join("INNER", inner, "package.id = package_version.package_id")

	pvs := make([]*packages_model.PackageVersion, 0, 10)
	return pvs, total, sess.Find(&pvs)
}

// CountPackages counts all packages matching the search options
func CountPackages(ctx context.Context, opts *packages_model.PackageSearchOptions) (int64, error) {
	return db.GetEngine(ctx).
		Where(toConds(opts)).
		Count(&packages_model.Package{})
}

func toConds(opts *packages_model.PackageSearchOptions) builder.Cond {
	var cond builder.Cond = builder.Eq{
		"package.is_internal": opts.IsInternal.Value(),
		"package.owner_id":    opts.OwnerID,
		"package.type":        packages_model.TypeNuGet,
	}
	if opts.Name.Value != "" {
		if opts.Name.ExactMatch {
			cond = cond.And(builder.Eq{"package.lower_name": strings.ToLower(opts.Name.Value)})
		} else {
			cond = cond.And(builder.Like{"package.lower_name", strings.ToLower(opts.Name.Value)})
		}
	}
	return cond
}

// LatestVersionIDs holds the IDs of the newest stable version and the newest version including prereleases of a package
type LatestVersionIDs struct {
	Stable   int64
	Absolute int64
}

// GetLatestVersionIDs returns the latest version IDs of the given packages, compared by semantic version
func GetLatestVersionIDs(ctx context.Context, packageIDs []int64) (map[int64]LatestVersionIDs, error) {
	pvs := make([]*packages_model.PackageVersion, 0, len(packageIDs))
	if err := db.GetEngine(ctx).
		Cols("id", "package_id", "version").
		Where(builder.In("package_id", packageIDs).And(builder.Eq{"is_internal": false})).
		Find(&pvs); err != nil {
		return nil, err
	}

	type latestVersions struct {
		stable, absolute *version.Version
		ids              LatestVersionIDs
	}
	latest := make(map[int64]*latestVersions, len(packageIDs))
	for _, pv := range pvs {
		v, err := version.NewVersion(pv.Version)
		if err != nil {
			return nil, err
		}
		l := latest[pv.PackageID]
		if l == nil {
			l = &latestVersions{}
			latest[pv.PackageID] = l
		}
		if l.absolute == nil || l.absolute.LessThan(v) {
			l.absolute, l.ids.Absolute = v, pv.ID
		}
		if !pv.IsPrerelease() && (l.stable == nil || l.stable.LessThan(v)) {
			l.stable, l.ids.Stable = v, pv.ID
		}
	}

	ids := make(map[int64]LatestVersionIDs, len(latest))
	for packageID, l := range latest {
		ids[packageID] = l.ids
	}
	return ids, nil
}
