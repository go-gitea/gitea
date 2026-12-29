// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Package registry settings
type packagesSettings struct {
	Storage                   *Storage `ini:"-"`
	Enabled                   bool
	LimitTotalOwnerCount      int64
	LimitTotalOwnerSize       int64 `type:"bytes"`
	MaxDecompressionRatio     int64
	LimitSizeAlpine           int64 `type:"bytes"`
	LimitSizeArch             int64 `type:"bytes"`
	LimitSizeCargo            int64 `type:"bytes"`
	LimitSizeChef             int64 `type:"bytes"`
	LimitSizeComposer         int64 `type:"bytes"`
	LimitSizeConan            int64 `type:"bytes"`
	LimitSizeConda            int64 `type:"bytes"`
	LimitSizeContainer        int64 `type:"bytes"`
	LimitSizeCran             int64 `type:"bytes"`
	LimitSizeDebian           int64 `type:"bytes"`
	LimitSizeGeneric          int64 `type:"bytes"`
	LimitSizeGo               int64 `type:"bytes"`
	LimitSizeHelm             int64 `type:"bytes"`
	LimitSizeMaven            int64 `type:"bytes"`
	LimitSizeNpm              int64 `type:"bytes"`
	LimitSizeNuGet            int64 `ini:"LIMIT_SIZE_NUGET" type:"bytes"`
	LimitSizePub              int64 `type:"bytes"`
	LimitSizePyPI             int64 `ini:"LIMIT_SIZE_PYPI" type:"bytes"`
	LimitSizeRpm              int64 `type:"bytes"`
	LimitSizeRubyGems         int64 `ini:"LIMIT_SIZE_RUBYGEMS" type:"bytes"`
	LimitSizeSwift            int64 `type:"bytes"`
	LimitSizeVagrant          int64 `type:"bytes"`
	LimitSizeTerraformState   int64 `type:"bytes"`
	LimitSizeTerraformModule  int64 `type:"bytes"`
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
