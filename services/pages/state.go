// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	"gitea.dev/modules/auth/httpauth"
	"gitea.dev/modules/base"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

var (
	ErrStateChanged   = errors.New("Pages state changed")
	ErrCursorAhead    = errors.New("Pages synchronization cursor is ahead of the current state")
	ErrInvalidAddress = util.NewInvalidArgumentErrorf("invalid Pages address")
	ErrDomainConflict = util.NewAlreadyExistErrorf("Pages domain conflicts with an existing DNS namespace")
)

var stateClock struct {
	sync.Mutex
	last        int64
	initialized bool
}

const instanceCommunicationWriteInterval = time.Minute

func lockSiteState(ctx context.Context, repoID int64) (globallock.ReleaseFunc, error) {
	return globallock.Lock(ctx, "pages_site_"+strconv.FormatInt(repoID, 10))
}

func withDomainLock(ctx context.Context, change func(context.Context) error) error {
	return globallock.LockAndDo(ctx, "pages_domain_state", change)
}

func nextStateTime(ctx context.Context) (int64, error) {
	if !stateClock.initialized {
		site := new(pages_model.Site)
		if _, err := db.GetEngine(ctx).Desc("pages_updated_unix_nano").Get(site); err != nil {
			return 0, fmt.Errorf("nextStateTime: read sites: %w", err)
		}
		instance := new(pages_model.Instance)
		if _, err := db.GetEngine(ctx).Desc("root_updated_unix_nano").Get(instance); err != nil {
			return 0, fmt.Errorf("nextStateTime: read instances: %w", err)
		}
		stateClock.last = max(site.PagesUpdatedUnixNano, instance.RootUpdatedUnixNano)
		stateClock.initialized = true
	}
	now := int64(timeutil.TimeStampNanoNow())
	stateClock.last = max(now, stateClock.last+1)
	return stateClock.last, nil
}

func withStateChange(ctx context.Context, change func(context.Context, int64) error) error {
	updated, release, err := LockLifecycleState(ctx)
	if err != nil {
		return err
	}
	defer release()
	return db.WithTx(ctx, func(ctx context.Context) error {
		return change(ctx, updated)
	})
}

func latestSiteUpdateTime(ctx context.Context) (int64, error) {
	stateClock.Lock()
	defer stateClock.Unlock()
	site := new(pages_model.Site)
	if _, err := db.GetEngine(ctx).Desc("pages_updated_unix_nano").Get(site); err != nil {
		return 0, fmt.Errorf("latestSiteUpdateTime: %w", err)
	}
	return site.PagesUpdatedUnixNano, nil
}

func generateTokenAndHash() (string, string) {
	raw := generateToken()
	return raw, base.EncodeSha256(raw)
}

func generateToken() string {
	return base64.RawURLEncoding.EncodeToString(util.CryptoRandomBytes(32))
}

// CreateInstance returns the one-time communication credential to the administrator.
func CreateInstance(ctx context.Context) (*pages_model.Instance, string, error) {
	raw, digest := generateTokenAndHash()
	instance := &pages_model.Instance{TokenHash: digest}
	if err := pages_model.InsertInstance(ctx, instance); err != nil {
		return nil, "", fmt.Errorf("CreateInstance: %w", err)
	}
	return instance, raw, nil
}

// ResetInstanceCredential invalidates the old process and its reported results.
func ResetInstanceCredential(ctx context.Context, instanceID int64) (string, error) {
	raw, digest := generateTokenAndHash()
	err := withDomainLock(ctx, func(ctx context.Context) error {
		return withStateChange(ctx, func(ctx context.Context, updated int64) error {
			instance, has, err := pages_model.GetInstanceByID(ctx, instanceID)
			if err != nil {
				return err
			}
			if !has {
				return util.ErrNotExist
			}
			instance.TokenHash = digest
			instance.RootUpdatedUnixNano = updated
			instance.LastCommunicationUnix = 0
			if err := pages_model.UpdateInstance(ctx, instance); err != nil {
				return err
			}
			_, err = db.GetEngine(ctx).Where("instance_id = ?", instanceID).Delete(new(pages_model.InstanceResult))
			return err
		})
	})
	if err != nil {
		return "", fmt.Errorf("ResetInstanceCredential: %w", err)
	}
	return raw, nil
}

