// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package codespace

import (
	"context"
	"errors"
	"time"

	auth_model "gitea.dev/models/auth"
	codespace_model "gitea.dev/models/codespace"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
)

const (
	gatewayManagerOffline      = "manager_offline"
	gatewayCodespaceNotFound   = "codespace_not_found"
	gatewayManagerMismatch     = "manager_mismatch"
	gatewayCodespaceNotRunning = "codespace_not_running"
	gatewayActiveOperation     = "active_operation"
	gatewayMetadataRebuilding  = "metadata_rebuilding"
	gatewayStateUnavailable    = "state_unavailable"
	gatewayPermissionDenied    = "permission_denied"
	gatewayLoginRestricted     = "login_restricted"
	gatewayInvalidCredentials  = "invalid_credentials"
	gatewayEndpointNotFound    = "endpoint_not_found"
	gatewayVersionExhausted    = "version_exhausted"
)

type gatewayRuntimeAccess struct {
	codespace *codespace_model.Codespace
	metadata  runtimeMetadata
}

func loadGatewayCodespace(ctx context.Context, managerID, codespaceID int64) (*codespace_model.Codespace, string, error) {
	manager, err := loadCodespaceManager(ctx, managerID)
	if err != nil {
		return nil, "", err
	}
	if manager.RuntimeState != codespace_model.ManagerRuntimeStateOnline || isManagerOffline(manager) {
		return nil, gatewayManagerOffline, nil
	}

	codespace := new(codespace_model.Codespace)
	has, err := db.GetEngine(ctx).ID(codespaceID).Omit("secrets_encrypted").Get(codespace)
	if err != nil {
		return nil, "", err
	}
	if !has {
		return nil, gatewayCodespaceNotFound, nil
	}
	if codespace.ManagerID != managerID {
		return nil, gatewayManagerMismatch, nil
	}
	return codespace, "", nil
}

func loadGatewayRuntimeAccess(ctx context.Context, managerID, codespaceID int64, allowQueuedIdleStop bool) (*gatewayRuntimeAccess, string, error) {
	codespace, failure, err := loadGatewayCodespace(ctx, managerID, codespaceID)
	if err != nil || failure != "" {
		return nil, failure, err
	}
	startup := hasActiveStartup(codespace, time.Now().Unix())
	if codespace.Status != codespace_model.StatusRunning && !startup {
		return nil, gatewayCodespaceNotRunning, nil
	}
	if hasActiveOperation(codespace) && !startup && !(allowQueuedIdleStop && isQueuedIdleStop(codespace)) {
		return nil, gatewayActiveOperation, nil
	}

	entry, hasEntry, err := getRuntimeMetadataEntry(codespaceID)
	if err != nil {
		return nil, "", err
	}
	if !hasEntry || !runtimeMetadataReadyForAccess(codespace, entry.Metadata) {
		return nil, gatewayMetadataRebuilding, nil
	}
	return &gatewayRuntimeAccess{codespace: codespace, metadata: entry.Metadata}, "", nil
}

// Private sessions treat a disconnected manager and an operation in progress as temporary unavailability.
func privateGatewayFailure(reason string) string {
	if reason == gatewayManagerOffline || reason == gatewayActiveOperation {
		return gatewayStateUnavailable
	}
	return reason
}

func gatewayUserCanLogIn(ctx context.Context, userID int64) (bool, error) {
	user, err := user_model.GetUserByID(ctx, userID)
	if user_model.IsErrUserNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return codespaceUserCanLogIn(ctx, user)
}

func codespaceUserCanLogIn(ctx context.Context, user *user_model.User) (bool, error) {
	if user == nil || !user.IsActive || user.ProhibitLogin || user.MustChangePassword {
		return false, nil
	}
	if !setting.TwoFactorAuthEnforced {
		return true, nil
	}
	return auth_model.HasTwoFactorOrWebAuthn(ctx, user.ID)
}

var errInteractionVersionExhausted = errors.New("interaction generation exhausted")

func advanceCodespaceInteraction(ctx context.Context, codespace *codespace_model.Codespace, now int64) (int64, error) {
	expected := snapshotCodespaceState(codespace)
	nextGeneration, err := codespace_model.NextVersion(codespace.InteractionGeneration)
	if err != nil {
		return 0, errInteractionVersionExhausted
	}
	codespace.InteractionGeneration = nextGeneration
	codespace.LastActiveUnix = now
	cols := []string{"interaction_generation", "last_active_unix"}
	if isQueuedIdleStop(codespace) {
		// User activity cancels only a queued idle stop; explicit and already-running lifecycle operations retain ownership.
		codespace.UpdatedUnix = now
		clearActiveOperation(codespace)
		cols = append(cols,
			"operation_trigger",
			"operation_created_unix",
			"operation_started_unix",
			"operation_deadline_unix",
			"updated_unix",
		)
	}
	if err := updateCodespaceInteractionIfCurrent(ctx, expected, codespace, cols...); err != nil {
		return 0, err
	}
	return nextGeneration, nil
}
