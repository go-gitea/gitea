// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package codespace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"time"

	codespacev1 "gitea.dev/codespace-proto-go/codespace/v1"
	codespace_model "gitea.dev/models/codespace"
	"gitea.dev/models/db"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

var (
	// ErrOpenEndpointNotFound is returned when the Codespace is not visible to the requesting user.
	ErrOpenEndpointNotFound = errors.New("codespace not found")
	// ErrOpenEndpointUnavailable is returned when the current lifecycle cannot open an endpoint.
	ErrOpenEndpointUnavailable = errors.New("codespace endpoint is not currently available")
)

// OpenEndpointOptions identifies one authenticated Gitea Web open request.
type OpenEndpointOptions struct {
	UserID      int64
	CodespaceID int64
	EndpointID  string
}

// OpenEndpoint returns the public URL or a one-time Gateway redirect for a private endpoint.
func OpenEndpoint(ctx context.Context, opts OpenEndpointOptions) (string, error) {
	if opts.UserID <= 0 {
		return "", errors.New("user_id must be positive")
	}
	if !endpointIDPattern.MatchString(opts.EndpointID) {
		return "", errors.New("invalid endpoint_id")
	}
	if opts.CodespaceID <= 0 {
		return "", errors.New("codespace_id must be positive")
	}
	if !setting.Codespace.Enabled {
		return "", fmt.Errorf("%w: %s", ErrOpenEndpointUnavailable, gatewayStateUnavailable)
	}

	redirect, err := db.WithTx2(ctx, func(ctx context.Context) (string, error) {
		codespace, has, err := findCreatorCodespace(ctx, opts.UserID, opts.CodespaceID)
		if err != nil {
			return "", err
		}
		if !has {
			return "", ErrOpenEndpointNotFound
		}
		startup := hasActiveStartup(codespace, time.Now().Unix())
		if codespace.Status != codespace_model.StatusRunning && !startup {
			return "", fmt.Errorf("%w: %s", ErrOpenEndpointUnavailable, gatewayCodespaceNotRunning)
		}
		manager, err := loadCodespaceManager(ctx, codespace.ManagerID)
		if err != nil {
			return "", err
		}
		if manager.RuntimeState != codespace_model.ManagerRuntimeStateOnline || isManagerOffline(manager) {
			return "", fmt.Errorf("%w: %s", ErrOpenEndpointUnavailable, gatewayStateUnavailable)
		}
		allowed, err := gatewayUserCanLogIn(ctx, codespace.UserID)
		if err != nil {
			return "", err
		}
		if !allowed {
			return "", fmt.Errorf("%w: %s", ErrOpenEndpointUnavailable, gatewayLoginRestricted)
		}
		entry, hasEntry, err := getRuntimeMetadataEntry(codespace.ID)
		if err != nil {
			return "", err
		}
		if !hasEntry || !runtimeMetadataReadyForAccess(codespace, entry.Metadata) {
			return "", fmt.Errorf("%w: %s", ErrOpenEndpointUnavailable, gatewayMetadataRebuilding)
		}
		endpoint, found := entry.Metadata.endpointByID(opts.EndpointID)
		if !found {
			return "", fmt.Errorf("%w: %s", ErrOpenEndpointUnavailable, gatewayEndpointNotFound)
		}
		redirectURL, err := parseRuntimeEndpointURL(endpoint.URL, manager.GatewayURL)
		if err != nil {
			return "", fmt.Errorf("%w: %s", ErrOpenEndpointUnavailable, gatewayMetadataRebuilding)
		}
		if hasActiveOperation(codespace) && !startup && (endpoint.Public || !isQueuedIdleStop(codespace)) {
			return "", fmt.Errorf("%w: %s", ErrOpenEndpointUnavailable, gatewayStateUnavailable)
		}
		if endpoint.Public {
			return endpoint.URL, nil
		}

		code := generateOpenTokenCode()
		now := time.Now().Unix()
		if err := db.Insert(ctx, &codespace_model.OpenToken{
			CodeHash:    openTokenCodeHash(code),
			CodespaceID: codespace.ID,
			UserID:      opts.UserID,
			EndpointID:  opts.EndpointID,
			ManagerID:   codespace.ManagerID,
			ExpiresUnix: now + int64(openTokenExpire/time.Second),
		}); err != nil {
			return "", err
		}
		redirectURL.Path = "/.gitea-codespace/open"
		redirectURL.RawPath = ""
		redirectURL.RawQuery = url.Values{"code": {code}}.Encode()
		if _, err := advanceCodespaceInteraction(ctx, codespace, now); err != nil {
			return "", err
		}
		return redirectURL.String(), nil
	})
	if err != nil {
		if errors.Is(err, errCodespaceStateChanged) {
			return "", fmt.Errorf("%w: %s", ErrOpenEndpointUnavailable, gatewayStateUnavailable)
		}
		return "", err
	}
	return redirect, nil
}

