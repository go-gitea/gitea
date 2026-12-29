// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package deploykey

import (
	"context"
	"time"

	"gitea.dev/models/asymkey"
	"gitea.dev/models/db"
	"gitea.dev/models/perm"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

type KeyType int // SSH public key or HTTP auth token

const (
	KeyTypeSSH KeyType = iota + 1
	KeyTypeToken
)

type DeployKey struct {
	ID     int64 `xorm:"pk autoincr"`
	KeyID  int64 `xorm:"INDEX"`
	RepoID int64 `xorm:"INDEX"`
	Name   string

	KeyType KeyType `xorm:"NOT NULL DEFAULT 1"`

	Fingerprint string
	PublicKey   *asymkey.PublicKey `xorm:"-"`

	TokenHash string `xorm:"INDEX"` // sha256 of the token, which carries enough entropy to need no salt
	Token     string `xorm:"-"`     // only set when the token is created

	Mode perm.AccessMode `xorm:"NOT NULL DEFAULT 1"`

	ExpiresUnix timeutil.TimeStamp `xorm:"NOT NULL DEFAULT 0"`

	CreatedUnix timeutil.TimeStamp `xorm:"created"`
	UpdatedUnix timeutil.TimeStamp `xorm:"updated"`
}

// these methods below are mainly used by templates

func (key *DeployKey) HasRecentActivity() bool {
	return key.HasUsed() && key.UpdatedUnix.AddDuration(7*24*time.Hour) > timeutil.TimeStampNow()
}

func (key *DeployKey) HasUsed() bool { return key.UpdatedUnix > key.CreatedUnix }

func (key *DeployKey) IsReadOnly() bool { return key.Mode == perm.AccessModeRead }

func (key *DeployKey) IsKeyTypeToken() bool { return key.KeyType == KeyTypeToken }

func init() {
	db.RegisterModel(new(DeployKey))
}

// AddDeployKey adds a deploy key of either type, content is the public key of an SSH key
func AddDeployKey(ctx context.Context, key *DeployKey, content string) (*DeployKey, error) {
	if key.Mode != perm.AccessModeRead && key.Mode != perm.AccessModeWrite {
		return nil, util.NewInvalidArgumentErrorf("invalid access mode")
	}
	return db.WithTx2(ctx, func(ctx context.Context) (*DeployKey, error) {
		if key.IsKeyTypeToken() {
			key.generateToken()
		} else {
			pkey, err := asymkey.FindOrAddDeployPublicKey(ctx, content)
			if err != nil {
				return nil, err
			}
			if has, err := db.Exist[DeployKey](ctx, builder.Eq{"repo_id": key.RepoID, "key_id": pkey.ID}); err != nil {
				return nil, err
			} else if has {
				return nil, ErrDeployKeyAlreadyExist{pkey.ID, key.RepoID}
			}
			key.KeyID, key.Fingerprint = pkey.ID, pkey.Fingerprint
		}
		if has, err := db.Exist[DeployKey](ctx, builder.Eq{"repo_id": key.RepoID, "name": key.Name}); err != nil {
			return nil, err
		} else if has {
			return nil, ErrDeployKeyNameAlreadyUsed{key.RepoID, key.Name}
		}
		return key, db.Insert(ctx, key)
	})
}

// UpdateDeployKeyLastUsed marks the key as used now.
func UpdateDeployKeyLastUsed(ctx context.Context, id int64) error {
	_, err := db.GetEngine(ctx).ID(id).Cols("updated_unix").Update(&DeployKey{UpdatedUnix: timeutil.TimeStampNow()})
	return err
}

// ListDeployKeysOptions are options for ListDeployKeys
type ListDeployKeysOptions struct {
	db.ListOptions
	RepoID      int64
	KeyID       int64
	Fingerprint string
}

func (opt ListDeployKeysOptions) ToOrders() string {
	return "name"
}

func (opt ListDeployKeysOptions) ToConds() builder.Cond {
	cond := builder.NewCond()
	cond = cond.And(builder.Eq{"repo_id": opt.RepoID}) // repo ID must be used
	if opt.KeyID != 0 {
		cond = cond.And(builder.Eq{"key_id": opt.KeyID})
	}
	if opt.Fingerprint != "" {
		cond = cond.And(builder.Eq{"fingerprint": opt.Fingerprint})
	}
	return cond
}
