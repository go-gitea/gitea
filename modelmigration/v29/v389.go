// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"
	"fmt"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/json"

	"xorm.io/builder"
)

func SetLegacyWikiFileTitleFormat(ctx context.Context, x base.EngineMigration) error {
	type Repository struct {
		ID        int64
		OwnerName string
		Name      string
	}
	type RepoUnit struct {
		ID     int64
		RepoID int64
		Config string
	}

	const wikiUnitType = 5
	return base.EngineTransaction(x, func(sess base.Session) error {
		// A disabled wiki has no unit. Leave its format for the user to configure after re-enabling it.
		return base.IterateTableByColumn(ctx, x, sess, "id", builder.Eq{"type": wikiUnitType}, func(ctx context.Context, unit *RepoUnit) error {
			var repo Repository
			found, err := sess.ID(unit.RepoID).Get(&repo)
			if err != nil || !found {
				return err
			}

			wiki := gitrepo.WikiRepoByName(repo.OwnerName, repo.Name)
			exists, err := git.IsRepositoryExist(ctx, wiki)
			if err != nil {
				return fmt.Errorf("check wiki repository %d: %w", repo.ID, err)
			}
			if !exists {
				return nil
			}

			config := map[string]any{}
			if unit.Config != "" {
				if err := json.Unmarshal([]byte(unit.Config), &config); err != nil {
					return fmt.Errorf("decode wiki unit %d config: %w", unit.ID, err)
				}
			}
			if format, _ := config["FileTitleFormat"].(string); format != "" {
				return nil
			}
			if config == nil {
				config = map[string]any{}
			}
			config["FileTitleFormat"] = "v1"
			encoded, err := json.Marshal(config)
			if err != nil {
				return err
			}
			_, err = sess.ID(unit.ID).Cols("config").Update(&RepoUnit{Config: string(encoded)})
			return err
		})
	})
}
