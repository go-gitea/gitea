// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"context"
	"fmt"

	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	"gitea.dev/modules/log"
	pages_content "gitea.dev/modules/pages"

	"xorm.io/builder"
)

// CleanupVersions applies each repository's automatic Pages retention setting.
func CleanupVersions(ctx context.Context) error {
	return db.Iterate[pages_model.Site](ctx, builder.Eq{"deleted": false}, func(ctx context.Context, site *pages_model.Site) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := cleanupRepositoryVersions(ctx, site.RepoID); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			log.Error("Unable to clean Pages versions for repo %d: %v", site.RepoID, err)
		}
		return nil
	})
}

func cleanupRepositoryVersions(ctx context.Context, repoID int64) error {
	release, err := lockSiteState(ctx, repoID)
	if err != nil {
		return fmt.Errorf("cleanupRepositoryVersions: lock site: %w", err)
	}
	defer release()

	digests, err := db.WithTx2(ctx, func(ctx context.Context) ([]string, error) {
		site, has, err := pages_model.GetSiteByRepoID(ctx, repoID)
		if err != nil || !has || site.Deleted {
			return nil, err
		}
		if !pages_model.IsValidVersionRetentionCount(site.VersionRetentionCount) {
			return nil, fmt.Errorf("cleanupRepositoryVersions: invalid version retention count %d", site.VersionRetentionCount)
		}
		// Current and pinned versions count towards the newest N when they fall inside it.
		var cutoff int64
		has, err = db.GetEngine(ctx).Table(new(pages_model.Version)).Where("repo_id = ?", repoID).
			Cols("id").Desc("id").Limit(1, site.VersionRetentionCount).Get(&cutoff)
		if err != nil || !has {
			return nil, err
		}
		return pages_model.DeleteVersionsByRepoID(ctx, repoID, builder.Lte{"id": cutoff}.
			And(builder.Neq{"id": site.CurrentVersionID}, builder.Eq{"keep_forever": false}))
	})
	if err != nil {
		return fmt.Errorf("cleanupRepositoryVersions: remove records: %w", err)
	}
	store := pages_content.NewContentStore()
	for _, digest := range digests {
		if err := store.Delete(repoID, digest); err != nil {
			log.Error("Unable to remove expired Pages object %s for repo %d: %v", digest, repoID, err)
		}
	}
	return nil
}
