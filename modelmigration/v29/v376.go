// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/timeutil"

	"xorm.io/xorm"
)

type oauth2DeviceFlowApplication struct {
	ID               int64 `xorm:"pk autoincr"`
	EnableDeviceFlow bool  `xorm:"NOT NULL DEFAULT FALSE"`
}

func (*oauth2DeviceFlowApplication) TableName() string {
	return "oauth2_application"
}

// oauth2DeviceFlowGrant is the whole grant table: syncing it replaces the old
// unique(user_id, application_id) index with one that also covers the device.
type oauth2DeviceFlowGrant struct {
	ID                    int64              `xorm:"pk autoincr"`
	UserID                int64              `xorm:"INDEX unique(user_application_device)"`
	ApplicationID         int64              `xorm:"INDEX unique(user_application_device)"`
	DeviceAuthorizationID int64              `xorm:"unique(user_application_device) NOT NULL DEFAULT 0"`
	Counter               int64              `xorm:"NOT NULL DEFAULT 1"`
	Scope                 string             `xorm:"TEXT"`
	Nonce                 string             `xorm:"TEXT"`
	CreatedUnix           timeutil.TimeStamp `xorm:"created"`
	UpdatedUnix           timeutil.TimeStamp `xorm:"updated"`
}

func (*oauth2DeviceFlowGrant) TableName() string {
	return "oauth2_grant"
}

type oauth2DeviceFlowAuthorization struct {
	ID                  int64 `xorm:"pk autoincr"`
	ApplicationID       int64 `xorm:"INDEX"`
	UserID              int64 `xorm:"INDEX"`
	GrantID             int64 `xorm:"INDEX"`
	RequesterIP         string
	DeviceCodeHash      string `xorm:"unique"`
	UserCode            string `xorm:"unique"`
	Scope               string `xorm:"TEXT"`
	Status              string `xorm:"NOT NULL"`
	PollIntervalSeconds int64  `xorm:"NOT NULL DEFAULT 5"`
	LastPolledUnix      timeutil.TimeStamp
	ExpiresAtUnix       timeutil.TimeStamp `xorm:"INDEX"`
	CreatedUnix         timeutil.TimeStamp `xorm:"created"`
	UpdatedUnix         timeutil.TimeStamp `xorm:"updated"`
}

func (*oauth2DeviceFlowAuthorization) TableName() string {
	return "oauth2_device_authorization"
}

// AddOAuth2DeviceFlowSupport adds the device authorization table, the per-application switch
// for the device flow, and lets a user hold one grant per device for an application.
// Built-in applications get the switch from oauth2 initialization at startup.
func AddOAuth2DeviceFlowSupport(_ context.Context, x base.EngineMigration) error {
	// a partial struct must not drop the table's other indexes and constraints
	if _, err := x.SyncWithOptions(xorm.SyncOptions{IgnoreDropIndices: true, IgnoreConstrains: true}, new(oauth2DeviceFlowApplication)); err != nil {
		return err
	}
	if err := x.Sync(new(oauth2DeviceFlowGrant)); err != nil {
		return err
	}
	return x.Sync(new(oauth2DeviceFlowAuthorization))
}
