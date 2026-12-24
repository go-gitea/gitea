// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
)

func DropOAuth2AuthorizationCode(_ context.Context, x base.EngineMigration) error {
	return x.DropTables("oauth2_authorization_code") // codes expire after 10 minutes, the schema sync recreates the table
}
