// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Package registry settings
type packagesSettings struct {
	Storage *Storage `ini:"-"`
	Enabled bool

	MaxDecompressionRatio int64

	LimitTotalOwnerCount int64
	LimitTotalOwnerSize  int64 `type:"bytes"`

	LimitSizeAlpine          int64 `ini:"LIMIT_SIZE_ALPINE" type:"bytes"`
	LimitSizeArch            int64 `ini:"LIMIT_SIZE_ARCH" type:"bytes"`
	LimitSizeCargo           int64 `ini:"LIMIT_SIZE_CARGO" type:"bytes"`
	LimitSizeChef            int64 `ini:"LIMIT_SIZE_CHEF" type:"bytes"`
	LimitSizeComposer        int64 `ini:"LIMIT_SIZE_COMPOSER" type:"bytes"`
	LimitSizeConan           int64 `ini:"LIMIT_SIZE_CONAN" type:"bytes"`
	LimitSizeConda           int64 `ini:"LIMIT_SIZE_CONDA" type:"bytes"`
	LimitSizeContainer       int64 `ini:"LIMIT_SIZE_CONTAINER" type:"bytes"`
	LimitSizeCran            int64 `ini:"LIMIT_SIZE_CRAN" type:"bytes"`
	LimitSizeDebian          int64 `ini:"LIMIT_SIZE_DEBIAN" type:"bytes"`
	LimitSizeGeneric         int64 `ini:"LIMIT_SIZE_GENERIC" type:"bytes"`
	LimitSizeGo              int64 `ini:"LIMIT_SIZE_GO" type:"bytes"`
	LimitSizeHelm            int64 `ini:"LIMIT_SIZE_HELM" type:"bytes"`
	LimitSizeMaven           int64 `ini:"LIMIT_SIZE_MAVEN" type:"bytes"`
	LimitSizeNpm             int64 `ini:"LIMIT_SIZE_NPM" type:"bytes"`
	LimitSizeNuGet           int64 `ini:"LIMIT_SIZE_NUGET" type:"bytes"`
	LimitSizePub             int64 `ini:"LIMIT_SIZE_PUB" type:"bytes"`
	LimitSizePyPI            int64 `ini:"LIMIT_SIZE_PYPI" type:"bytes"`
	LimitSizeRpm             int64 `ini:"LIMIT_SIZE_RPM" type:"bytes"`
	LimitSizeRubyGems        int64 `ini:"LIMIT_SIZE_RUBYGEMS" type:"bytes"`
	LimitSizeSwift           int64 `ini:"LIMIT_SIZE_SWIFT" type:"bytes"`
	LimitSizeTerraformModule int64 `ini:"LIMIT_SIZE_TERRAFORM_MODULE" type:"bytes"`
	LimitSizeTerraformState  int64 `ini:"LIMIT_SIZE_TERRAFORM_STATE" type:"bytes"`
	LimitSizeVagrant         int64 `ini:"LIMIT_SIZE_VAGRANT" type:"bytes"`

	DefaultRPMSignEnabled     bool `ini:"DEFAULT_RPM_SIGN_ENABLED"`
	RetainMavenSnapshotBuilds int
}

var Packages = defaultPackagesSettings()

func defaultPackagesSettings() packagesSettings {
	return packagesSettings{
		Enabled:               true,
		MaxDecompressionRatio: 200,

		LimitTotalOwnerCount: -1,
		LimitTotalOwnerSize:  -1,

		LimitSizeAlpine:          -1,
		LimitSizeArch:            -1,
		LimitSizeCargo:           -1,
		LimitSizeChef:            -1,
		LimitSizeComposer:        -1,
		LimitSizeConan:           -1,
		LimitSizeConda:           -1,
		LimitSizeContainer:       -1,
		LimitSizeCran:            -1,
		LimitSizeDebian:          -1,
		LimitSizeGeneric:         -1,
		LimitSizeGo:              -1,
		LimitSizeHelm:            -1,
		LimitSizeMaven:           -1,
		LimitSizeNpm:             -1,
		LimitSizeNuGet:           -1,
		LimitSizePub:             -1,
		LimitSizePyPI:            -1,
		LimitSizeRpm:             -1,
		LimitSizeRubyGems:        -1,
		LimitSizeSwift:           -1,
		LimitSizeTerraformModule: -1,
		LimitSizeTerraformState:  -1,
		LimitSizeVagrant:         -1,

		RetainMavenSnapshotBuilds: -1,
	}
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
