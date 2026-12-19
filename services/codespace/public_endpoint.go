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

// ValidatePublicEndpointOptions identifies one public Endpoint authorization request.
type ValidatePublicEndpointOptions struct {
	CodespaceID int64
	EndpointID  string
}

// ValidatePublicEndpoint authorizes unauthenticated traffic to a public Runtime Endpoint.
func ValidatePublicEndpoint(ctx context.Context, manager *codespace_model.Manager, opts ValidatePublicEndpointOptions) (*codespacev1.ValidatePublicEndpointResponse, error) {
	if manager == nil || manager.ID <= 0 {
		return nil, errors.New("manager is required")
	}
	if !setting.Codespace.Enabled {
		return denyPublicEndpoint(gatewayStateUnavailable), nil
	}
	if opts.CodespaceID <= 0 {
		return nil, util.NewInvalidArgumentErrorf("codespace_id must be positive")
	}
	if opts.EndpointID == workspaceEndpointID || !endpointIDPattern.MatchString(opts.EndpointID) {
		return denyPublicEndpoint("invalid_endpoint"), nil
	}
	access, failure, err := loadGatewayRuntimeAccess(ctx, manager.ID, opts.CodespaceID, false)
	if err != nil {
		return nil, err
	}
	if failure != "" {
		if failure == gatewayCodespaceNotRunning {
			failure = gatewayStateUnavailable
		}
		return denyPublicEndpoint(failure), nil
	}
	endpoint, found := access.metadata.endpointByID(opts.EndpointID)
	if !found || !endpoint.Public {
		return denyPublicEndpoint("endpoint_not_public"), nil
	}
	return &codespacev1.ValidatePublicEndpointResponse{
		Outcome: &codespacev1.ValidatePublicEndpointResponse_Allowed{Allowed: &codespacev1.PublicEndpointAllowed{}},
	}, nil
}

func denyPublicEndpoint(category string) *codespacev1.ValidatePublicEndpointResponse {
	return &codespacev1.ValidatePublicEndpointResponse{
		Outcome: &codespacev1.ValidatePublicEndpointResponse_Denied{
			Denied: &codespacev1.FailureDetail{Category: category},
		},
	}
}
