// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
)

func RenameCranRVersionProperty(_ context.Context, x base.EngineMigration) error {
	_, err := x.Exec("UPDATE package_property SET name = ? WHERE name = ?", "cran.rversion", "cran.rvserion")
	return err
}
