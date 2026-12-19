// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package codespace

import (
	"context"
	"errors"

	codespacev1 "gitea.dev/codespace-proto-go/codespace/v1"
	codespace_model "gitea.dev/models/codespace"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

// RevalidateGatewaySession checks whether an existing Gateway session remains authorized.
func RevalidateGatewaySession(ctx context.Context, manager *codespace_model.Manager, request *codespacev1.RevalidateGatewaySessionRequest) (*codespacev1.RevalidateGatewaySessionResponse, error) {
	if manager == nil || manager.ID <= 0 {
		return nil, errors.New("manager is required")
	}
	if !setting.Codespace.Enabled {
		return denyGatewaySession(gatewayStateUnavailable), nil
	}
	var userID int64
	var codespaceID int64
	var endpointID string
	sshSession := false
	if endpoint := request.GetEndpoint(); endpoint != nil {
		userID, codespaceID, endpointID = endpoint.UserId, endpoint.CodespaceId, endpoint.EndpointId
		if !endpointIDPattern.MatchString(endpointID) {
			return nil, util.NewInvalidArgumentErrorf("invalid endpoint_id")
		}
	} else if ssh := request.GetSsh(); ssh != nil {
		userID, codespaceID, sshSession = ssh.UserId, ssh.CodespaceId, true
	} else {
		return nil, util.NewInvalidArgumentErrorf("session is required")
	}
	if userID <= 0 {
		return nil, util.NewInvalidArgumentErrorf("user_id must be positive")
	}
	if codespaceID <= 0 {
		return nil, util.NewInvalidArgumentErrorf("codespace_id must be positive")
	}

	access, failure, err := loadGatewayRuntimeAccess(ctx, manager.ID, codespaceID, false)
	if err != nil {
		return nil, err
	}
	if failure != "" {
		return denyGatewaySession(privateGatewayFailure(failure)), nil
	}
	if userID != access.codespace.UserID {
		return denyGatewaySession(gatewayPermissionDenied), nil
	}

	canUseGateway, err := gatewayUserCanLogIn(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !canUseGateway {
		return denyGatewaySession(gatewayLoginRestricted), nil
	}

	endpoint, endpointFound := access.metadata.endpointByID(endpointID)
	if sshSession || (endpointFound && !endpoint.Public) {
		return &codespacev1.RevalidateGatewaySessionResponse{
			Outcome: &codespacev1.RevalidateGatewaySessionResponse_Allowed{Allowed: &codespacev1.SessionAllowed{}},
		}, nil
	}
	return denyGatewaySession(gatewayEndpointNotFound), nil
}

func denyGatewaySession(category string) *codespacev1.RevalidateGatewaySessionResponse {
	return &codespacev1.RevalidateGatewaySessionResponse{
		Outcome: &codespacev1.RevalidateGatewaySessionResponse_Denied{
			Denied: &codespacev1.FailureDetail{Category: category},
		},
	}
}
