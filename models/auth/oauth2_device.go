// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"gitea.dev/models/db"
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

// OAuth2DeviceAuthorizationMaxPendingPerRequester bounds how many rows a single caller can
// hold open for one client. The device authorization endpoint is unauthenticated and client
// IDs are public, so a per-app-only cap would let anyone lock out a client's real users.
var OAuth2DeviceAuthorizationMaxPendingPerRequester int64 = 100

type OAuth2DeviceAuthorizationStatus string

const (
	OAuth2DeviceAuthorizationPending  OAuth2DeviceAuthorizationStatus = "pending"
	OAuth2DeviceAuthorizationApproved OAuth2DeviceAuthorizationStatus = "approved"
	OAuth2DeviceAuthorizationDenied   OAuth2DeviceAuthorizationStatus = "denied"
	OAuth2DeviceAuthorizationConsumed OAuth2DeviceAuthorizationStatus = "consumed"
)

var ErrOAuth2DeviceAuthorizationLimitReached = errors.New("too many pending oauth2 device authorizations")

// DeleteExpiredOAuth2DeviceAuthorizations removes device authorizations that can no longer be used.
// Rows are kept until they expire, so a polling client still learns why it was rejected instead of
// seeing the code vanish. A consumed row describes the device that holds a grant, so it is kept
// for as long as that grant exists.
func DeleteExpiredOAuth2DeviceAuthorizations(ctx context.Context) (int64, error) {
	expired, err := db.GetEngine(ctx).
		Where(builder.Lt{"expires_at_unix": timeutil.TimeStampNow()}.And(builder.Neq{"status": OAuth2DeviceAuthorizationConsumed})).
		Delete(new(OAuth2DeviceAuthorization))
	if err != nil {
		return 0, err
	}
	orphaned, err := db.GetEngine(ctx).
		Where(builder.Eq{"status": OAuth2DeviceAuthorizationConsumed}.And(builder.NotIn("grant_id", builder.Select("id").From("oauth2_grant")))).
		Delete(new(OAuth2DeviceAuthorization))
	return expired + orphaned, err
}

// OAuth2DeviceAuthorization stores state for the OAuth device authorization flow.
type OAuth2DeviceAuthorization struct {
	ID                  int64 `xorm:"pk autoincr"`
	ApplicationID       int64 `xorm:"INDEX"`
	UserID              int64 `xorm:"INDEX"`
	GrantID             int64
	RequesterIP         string
	DeviceCodeHash      string                          `xorm:"unique"`
	UserCode            string                          `xorm:"unique"`
	Scope               string                          `xorm:"TEXT"`
	Status              OAuth2DeviceAuthorizationStatus `xorm:"NOT NULL"`
	PollIntervalSeconds int64                           `xorm:"NOT NULL DEFAULT 5"`
	LastPolledUnix      timeutil.TimeStamp
	ExpiresAtUnix       timeutil.TimeStamp `xorm:"INDEX"`
	CreatedUnix         timeutil.TimeStamp `xorm:"created"`
	UpdatedUnix         timeutil.TimeStamp `xorm:"updated"`
}

func init() {
	db.RegisterModel(new(OAuth2DeviceAuthorization))
}

// TableName sets the table name to `oauth2_device_authorization`.
func (d *OAuth2DeviceAuthorization) TableName() string {
	return "oauth2_device_authorization"
}

// IsExpired reports whether the device authorization is expired.
func (d *OAuth2DeviceAuthorization) IsExpired() bool {
	if d.ExpiresAtUnix.IsZero() {
		return true
	}
	return d.ExpiresAtUnix <= timeutil.TimeStampNow()
}

// FormattedUserCode returns the user-facing device code.
func (d *OAuth2DeviceAuthorization) FormattedUserCode() string {
	normalized := NormalizeOAuth2DeviceUserCode(d.UserCode)
	if len(normalized) != oauth2DeviceAuthorizationUserCodeLength {
		return normalized
	}
	half := oauth2DeviceAuthorizationUserCodeLength / 2
	return normalized[:half] + "-" + normalized[half:]
}

// RegisterPoll updates the device authorization with the current poll time.
// It returns true if the client should be slowed down.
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

// MarkApproved records that the user approved the device. The grant is created when the device
// collects its token, so a device that never does leaves nothing behind.
func (d *OAuth2DeviceAuthorization) MarkApproved(ctx context.Context, userID int64) (bool, error) {
	d.UserID = userID
	d.Status = OAuth2DeviceAuthorizationApproved
	affected, err := db.GetEngine(ctx).Where("id = ? AND status = ?", d.ID, OAuth2DeviceAuthorizationPending).
		Cols("user_id", "status").Update(d)
	return affected > 0, err
}

// MarkDenied persists the denied device authorization.
func (d *OAuth2DeviceAuthorization) MarkDenied(ctx context.Context, userID int64) (bool, error) {
	d.UserID = userID
	d.Status = OAuth2DeviceAuthorizationDenied
	affected, err := db.GetEngine(ctx).Where("id = ? AND status = ?", d.ID, OAuth2DeviceAuthorizationPending).
		Cols("user_id", "status").Update(d)
	return affected > 0, err
}

