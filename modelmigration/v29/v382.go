// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"

	"xorm.io/xorm"
)

// AddStorageEncodingToActionArtifact adds the storage_encoding column to action_artifact.
func AddStorageEncodingToActionArtifact(_ctx context.Context, x base.EngineMigration) error {
	type ActionArtifact struct {
		StorageEncoding string `xorm:"storage_encoding VARCHAR(32) NOT NULL DEFAULT ''"`
	}
	_, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(ActionArtifact))
	return err
}
