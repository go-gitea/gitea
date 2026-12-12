// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cran

import (
	"context"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/models/packages"
	cran_module "gitea.dev/modules/packages/cran"

	"xorm.io/builder"
)

type SearchOptions struct {
	OwnerID  int64
	FileType string
	Platform string
	RVersion string
	Filename string
}

func (opts *SearchOptions) toConds() builder.Cond {
	var cond builder.Cond = builder.Eq{
		"package.type":                packages.TypeCran,
		"package.owner_id":            opts.OwnerID,
		"package_version.is_internal": false,
	}

	if opts.Filename != "" {
		cond = cond.And(builder.Eq{"package_file.lower_name": strings.ToLower(opts.Filename)})
	}

	props := map[string]string{
		cran_module.PropertyType: opts.FileType,
	}
	if opts.Platform != "" {
		props[cran_module.PropertyPlatform] = opts.Platform
		props[cran_module.PropertyRVersion] = opts.RVersion
	}
	cond = cond.And(packages.BuildPropertyMapFilterCond(packages.PropertyTypeFile, "package_file.id", props))

	return cond
}

func SearchLatestVersions(ctx context.Context, opts *SearchOptions) (latest []*packages.PackageVersion, err error) {
	var allPkgVers []*packages.PackageVersion
	err = db.GetEngine(ctx).
		Table("package_version").
		Select("package_version.*").
		Join("INNER", "package", "package.id = package_version.package_id").
		Join("INNER", "package_file", "package_file.version_id = package_version.id").
		Where(opts.toConds()).
		Asc("package.name", "package.id").
		Find(&allPkgVers)
	if err != nil {
		return nil, err
	}

	// SQL can't order R version strings, so pick the highest version per package here
	for _, pv := range allPkgVers {
		curIdx := len(latest) - 1
		if curIdx == -1 || latest[curIdx].PackageID != pv.PackageID {
			latest = append(latest, pv) // start a new package version
		} else if cran_module.CompareVersions(pv.Version, latest[curIdx].Version) > 0 {
			latest[curIdx] = pv // replace with a higher version
		}
	}
	return latest, nil
}

func SearchFile(ctx context.Context, opts *SearchOptions) (*packages.PackageFile, error) {
	sess := db.GetEngine(ctx).
		Table("package_version").
		Select("package_file.*").
		Join("INNER", "package", "package.id = package_version.package_id").
		Join("INNER", "package_file", "package_file.version_id = package_version.id").
		Where(opts.toConds())

	pf := &packages.PackageFile{}
	if has, err := sess.Get(pf); err != nil {
		return nil, err
	} else if !has {
		return nil, packages.ErrPackageFileNotExist
	}
	return pf, nil
}
