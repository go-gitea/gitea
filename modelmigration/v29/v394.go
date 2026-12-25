// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
)

func DropSession(_ context.Context, x base.EngineMigration) error {
	return x.DropTables("session") // the renamed session cookie already ends old sessions, the schema sync recreates the table
}
