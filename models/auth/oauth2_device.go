// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"errors"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/modules/base"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

const (
	oauth2DeviceAuthorizationIntervalSeconds    = 5
	oauth2DeviceAuthorizationSlowDownSeconds    = 5
	oauth2DeviceAuthorizationMaxIntervalSeconds = 300
	oauth2DeviceAuthorizationUserCodeLength     = 8
)

type OAuth2DeviceAuthorizationStatus string

const (
	OAuth2DeviceAuthorizationPending  OAuth2DeviceAuthorizationStatus = "pending"
	OAuth2DeviceAuthorizationApproved OAuth2DeviceAuthorizationStatus = "approved"
	OAuth2DeviceAuthorizationDenied   OAuth2DeviceAuthorizationStatus = "denied"
)

var ErrOAuth2DeviceAuthorizationLimitReached = errors.New("too many pending oauth2 device authorizations")

type OAuth2DeviceAuthorization struct {
	ID                  int64 `xorm:"pk autoincr"`
	ApplicationID       int64 `xorm:"INDEX"`
	UserID              int64 `xorm:"INDEX"`
	RequesterIP         string
	DeviceCodeHash      string                          `xorm:"unique"`
	UserCode            string                          `xorm:"unique"`
	Scope               string                          `xorm:"TEXT"`
	Status              OAuth2DeviceAuthorizationStatus `xorm:"NOT NULL"`
	PollIntervalSeconds int64                           `xorm:"NOT NULL DEFAULT 5"`
	LastPolledUnix      timeutil.TimeStamp
	ExpiresAtUnix       timeutil.TimeStamp `xorm:"INDEX"`
}

func init() {
	db.RegisterModel(new(OAuth2DeviceAuthorization))
}

func (d *OAuth2DeviceAuthorization) TableName() string {
	return "oauth2_device_authorization"
}

func (d *OAuth2DeviceAuthorization) IsExpired() bool {
	return d.ExpiresAtUnix <= timeutil.TimeStampNow()
}

func (d *OAuth2DeviceAuthorization) FormattedUserCode() string {
	const half = oauth2DeviceAuthorizationUserCodeLength / 2
	return d.UserCode[:half] + "-" + d.UserCode[half:]
}

// RegisterPoll returns true when the client polled before its interval elapsed and has to slow down
func (d *OAuth2DeviceAuthorization) RegisterPoll(ctx context.Context) (bool, error) {
	now := timeutil.TimeStampNow()
	if !d.LastPolledUnix.IsZero() && d.LastPolledUnix+timeutil.TimeStamp(d.PollIntervalSeconds) > now {
		d.PollIntervalSeconds = min(d.PollIntervalSeconds+oauth2DeviceAuthorizationSlowDownSeconds, oauth2DeviceAuthorizationMaxIntervalSeconds)
		d.LastPolledUnix = now
		_, err := db.GetEngine(ctx).ID(d.ID).Cols("poll_interval_seconds", "last_polled_unix").Update(d)
		return true, err
	}

	d.LastPolledUnix = now
	_, err := db.GetEngine(ctx).ID(d.ID).Cols("last_polled_unix").Update(d)
	return false, err
}

func (d *OAuth2DeviceAuthorization) MarkApproved(ctx context.Context, userID int64) (bool, error) {
	d.UserID = userID
	d.Status = OAuth2DeviceAuthorizationApproved
	affected, err := db.GetEngine(ctx).Where("id = ? AND status = ?", d.ID, OAuth2DeviceAuthorizationPending).
		Cols("user_id", "status").Update(d)
	return affected > 0, err
}

func (d *OAuth2DeviceAuthorization) MarkDenied(ctx context.Context, userID int64) (bool, error) {
	d.UserID = userID
	d.Status = OAuth2DeviceAuthorizationDenied
	affected, err := db.GetEngine(ctx).Where("id = ? AND status = ?", d.ID, OAuth2DeviceAuthorizationPending).
		Cols("user_id", "status").Update(d)
	return affected > 0, err
}

// Consume must run in the token issuance transaction, so a failed exchange leaves the authorization usable
func (d *OAuth2DeviceAuthorization) Consume(ctx context.Context) (*OAuth2Grant, error) {
	affected, err := db.GetEngine(ctx).Where("id = ? AND status = ?", d.ID, OAuth2DeviceAuthorizationApproved).
		Delete(new(OAuth2DeviceAuthorization))
	if err != nil || affected == 0 {
		return nil, err
	}
	grant := &OAuth2Grant{
		ApplicationID:  d.ApplicationID,
		UserID:         d.UserID,
		Scope:          d.Scope,
		DeviceCodeHash: d.DeviceCodeHash,
	}
	if err := db.Insert(ctx, grant); err != nil {
		return nil, err
	}
	return grant, nil
}

