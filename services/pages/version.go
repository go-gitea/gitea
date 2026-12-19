// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	"gitea.dev/modules/log"
	pages_content "gitea.dev/modules/pages"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// VersionMetadataUpdate contains mutable metadata for a retained version.
type VersionMetadataUpdate struct {
	Comment     *string
	KeepForever *bool
}

// UpdateVersionMetadata changes metadata without publishing the version.
func UpdateVersionMetadata(ctx context.Context, repoID, versionID int64, update VersionMetadataUpdate) (*pages_model.Version, error) {
	if repoID <= 0 || versionID <= 0 || update.Comment == nil && update.KeepForever == nil {
		return nil, util.NewInvalidArgumentErrorf("invalid Pages version metadata update")
	}
	if update.Comment != nil {
		if strings.ContainsAny(*update.Comment, "\r\n") {
			return nil, util.NewInvalidArgumentErrorf("Pages version comment must be one line")
		}
		comment := strings.TrimSpace(*update.Comment)
		if utf8.RuneCountInString(comment) > pages_model.MaxVersionCommentLength {
			return nil, util.NewInvalidArgumentErrorf("Pages version comment is too long")
		}
		update.Comment = &comment
	}
	release, err := lockSiteState(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("UpdateVersionMetadata: lock site: %w", err)
	}
	defer release()
	return db.WithTx2(ctx, func(ctx context.Context) (*pages_model.Version, error) {
		if err := checkRepositoryWritable(ctx, repoID); err != nil {
			return nil, err
		}
		version, err := pages_model.GetVersionByRepoAndID(ctx, repoID, versionID)
		if err != nil {
			return nil, err
		}
		if update.Comment != nil {
			version.Comment = *update.Comment
		}
		if update.KeepForever != nil {
			version.KeepForever = *update.KeepForever
		}
		if err := pages_model.UpdateVersionMetadata(ctx, version); err != nil {
			return nil, err
		}
		return version, nil
	})
}

// RestoreVersion switches a repository to an existing retained Pages version.
func RestoreVersion(ctx context.Context, repoID, versionID int64) (*ContentCommitResult, error) {
	if repoID <= 0 || versionID <= 0 {
		return nil, util.ErrNotExist
	}
	release, err := lockSiteState(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("RestoreVersion: lock site: %w", err)
	}
	defer release()
	version, err := pages_model.GetVersionByRepoAndID(ctx, repoID, versionID)
	if err != nil {
		return nil, fmt.Errorf("RestoreVersion: version: %w", err)
	}
	store := pages_content.NewContentStore()
	if _, err := store.Stat(repoID, version.TarGzSHA256); err != nil {
		return nil, fmt.Errorf("RestoreVersion: content: %w", err)
	}
	var site *pages_model.Site
	err = withStateChange(ctx, func(ctx context.Context, updated int64) error {
		if err := checkRepositoryWritable(ctx, repoID); err != nil {
			return err
		}
		current, has, err := pages_model.GetSiteByRepoID(ctx, repoID)
		if err != nil {
			return err
		}
		if !has || current.Deleted {
			return util.ErrNotExist
		}
		site = current
		if site.CurrentVersionID == version.ID {
			return nil
		}
		site.CurrentVersionID = version.ID
		site.PagesUpdatedUnixNano = updated
		return pages_model.UpdateSite(ctx, site)
	})
	if err != nil {
		return nil, fmt.Errorf("RestoreVersion: %w", err)
	}
	return &ContentCommitResult{Version: version, PagesUpdatedUnixNano: site.PagesUpdatedUnixNano}, nil
}

// DeleteVersion removes one retained version and its unreferenced archive.
func DeleteVersion(ctx context.Context, repoID, versionID int64) error {
	if repoID <= 0 || versionID <= 0 {
		return util.ErrNotExist
	}
	release, err := lockSiteState(ctx, repoID)
	if err != nil {
		return fmt.Errorf("DeleteVersion: lock site: %w", err)
	}
	defer release()
	var digests []string
	err = withStateChange(ctx, func(ctx context.Context, updated int64) error {
		if err := checkRepositoryWritable(ctx, repoID); err != nil {
			return err
		}
		site, has, err := pages_model.GetSiteByRepoID(ctx, repoID)
		if err != nil {
			return err
		}
		if !has || site.Deleted {
			return util.ErrNotExist
		}
		digests, err = pages_model.DeleteVersionsByRepoID(ctx, repoID, builder.Eq{"id": versionID})
		if err != nil {
			return err
		}
		if len(digests) == 0 {
			return util.ErrNotExist
		}
		if site.CurrentVersionID == versionID {
			site.CurrentVersionID = 0
			site.Enabled = false
			site.PagesUpdatedUnixNano = updated
			return pages_model.UpdateSite(ctx, site)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("DeleteVersion: %w", err)
	}
	if err := pages_content.NewContentStore().Delete(repoID, digests[0]); err != nil {
		log.Warn("Unable to remove deleted Pages object for repo %d: %v", repoID, err)
	}
	return nil
}
