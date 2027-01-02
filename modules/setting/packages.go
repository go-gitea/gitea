// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Package registry settings
type packagesSettings struct {
	Storage                   *Storage `ini:"-"`
	Enabled                   bool
	LimitTotalOwnerCount      int64
	LimitTotalOwnerSize       int64
	MaxDecompressionRatio     int64
	LimitSizeAlpine           int64
	LimitSizeArch             int64
	LimitSizeCargo            int64
	LimitSizeChef             int64
	LimitSizeComposer         int64
	LimitSizeConan            int64
	LimitSizeConda            int64
	LimitSizeContainer        int64
	LimitSizeCran             int64
	LimitSizeDebian           int64
	LimitSizeGeneric          int64
	LimitSizeGo               int64
	LimitSizeHelm             int64
	LimitSizeMaven            int64
	LimitSizeNpm              int64
	LimitSizeNuGet            int64 `ini:"LIMIT_SIZE_NUGET"`
	LimitSizePub              int64
	LimitSizePyPI             int64 `ini:"LIMIT_SIZE_PYPI"`
	LimitSizeRpm              int64
	LimitSizeRubyGems         int64 `ini:"LIMIT_SIZE_RUBYGEMS"`
	LimitSizeSwift            int64
	LimitSizeVagrant          int64
	LimitSizeTerraformState   int64
	LimitSizeTerraformModule  int64
	DefaultRPMSignEnabled     bool
	RetainMavenSnapshotBuilds int
}

var Packages = defaultPackagesSettings()

func defaultPackagesSettings() packagesSettings {
	return withDefaults(packagesSettings{}, "packages")
}

func loadPackagesFrom(rootCfg ConfigProvider) (err error) {
	Packages = defaultPackagesSettings()
	mustMapSetting(rootCfg, "packages", &Packages)
	if !Packages.Enabled {
		Repository.DisabledRepoUnits = append(Repository.DisabledRepoUnits, "repo.packages")
	}
	Packages.Storage, err = getStorage(rootCfg, "packages", "", rootCfg.Section("packages"))
	return err
}