func CreateOAuth2DeviceAuthorization(ctx context.Context, app *OAuth2Application, scope, requesterIP string) (*OAuth2DeviceAuthorization, string, error) {
	// expired rows stay for one maximum poll interval, so a slowed-down client still gets expired_token
	if _, err := db.GetEngine(ctx).Where(builder.Lt{"expires_at_unix": timeutil.TimeStampNow() - oauth2DeviceAuthorizationMaxIntervalSeconds}).
		Delete(new(OAuth2DeviceAuthorization)); err != nil {
		return nil, "", err
	}

	pending, err := db.GetEngine(ctx).Where(
		"application_id = ? AND requester_ip = ? AND status = ? AND expires_at_unix > ?",
		app.ID, requesterIP, OAuth2DeviceAuthorizationPending, timeutil.TimeStampNow(),
	).Count(new(OAuth2DeviceAuthorization))
	if err != nil {
		return nil, "", err
	}
	if pending >= 100 { // client IDs are public, so a cap per application alone would let anyone lock out a client's users
		return nil, "", ErrOAuth2DeviceAuthorizationLimitReached
	}

	deviceCode := "gtd_" + base32Lower.EncodeToString(util.FastCryptoRandomBytes(32))
	for range 5 {
		deviceAuthorization := &OAuth2DeviceAuthorization{
			ApplicationID:       app.ID,
			RequesterIP:         requesterIP,
			DeviceCodeHash:      base.EncodeSha256(deviceCode),
			UserCode:            util.FastCryptoRandomString(oauth2DeviceAuthorizationUserCodeLength, "ABCDEFGHJKMNPQRSTUVWXYZ23456789"),
			Scope:               scope,
			Status:              OAuth2DeviceAuthorizationPending,
			PollIntervalSeconds: oauth2DeviceAuthorizationIntervalSeconds,
			ExpiresAtUnix:       timeutil.TimeStampNow().Add(setting.OAuth2.DeviceFlowExpirationTime),
		}
		if err = db.Insert(ctx, deviceAuthorization); err == nil {
			return deviceAuthorization, deviceCode, nil
		}
		if collided, _ := db.Exist[OAuth2DeviceAuthorization](ctx, builder.Eq{"user_code": deviceAuthorization.UserCode}); !collided {
			return nil, "", err
		}
	}
	return nil, "", errors.New("CreateOAuth2DeviceAuthorization: no unused user code found")
}

func GetOAuth2DeviceAuthorizationByID(ctx context.Context, id int64) (*OAuth2DeviceAuthorization, error) {
	deviceAuthorization := new(OAuth2DeviceAuthorization)
	if has, err := db.GetEngine(ctx).ID(id).Get(deviceAuthorization); err != nil {
		return nil, err
	} else if !has {
		return nil, util.NewNotExistErrorf("device authorization by ID not found")
	}
	return deviceAuthorization, nil
}

func GetOAuth2DeviceAuthorizationByDeviceCode(ctx context.Context, deviceCode string) (*OAuth2DeviceAuthorization, error) {
	deviceAuthorization := new(OAuth2DeviceAuthorization)
	if has, err := db.GetEngine(ctx).Where("device_code_hash = ?", base.EncodeSha256(strings.TrimSpace(deviceCode))).Get(deviceAuthorization); err != nil {
		return nil, err
	} else if !has {
		return nil, util.NewNotExistErrorf("device authorization by device code not found")
	}
	return deviceAuthorization, nil
}

// GetOAuth2DeviceAuthorizationByUserCode accepts the code as users type it, in any case and with or without the separator
func GetOAuth2DeviceAuthorizationByUserCode(ctx context.Context, userCode string) (*OAuth2DeviceAuthorization, error) {
	deviceAuthorization := new(OAuth2DeviceAuthorization)
	normalized := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(userCode)))
	if has, err := db.GetEngine(ctx).Where("user_code = ?", normalized).Get(deviceAuthorization); err != nil {
		return nil, err
	} else if !has {
		return nil, util.NewNotExistErrorf("device authorization by user code not found")
	}
	return deviceAuthorization, nil
}