// RemoveInstance ends its role in domain release after the administrator has
// isolated the old process from serving traffic.
func RemoveInstance(ctx context.Context, instanceID int64) error {
	err := withDomainLock(ctx, func(ctx context.Context) error {
		return pages_model.DeleteInstanceByID(ctx, instanceID)
	})
	if err != nil {
		return fmt.Errorf("RemoveInstance: %w", err)
	}
	var repoIDs []int64
	if err := db.GetEngine(ctx).Table(new(pages_model.Domain)).Where("state = ?", pages_model.DomainStateReleasing).Distinct("repo_id").Find(&repoIDs); err != nil {
		return fmt.Errorf("RemoveInstance: releasing domains: %w", err)
	}
	for _, repoID := range repoIDs {
		if err := ReleaseConfirmedDomains(ctx, repoID); err != nil {
			return fmt.Errorf("RemoveInstance: release repo %d: %w", repoID, err)
		}
	}
	return nil
}

// AuthenticateInstance identifies the caller without storing its raw token.
func AuthenticateInstance(ctx context.Context, authorization string) (*pages_model.Instance, error) {
	auth, ok := httpauth.ParseAuthorizationHeader(authorization)
	if !ok || auth.BearerToken == nil || len(auth.BearerToken.Token) != 43 {
		return nil, util.ErrNotExist
	}
	raw := auth.BearerToken.Token
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(decoded) != 32 {
		return nil, util.ErrNotExist
	}
	instance, has, err := db.Get[pages_model.Instance](ctx, builder.Eq{"token_hash": base.EncodeSha256(raw)})
	if err != nil {
		return nil, fmt.Errorf("AuthenticateInstance: %w", err)
	}
	if !has {
		return nil, util.ErrNotExist
	}
	return instance, nil
}

// RecordInstanceCommunication records an authenticated request at most once per minute.
func RecordInstanceCommunication(ctx context.Context, instance *pages_model.Instance) error {
	now := timeutil.TimeStampNow()
	cutoff := now.AddDuration(-instanceCommunicationWriteInterval)
	if instance.LastCommunicationUnix > cutoff {
		return nil
	}
	updated, err := db.GetEngine(ctx).
		ID(instance.ID).
		Where("token_hash = ? AND last_communication_unix <= ?", instance.TokenHash, cutoff).
		Cols("last_communication_unix").
		Update(&pages_model.Instance{LastCommunicationUnix: now})
	if err != nil {
		return fmt.Errorf("RecordInstanceCommunication: %w", err)
	}
	if updated > 0 {
		instance.LastCommunicationUnix = now
	}
	return nil
}

// RegisterInstanceRootURL accepts the address advertised by the Pages process.
func RegisterInstanceRootURL(ctx context.Context, instanceID int64, tokenHash, raw string) (*pages_model.Instance, error) {
	normalized, host, err := normalizeRootURL(raw)
	if err != nil {
		return nil, err
	}
	var registered *pages_model.Instance
	err = withDomainLock(ctx, func(ctx context.Context) error {
		return withStateChange(ctx, func(ctx context.Context, updated int64) error {
			instance, has, err := pages_model.GetInstanceByID(ctx, instanceID)
			if err != nil {
				return err
			}
			if !has || !util.CryptoConstTimeEqual(instance.TokenHash, tokenHash) {
				return util.ErrNotExist
			}
			if instance.RootURL == normalized {
				registered = instance
				return nil
			}
			instance.RootURL = normalized
			if err := checkDomainConflict(ctx, host, instance); err != nil {
				return err
			}
			instance.RootUpdatedUnixNano = updated
			if err := pages_model.UpdateInstance(ctx, instance); err != nil {
				return err
			}
			registered = instance
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("RegisterInstanceRootURL: %w", err)
	}
	return registered, nil
}
