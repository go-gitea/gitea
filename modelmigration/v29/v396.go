// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"
	"fmt"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"

	"xorm.io/xorm"
)

func AddUniqueAccessTokenNameIndex(_ctx context.Context, x base.EngineMigration) error {
	type AccessToken struct {
		ID   int64  `xorm:"pk autoincr"`
		UID  int64  `xorm:"INDEX UNIQUE(s)"`
		Name string `xorm:"UNIQUE(s)"`
	}

	var tokens []AccessToken
	if err := x.Where("id NOT IN (SELECT MIN(id) FROM access_token GROUP BY uid, name)").Asc("id").Find(&tokens); err != nil {
		return err
	}
	for _, token := range tokens {
		for suffix := token.ID; ; suffix++ {
			ending := fmt.Sprintf("-%d", suffix)
			name := util.TruncateStringBytes(token.Name, 255-len(ending)) + ending
			exists, err := x.Where("uid = ? AND name = ?", token.UID, name).Exist(new(AccessToken))
			if err != nil {
				return err
			}
			if !exists {
				if _, err := x.ID(token.ID).Cols("name").Update(&AccessToken{Name: name}); err != nil {
					return err
				}
				log.Warn("renamed duplicate access token id=%d for user id=%d from %q to %q", token.ID, token.UID, token.Name, name)
				break
			}
		}
	}

	_, err := x.SyncWithOptions(xorm.SyncOptions{IgnoreDropIndices: true}, new(AccessToken))
	return err
}