// ValidateOpenTokenOptions contains one Gateway authorization-code exchange.
type ValidateOpenTokenOptions struct {
	Code string
}

// ValidateOpenToken validates and consumes one Gateway Open Token.
func ValidateOpenToken(ctx context.Context, manager *codespace_model.Manager, opts ValidateOpenTokenOptions) (*codespacev1.ValidateOpenTokenResponse, error) {
	if manager == nil || manager.ID <= 0 {
		return nil, errors.New("manager is required")
	}
	if !setting.Codespace.Enabled {
		return denyOpenToken(gatewayStateUnavailable), nil
	}
	if !validOpenTokenCode(opts.Code) {
		return denyOpenToken(gatewayInvalidCredentials), nil
	}
	var result *codespacev1.ValidateOpenTokenResponse
	err := db.WithTx(ctx, func(ctx context.Context) error {
		openToken := new(codespace_model.OpenToken)
		hasEntry, err := db.GetEngine(ctx).ID(openTokenCodeHash(opts.Code)).Get(openToken)
		if err != nil {
			return err
		}
		if !hasEntry {
			result = denyOpenToken(gatewayInvalidCredentials)
			return nil
		}
		now := time.Now().Unix()
		if now >= openToken.ExpiresUnix {
			result = denyOpenToken(gatewayInvalidCredentials)
			_, err := db.GetEngine(ctx).ID(openToken.CodeHash).Delete(new(codespace_model.OpenToken))
			return err
		}
		if openToken.ManagerID != manager.ID {
			result = denyOpenToken(gatewayManagerMismatch)
			return nil
		}
		codespace, failure, err := loadGatewayCodespace(ctx, manager.ID, openToken.CodespaceID)
		if err != nil {
			return err
		}
		if failure != "" {
			result = denyOpenToken(privateGatewayFailure(failure))
			return nil
		}
		if codespace.UserID != openToken.UserID {
			result = denyOpenToken(gatewayPermissionDenied)
			return nil
		}
		startup := hasActiveStartup(codespace, time.Now().Unix())
		if codespace.Status != codespace_model.StatusRunning && !startup {
			result = denyOpenToken(gatewayCodespaceNotRunning)
			return nil
		}
		if hasActiveOperation(codespace) && !startup && !isQueuedIdleStop(codespace) {
			result = denyOpenToken(gatewayStateUnavailable)
			return nil
		}
		allowed, err := gatewayUserCanLogIn(ctx, codespace.UserID)
		if err != nil {
			return err
		}
		if !allowed {
			result = denyOpenToken(gatewayLoginRestricted)
			return nil
		}
		entry, hasEntry, err := getRuntimeMetadataEntry(codespace.ID)
		if err != nil {
			return err
		}
		if !hasEntry || !runtimeMetadataReadyForAccess(codespace, entry.Metadata) {
			result = denyOpenToken(gatewayMetadataRebuilding)
			return nil
		}
		endpoint, found := entry.Metadata.endpointByID(openToken.EndpointID)
		if !found || endpoint.Public {
			result = denyOpenToken(gatewayEndpointNotFound)
			return nil
		}
		// Consume the code before granting access so concurrent Gateway exchanges remain single-use.
		deleted, err := db.GetEngine(ctx).ID(openToken.CodeHash).Delete(new(codespace_model.OpenToken))
		if err != nil {
			return err
		}
		if deleted != 1 {
			result = denyOpenToken(gatewayInvalidCredentials)
			return nil
		}
		nextGeneration, err := advanceCodespaceInteraction(ctx, codespace, now)
		if err != nil {
			if err == errInteractionVersionExhausted {
				result = denyOpenToken(gatewayVersionExhausted)
				return nil
			}
			return err
		}
		result = &codespacev1.ValidateOpenTokenResponse{
			Outcome: &codespacev1.ValidateOpenTokenResponse_Allowed{
				Allowed: &codespacev1.OpenTokenBinding{
					UserId:                openToken.UserID,
					CodespaceId:           codespace.ID,
					EndpointId:            openToken.EndpointID,
					InteractionGeneration: nextGeneration,
				},
			},
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errCodespaceStateChanged) {
			return denyOpenToken(gatewayStateUnavailable), nil
		}
		return nil, err
	}
	return result, nil
}

func generateOpenTokenCode() string {
	return hex.EncodeToString(util.CryptoRandomBytes(32))
}

func validOpenTokenCode(code string) bool {
	if len(code) != 64 {
		return false
	}
	_, err := hex.DecodeString(code)
	return err == nil
}

func openTokenCodeHash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

func denyOpenToken(category string) *codespacev1.ValidateOpenTokenResponse {
	return &codespacev1.ValidateOpenTokenResponse{
		Outcome: &codespacev1.ValidateOpenTokenResponse_Denied{
			Denied: &codespacev1.FailureDetail{Category: category},
		},
	}
}
