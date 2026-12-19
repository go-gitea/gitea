// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package codespace

import (
	"bytes"
	"context"
	"errors"
	"time"

	codespacev1 "gitea.dev/codespace-proto-go/codespace/v1"
	asymkey_model "gitea.dev/models/asymkey"
	codespace_model "gitea.dev/models/codespace"
	"gitea.dev/models/db"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"

	"golang.org/x/crypto/ssh"
)

// VerifySSHPublicKeyOptions contains one Gateway SSH public key authentication request.
type VerifySSHPublicKeyOptions struct {
	CodespaceID int64
	PublicKey   []byte
}

// VerifySSHPublicKey authorizes one new Gateway SSH transport using a Gitea user SSH key.
func VerifySSHPublicKey(ctx context.Context, manager *codespace_model.Manager, opts VerifySSHPublicKeyOptions) (*codespacev1.VerifySSHPublicKeyResponse, error) {
	if manager == nil || manager.ID <= 0 {
		return nil, errors.New("manager is required")
	}
	if !setting.Codespace.Enabled {
		return denySSHAuth(gatewayStateUnavailable), nil
	}
	if opts.CodespaceID <= 0 {
		return nil, util.NewInvalidArgumentErrorf("codespace_id must be positive")
	}
	key, err := ssh.ParsePublicKey(opts.PublicKey)
	if err != nil {
		return denySSHAuth(gatewayInvalidCredentials), nil
	}

	var result *codespacev1.VerifySSHPublicKeyResponse
	err = db.WithTx(ctx, func(ctx context.Context) error {
		access, failure, err := loadGatewayRuntimeAccess(ctx, manager.ID, opts.CodespaceID, true)
		if err != nil {
			return err
		}
		if failure != "" {
			result = denySSHAuth(privateGatewayFailure(failure))
			return nil
		}
		codespace := access.codespace

		canUseGateway, err := gatewayUserCanLogIn(ctx, codespace.UserID)
		if err != nil {
			return err
		}
		if !canUseGateway {
			result = denySSHAuth(gatewayLoginRestricted)
			return nil
		}
		verified, err := userOwnsSSHKey(ctx, codespace.UserID, key)
		if err != nil {
			return err
		}
		if !verified {
			result = denySSHAuth(gatewayInvalidCredentials)
			return nil
		}

		now := time.Now().Unix()
		nextGeneration, err := advanceCodespaceInteraction(ctx, codespace, now)
		if err != nil {
			if err == errInteractionVersionExhausted {
				result = denySSHAuth(gatewayVersionExhausted)
				return nil
			}
			return err
		}
		result = &codespacev1.VerifySSHPublicKeyResponse{
			Outcome: &codespacev1.VerifySSHPublicKeyResponse_Allowed{
				Allowed: &codespacev1.SSHAuthBinding{
					UserId:                codespace.UserID,
					InteractionGeneration: nextGeneration,
				},
			},
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errCodespaceStateChanged) {
			return denySSHAuth(gatewayStateUnavailable), nil
		}
		return nil, err
	}
	return result, nil
}

func userOwnsSSHKey(ctx context.Context, ownerID int64, submitted ssh.PublicKey) (bool, error) {
	keys, err := db.Find[asymkey_model.PublicKey](ctx, asymkey_model.FindPublicKeyOptions{
		OwnerID:     ownerID,
		Fingerprint: ssh.FingerprintSHA256(submitted),
		KeyTypes:    []asymkey_model.KeyType{asymkey_model.KeyTypeUser},
	})
	if err != nil {
		return false, err
	}
	wire := submitted.Marshal()
	for _, key := range keys {
		dbKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key.Content))
		if err != nil {
			return false, err
		}
		if bytes.Equal(dbKey.Marshal(), wire) {
			return true, nil
		}
	}
	return false, nil
}

func denySSHAuth(category string) *codespacev1.VerifySSHPublicKeyResponse {
	return &codespacev1.VerifySSHPublicKeyResponse{
		Outcome: &codespacev1.VerifySSHPublicKeyResponse_Denied{
			Denied: &codespacev1.FailureDetail{Category: category},
		},
	}
}
