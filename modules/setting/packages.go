// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Package registry settings
type packagesSettings struct {
	Storage *Storage `ini:"-"`

	// Enable/Disable package registry capabilities
	Enabled bool

	// Maximum count of package versions a single owner can have (`-1` means no limits)
	LimitTotalOwnerCount int64

	// Maximum size of packages a single owner can use (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitTotalOwnerSize int64 `type:"bytes"`

	// Maximum inflation ratio while reading an upload's metadata from an archive (`-1` means no limits)
	MaxDecompressionRatio int64

	// Maximum size of an Alpine upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeAlpine int64 `type:"bytes"`

	// Maximum size of an Arch upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeArch int64 `type:"bytes"`

	// Maximum size of a Cargo upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeCargo int64 `type:"bytes"`

	// Maximum size of a Chef upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeChef int64 `type:"bytes"`

	// Maximum size of a Composer upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeComposer int64 `type:"bytes"`

	// Maximum size of a Conan upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeConan int64 `type:"bytes"`

	// Maximum size of a Conda upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeConda int64 `type:"bytes"`

	// Maximum size of a Container upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeContainer int64 `type:"bytes"`

	// Maximum size of a CRAN upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeCran int64 `type:"bytes"`

	// Maximum size of a Debian upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeDebian int64 `type:"bytes"`

	// Maximum size of a Generic upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeGeneric int64 `type:"bytes"`

	// Maximum size of a Go upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeGo int64 `type:"bytes"`

	// Maximum size of a Helm upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeHelm int64 `type:"bytes"`

	// Maximum size of a Maven upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeMaven int64 `type:"bytes"`

	// Maximum size of a npm upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeNpm int64 `type:"bytes"`

	// Maximum size of a NuGet upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeNuGet int64 `ini:"LIMIT_SIZE_NUGET" type:"bytes"`

	// Maximum size of a Pub upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizePub int64 `type:"bytes"`

	// Maximum size of a PyPI upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizePyPI int64 `ini:"LIMIT_SIZE_PYPI" type:"bytes"`

	// Maximum size of a RPM upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeRpm int64 `type:"bytes"`

	// Maximum size of a RubyGems upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeRubyGems int64 `ini:"LIMIT_SIZE_RUBYGEMS" type:"bytes"`

	// Maximum size of a Swift upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeSwift int64 `type:"bytes"`

	// Maximum size of a Vagrant upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeVagrant int64 `type:"bytes"`

	// Maximum size of a Terraform state upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeTerraformState int64 `type:"bytes"`

	// Maximum size of a Terraform module archive upload (`-1` means no limits, format `1000`, `1 MB`, `1 GiB`)
	LimitSizeTerraformModule int64 `type:"bytes"`

	// Enable RPM re-signing by default. (It will overwrite the old signature ,using v4 format, not compatible with CentOS 6 or older)
	DefaultRPMSignEnabled bool

	// Number of most recent builds to keep per Maven snapshot version (`-1` keeps all)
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
