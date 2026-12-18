// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
)

func DeleteActivityPubKeyPairs(_ context.Context, x base.EngineMigration) error {
	_, err := x.Exec("DELETE FROM user_setting WHERE setting_key IN (?, ?)", "activitypub.priv_pem", "activitypub.pub_pem")
	return err
}
