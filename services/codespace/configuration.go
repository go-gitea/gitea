// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package codespace

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	codespace_model "gitea.dev/models/codespace"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
)

const (
	managerOfflineTimeout          = 2 * time.Minute
	managerHeartbeatInterval       = 30 * time.Second
	runtimeMetadataRefreshInterval = 30 * time.Second
	runtimeMetadataMaxAge          = 4 * time.Minute
	openTokenExpire                = 60 * time.Second
	runtimeMetadataMaxSize         = 256 * 1024
	devContainerConfigMaxSize      = 64 * 1024
)

// Init validates Codespace runtime entrypoint configuration during web startup.
func Init(ctx context.Context) error {
	if !setting.Codespace.Enabled {
		return nil
	}
	if err := validateCodespaceConfig(); err != nil {
		return err
	}
	if _, err := resolveGitTransports(); err != nil {
		return err
	}
	cacheShared := setting.CacheService.Adapter == "redis" || setting.CacheService.Adapter == "memcache"
	lockShared := setting.GlobalLock.ServiceType == "redis"
	if cacheShared != lockShared {
		log.Warn("Codespace runtime metadata uses both [cache] and [global_lock]; configure both as shared services when Gitea runs in multiple processes")
	}
	return WarnManagerGatewayAddressConflicts(ctx)
}

func validateCodespaceConfig() error {
	cfg := setting.Codespace
	if cfg.OperationMaxDuration <= 0 || cfg.OperationMaxDuration%time.Second != 0 {
		return errors.New("[codespace] OPERATION_MAX_DURATION must be a positive whole number of seconds")
	}
	for _, timeout := range []time.Duration{cfg.AutoStopMinTimeout, cfg.AutoStopDefaultTimeout, cfg.AutoStopMaxTimeout} {
		if timeout <= 0 || timeout%time.Second != 0 {
			return errors.New("[codespace] AUTO_STOP timeouts must be positive whole seconds")
		}
	}
	if cfg.AutoStopMinTimeout > cfg.AutoStopDefaultTimeout || cfg.AutoStopDefaultTimeout > cfg.AutoStopMaxTimeout {
		return errors.New("[codespace] AUTO_STOP_MIN_TIMEOUT <= AUTO_STOP_DEFAULT_TIMEOUT <= AUTO_STOP_MAX_TIMEOUT is required")
	}
	if minimum := max(LogReadMaxBytes, codespaceLogInternalSummaryReserve); cfg.LogMaxSize <= minimum {
		return fmt.Errorf("[codespace] LOG_MAX_SIZE must be greater than %d bytes", minimum)
	}
	return nil
}

type gitTransports struct {
	preferred     string
	httpEnabled   bool
	sshKnownHosts []string
}

// Only the preferred protocol is required. Advertise SSH only with trusted host keys.
func resolveGitTransports() (*gitTransports, error) {
	protocol := strings.ToLower(strings.TrimSpace(setting.Codespace.GitProtocol))
	switch protocol {
	case "":
		protocol = codespace_model.GitProtocolHTTP
	case codespace_model.GitProtocolHTTP, codespace_model.GitProtocolSSH:
	default:
		return nil, fmt.Errorf("invalid codespace git protocol %q", setting.Codespace.GitProtocol)
	}
	const httpDisabled = "[repository] DISABLE_HTTP_GIT=true"
	httpEnabled := !setting.Repository.DisableHTTPGit
	knownHosts, sshErr := gitSSHKnownHostsLines()
	switch {
	case !httpEnabled && sshErr != nil:
		return nil, fmt.Errorf("codespace git transport unavailable: http: %s; ssh: %w", httpDisabled, sshErr)
	case protocol == codespace_model.GitProtocolHTTP && !httpEnabled:
		return nil, fmt.Errorf("codespace git transport unavailable: http: %s", httpDisabled)
	case protocol == codespace_model.GitProtocolSSH && sshErr != nil:
		return nil, fmt.Errorf("codespace git transport unavailable: ssh: %w", sshErr)
	}
	return &gitTransports{preferred: protocol, httpEnabled: httpEnabled, sshKnownHosts: knownHosts}, nil
}

// ManagerServiceTimings returns server-selected ManagerService control values.
func ManagerServiceTimings() (heartbeatMillis, metadataRefreshMillis int64, giteaWebURL string) {
	return managerHeartbeatInterval.Milliseconds(),
		runtimeMetadataRefreshInterval.Milliseconds(),
		setting.AppURL
}
