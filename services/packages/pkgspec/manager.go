// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pkgspec

import (
	packages_model "gitea.dev/models/packages"
	conan_module "gitea.dev/modules/packages/conan"
	conda_module "gitea.dev/modules/packages/conda"
	cran_module "gitea.dev/modules/packages/cran"
	nuget_module "gitea.dev/modules/packages/nuget"
	vagrant_module "gitea.dev/modules/packages/vagrant"
	packages_service "gitea.dev/services/packages"
	"gitea.dev/services/packages/alpine"
	"gitea.dev/services/packages/arch"
	"gitea.dev/services/packages/debian"
	"gitea.dev/services/packages/rpm"
	"gitea.dev/services/packages/terraform"
)

func InitManager() error {
	mgr := packages_service.GetSpecManager()
	mgr.Add(packages_model.TypeAlpine, &alpine.Specialization{})
	mgr.Add(packages_model.TypeArch, &arch.Specialization{})
	mgr.Add(packages_model.TypeConan, &packages_service.SpecDefault{
		PublicProperties: []string{
			conan_module.PropertyRecipeUser,
			conan_module.PropertyRecipeChannel,
			conan_module.PropertyRecipeRevision,
			conan_module.PropertyPackageReference,
			conan_module.PropertyPackageRevision,
		},
	})
	mgr.Add(packages_model.TypeConda, &packages_service.SpecDefault{
		PublicProperties: []string{conda_module.PropertySubdir},
	})
	// Public properties that tell a source package from a binary one and, for a binary, the platform and R version it was built for.
	mgr.Add(packages_model.TypeCran, &packages_service.SpecDefault{
		PublicProperties: []string{cran_module.PropertyType, cran_module.PropertyPlatform, cran_module.PropertyRVersion},
	})
	mgr.Add(packages_model.TypeDebian, &debian.Specialization{})
	mgr.Add(packages_model.TypeNuGet, &packages_service.SpecDefault{
		PublicProperties: []string{nuget_module.PropertySymbolID},
	})
	mgr.Add(packages_model.TypeRpm, &rpm.Specialization{})
	mgr.Add(packages_model.TypeTerraformState, &terraform.Specialization{})
	mgr.Add(packages_model.TypeVagrant, &packages_service.SpecDefault{
		PublicProperties: []string{vagrant_module.PropertyProvider},
	})
	// TODO: add more in the future, refactor the existing code to use this approach
	return nil
}