// Consume moves an approved device authorization to consumed and creates the device's own grant.
// It returns a nil grant when the authorization was not in the approved state.
// The caller should run it in a transaction together with issuing the token.
func (d *OAuth2DeviceAuthorization) Consume(ctx context.Context) (*OAuth2Grant, error) {
	affected, err := db.GetEngine(ctx).Where("id = ? AND status = ?", d.ID, OAuth2DeviceAuthorizationApproved).
		Cols("status").Update(&OAuth2DeviceAuthorization{Status: OAuth2DeviceAuthorizationConsumed})
	if err != nil || affected == 0 {
		return nil, err
	}
	grant := &OAuth2Grant{
		ApplicationID:         d.ApplicationID,
		UserID:                d.UserID,
		Scope:                 d.Scope,
		DeviceAuthorizationID: d.ID,
	}
	if err := db.Insert(ctx, grant); err != nil {
		return nil, err
	}
	d.Status = OAuth2DeviceAuthorizationConsumed
	d.GrantID = grant.ID
	if _, err := db.GetEngine(ctx).ID(d.ID).Cols("grant_id").Update(d); err != nil {
		return nil, err
	}
	return grant, nil
}

// CreateOAuth2DeviceAuthorization creates a new device authorization and returns the plaintext device code.
func CreateOAuth2DeviceAuthorization(ctx context.Context, app *OAuth2Application, scope, requesterIP string) (*OAuth2DeviceAuthorization, string, error) {
	pending, err := db.GetEngine(ctx).Where(
		"application_id = ? AND requester_ip = ? AND status = ? AND expires_at_unix > ?",
		app.ID, requesterIP, OAuth2DeviceAuthorizationPending, timeutil.TimeStampNow(),
	).Count(new(OAuth2DeviceAuthorization))
	if err != nil {
		return nil, "", err
	}
	if pending >= OAuth2DeviceAuthorizationMaxPendingPerRequester {
		return nil, "", ErrOAuth2DeviceAuthorizationLimitReached
	}

	deviceCode := generateOAuth2DeviceCode()

	// Retry user code generation a few times in case of unique constraint collision.
	const maxRetries = 5
	for range maxRetries {
		userCode := generateOAuth2UserCode()

		// Check for collision before inserting.
		switch _, err := GetOAuth2DeviceAuthorizationByUserCode(ctx, userCode); {
		case err == nil:
			continue
		case !errors.Is(err, util.ErrNotExist):
			return nil, "", err
		}

		deviceAuthorization := &OAuth2DeviceAuthorization{
			ApplicationID:       app.ID,
			RequesterIP:         requesterIP,
			DeviceCodeHash:      hashOAuth2DeviceCode(deviceCode),
			UserCode:            userCode,
			Scope:               strings.TrimSpace(scope),
			Status:              OAuth2DeviceAuthorizationPending,
			PollIntervalSeconds: oauth2DeviceAuthorizationIntervalSeconds,
			ExpiresAtUnix:       timeutil.TimeStampNow().Add(setting.OAuth2.DeviceFlowExpirationTime),
		}

		if err := db.Insert(ctx, deviceAuthorization); err != nil {
			// a concurrent request may have taken the user code between the check and the insert
			if _, getErr := GetOAuth2DeviceAuthorizationByUserCode(ctx, userCode); getErr == nil {
				continue
			}
			return nil, "", err
		}

		return deviceAuthorization, deviceCode, nil
	}

	return nil, "", errors.New("failed to generate unique device user code after retries")
}

// GetOAuth2DeviceAuthorizationByID returns the device authorization with the given ID.
func GetOAuth2DeviceAuthorizationByID(ctx context.Context, id int64) (*OAuth2DeviceAuthorization, error) {
	deviceAuthorization := new(OAuth2DeviceAuthorization)
	if has, err := db.GetEngine(ctx).ID(id).Get(deviceAuthorization); err != nil {
		return nil, err
	} else if !has {
		return nil, util.NewNotExistErrorf("device authorization by ID not found")
	}
	return deviceAuthorization, nil
}

// GetOAuth2DeviceAuthorizationByDeviceCode returns the device authorization matching the device code.
func GetOAuth2DeviceAuthorizationByDeviceCode(ctx context.Context, deviceCode string) (*OAuth2DeviceAuthorization, error) {
	deviceAuthorization := new(OAuth2DeviceAuthorization)
	if has, err := db.GetEngine(ctx).Where("device_code_hash = ?", hashOAuth2DeviceCode(deviceCode)).Get(deviceAuthorization); err != nil {
		return nil, err
	} else if !has {
		return nil, util.NewNotExistErrorf("device authorization by device code not found")
	}
	return deviceAuthorization, nil
}

// GetOAuth2DeviceAuthorizationByUserCode returns the device authorization matching the user code.
func GetOAuth2DeviceAuthorizationByUserCode(ctx context.Context, userCode string) (*OAuth2DeviceAuthorization, error) {
	deviceAuthorization := new(OAuth2DeviceAuthorization)
	normalized := NormalizeOAuth2DeviceUserCode(userCode)
	if has, err := db.GetEngine(ctx).Where("user_code = ?", normalized).Get(deviceAuthorization); err != nil {
		return nil, err
	} else if !has {
		return nil, util.NewNotExistErrorf("device authorization by user code not found")
	}
	return deviceAuthorization, nil
}

// NormalizeOAuth2DeviceUserCode normalizes the user-visible device code for storage and lookup.
func NormalizeOAuth2DeviceUserCode(userCode string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(userCode)))
}

func generateOAuth2DeviceCode() string {
	return "gtd_" + base32Lower.EncodeToString(util.FastCryptoRandomBytes(32))
}

func generateOAuth2UserCode() string {
	const chars = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	buf := make([]byte, oauth2DeviceAuthorizationUserCodeLength)
	for i := range buf {
		buf[i] = chars[util.FastCryptoRandomInt(len(chars))]
	}
	return string(buf)
}

func hashOAuth2DeviceCode(deviceCode string) string {
	hash := sha256.Sum256([]byte(strings.TrimSpace(deviceCode)))
	return hex.EncodeToString(hash[:])
}
