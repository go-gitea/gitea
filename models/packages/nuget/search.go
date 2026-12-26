// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package nuget

import (
	"context"
	"strings"

	"gitea.dev/models/db"
	packages_model "gitea.dev/models/packages"
	"gitea.dev/modules/container"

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

// LatestVersionIDs holds the version IDs of the latest stable version and the latest version including prereleases
type LatestVersionIDs struct {
	Stable, Absolute int64
}

// GetLatestVersionIDs returns the latest version IDs by package ID for all packages the given versions belong to
func GetLatestVersionIDs(ctx context.Context, pvs []*packages_model.PackageVersion) (map[int64]LatestVersionIDs, error) {
	packageIDs := container.FilterSlice(pvs, func(pv *packages_model.PackageVersion) (int64, bool) {
		return pv.PackageID, true
	})
	var candidates []*packages_model.PackageVersion
	if err := db.GetEngine(ctx).
		Cols("id", "package_id", "lower_version").
		In("package_id", packageIDs). // NuGet has no internal versions, filtering on them would make SQLite ignore this index
		Find(&candidates); err != nil {
		return nil, err
	}

	latest := make(map[int64]LatestVersionIDs, len(packageIDs))
	semVers := make(map[int64]*version.Version, len(candidates))
	for _, pv := range candidates {
		semVer, err := version.NewVersion(pv.LowerVersion) // NuGet ignores the case of prerelease labels
		if err != nil {
			return nil, err
		}
		semVers[pv.ID] = semVer

		ids := latest[pv.PackageID]
		if ids.Absolute == 0 || semVers[ids.Absolute].LessThan(semVer) {
			ids.Absolute = pv.ID
		}
		if semVer.Prerelease() == "" && (ids.Stable == 0 || semVers[ids.Stable].LessThan(semVer)) {
			ids.Stable = pv.ID
		}
		latest[pv.PackageID] = ids
	}
	return latest, nil
}
