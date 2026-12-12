// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/timeutil"

	"xorm.io/xorm"
)

type oauth2Grant struct { // the whole table, so that Sync replaces its old unique index
	ID             int64              `xorm:"pk autoincr"`
	UserID         int64              `xorm:"INDEX unique(user_application_device)"`
	ApplicationID  int64              `xorm:"INDEX unique(user_application_device)"`
	Counter        int64              `xorm:"NOT NULL DEFAULT 1"`
	Scope          string             `xorm:"TEXT"`
	Nonce          string             `xorm:"TEXT"`
	CreatedUnix    timeutil.TimeStamp `xorm:"created"`
	UpdatedUnix    timeutil.TimeStamp `xorm:"updated"`
	DeviceCodeHash string             `xorm:"unique(user_application_device) NOT NULL DEFAULT ''"`
}

type oauth2DeviceAuthorization struct {
	ID                  int64 `xorm:"pk autoincr"`
	ApplicationID       int64 `xorm:"INDEX"`
	UserID              int64 `xorm:"INDEX"`
	RequesterIP         string
	DeviceCodeHash      string `xorm:"unique"`
	UserCode            string `xorm:"unique"`
	Scope               string `xorm:"TEXT"`
	Status              string `xorm:"NOT NULL"`
	PollIntervalSeconds int64  `xorm:"NOT NULL DEFAULT 5"`
	LastPolledUnix      timeutil.TimeStamp
	ExpiresAtUnix       timeutil.TimeStamp `xorm:"INDEX"`
}

func AddOAuth2DeviceFlowSupport(_ctx context.Context, x base.EngineMigration) error {
	type oauth2Application struct {
		ID               int64 `xorm:"pk autoincr"`
		EnableDeviceFlow bool  `xorm:"NOT NULL DEFAULT FALSE"`
	}

	// a partial struct must not drop the table's other indexes and constraints
	if _, err := x.SyncWithOptions(xorm.SyncOptions{IgnoreDropIndices: true, IgnoreConstrains: true}, new(oauth2Application)); err != nil {
		return err
	}
	return x.Sync(new(oauth2Grant), new(oauth2DeviceAuthorization))
}
