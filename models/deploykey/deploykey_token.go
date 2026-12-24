// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package deploykey

import (
	"context"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/modules/base"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

const (
	DeployTokenPrefix = "gdt_" // lets a secret scanner recognize a leaked token
	deployTokenLength = 43     // 256 bits of entropy over the 62 alphanumerical characters
)

func (key *DeployKey) generateToken() {
	key.Token = DeployTokenPrefix + util.CryptoRandomString(deployTokenLength)
	key.TokenHash = base.EncodeSha256(key.Token)
	key.Fingerprint = key.Token[:len(DeployTokenPrefix)+2] + "********" + key.Token[len(key.Token)-2:]
}

// RegenerateDeployKeyToken replaces the token value of an existing deploy token, keeping its name and access mode.
func RegenerateDeployKeyToken(ctx context.Context, repoID, keyID int64, expiresUnix timeutil.TimeStamp) (*DeployKey, error) {
	key, err := GetDeployKeyByID(ctx, repoID, keyID)
	if err != nil {
		return nil, err
	}
	if key.KeyType != KeyTypeToken {
		return nil, ErrDeployKeyNotExist{keyID, 0, repoID}
	}

	key.generateToken()
	key.ExpiresUnix = expiresUnix
	_, err = db.GetEngine(ctx).ID(key.ID).Cols("token_hash", "fingerprint", "expires_unix").NoAutoTime().Update(key)
	return key, err
}

// VerifyDeployKeyToken returns the unexpired deploy-key which the given plaintext token authenticates.
func VerifyDeployKeyToken(ctx context.Context, token string) (*DeployKey, error) {
	if !strings.HasPrefix(token, DeployTokenPrefix) { // spares a query for every password of a normal user
		return nil, ErrDeployKeyNotExist{}
	}

	key, exist, err := db.Get[DeployKey](ctx, builder.Eq{"token_hash": base.EncodeSha256(token), "key_type": KeyTypeToken})
	if err != nil {
		return nil, err
	} else if !exist || key.ExpiresUnix.IsExpired() {
		return nil, ErrDeployKeyNotExist{}
	}
	return key, nil
}
