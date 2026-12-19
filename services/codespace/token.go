// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package codespace

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	auth_model "gitea.dev/models/auth"
	codespace_model "gitea.dev/models/codespace"
	"gitea.dev/models/db"
	perm_model "gitea.dev/models/perm"
	unit_model "gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/globallock"
	secret_module "gitea.dev/modules/secret"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	asymkey_service "gitea.dev/services/asymkey"
)

const (
	codespaceTokenPrefix                             = "gcs_"
	giteaTokenScope      auth_model.AccessTokenScope = "write:issue,write:repository,read:user"
)

var (
	// ErrRequestRuntimeAccessNotFound is returned when the Codespace no longer exists.
	ErrRequestRuntimeAccessNotFound = errors.New("codespace not found")
	// ErrRequestRuntimeAccessManagerMismatch is returned when the Codespace is bound to another Manager.
	ErrRequestRuntimeAccessManagerMismatch = errors.New("codespace belongs to another manager")
	// ErrRequestRuntimeAccessStateUnavailable is returned when the lifecycle state cannot receive runtime access material.
	ErrRequestRuntimeAccessStateUnavailable = errors.New("codespace state does not allow requesting runtime access")
	// ErrRequestRuntimeAccessManagerOffline is returned when the authenticated Manager is not usable.
	ErrRequestRuntimeAccessManagerOffline = errors.New("manager is not online")
	// ErrRequestRuntimeAccessUserNotFound is returned when the Codespace creator row is missing.
	ErrRequestRuntimeAccessUserNotFound = errors.New("codespace user not found")
	// ErrResolveGiteaTokenRejected is returned when the Codespace Token is malformed or not current.
	ErrResolveGiteaTokenRejected = errors.New("codespace gitea token rejected")
	// ErrResolveGiteaTokenForbidden is returned when a current Codespace Token cannot be used now.
	ErrResolveGiteaTokenForbidden = errors.New("codespace gitea token forbidden")
)

// RequestRuntimeAccessOptions identifies the Codespace operation preparing runtime access.
type RequestRuntimeAccessOptions struct {
	CodespaceID       int64
	OperationRVersion int64
	GitSSHPublicKey   []byte
}

// RequestRuntimeAccessResult contains the short-lived runtime inputs returned to a Manager.
type RequestRuntimeAccessResult struct {
	Token            string
	ServerURL        string
	Secrets          []RuntimeSecret
	GitSSHKnownHosts []string
}

// GiteaTokenAuthSnapshot contains the current Codespace Token authentication result for one request.
type GiteaTokenAuthSnapshot struct {
	User                  *user_model.User
	CodespaceID           int64
	RepoID                int64
	RepositoryPermissions map[int64]map[unit_model.Type]perm_model.AccessMode
}

// CodespaceTokenAllowsRepository reports whether the Codespace authorization snapshot includes a repository unit permission.
func (s *GiteaTokenAuthSnapshot) CodespaceTokenAllowsRepository(repoID int64, unitType unit_model.Type, mode perm_model.AccessMode) bool {
	if s == nil || repoID <= 0 || mode < perm_model.AccessModeRead || mode > perm_model.AccessModeWrite {
		return false
	}
	if repoID == s.RepoID {
		return true
	}
	return s.RepositoryPermissions[repoID][unitType] >= mode
}

// CodespaceTokenAllowsAnyRepository reports whether the snapshot has any authenticated access to a repository.
func (s *GiteaTokenAuthSnapshot) CodespaceTokenAllowsAnyRepository(repoID int64) bool {
	if s == nil || repoID <= 0 {
		return false
	}
	return repoID == s.RepoID || len(s.RepositoryPermissions[repoID]) > 0
}

type giteaTokenAuthCandidate struct {
	Token     *codespace_model.GiteaToken `xorm:"extends"`
	Codespace *codespace_model.Codespace  `xorm:"extends"`
	User      *user_model.User            `xorm:"extends"`
}

// RequestRuntimeAccess returns the current token, instance secrets, and Git SSH trust material.
func RequestRuntimeAccess(ctx context.Context, manager *codespace_model.Manager, opts RequestRuntimeAccessOptions) (*RequestRuntimeAccessResult, error) {
	if !setting.Codespace.Enabled {
		return nil, ErrRequestRuntimeAccessStateUnavailable
	}
	if manager == nil || manager.ID <= 0 {
		return nil, errors.New("manager is required")
	}
	if opts.CodespaceID <= 0 {
		return nil, util.NewInvalidArgumentErrorf("codespace_id must be positive")
	}
	if opts.OperationRVersion <= 0 {
		return nil, util.NewInvalidArgumentErrorf("operation_rversion must be positive")
	}

	transports, err := resolveGitTransports()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRequestRuntimeAccessStateUnavailable, err)
	}
	result, err := issueRuntimeCredentials(ctx, manager.ID, opts)
	if err != nil {
		return nil, err
	}
	if err := asymkey_service.RewriteAllPublicKeys(ctx); err != nil {
		return nil, fmt.Errorf("%w: rewrite authorized keys: %v", ErrRuntimeGitSSHKeyIntegrity, err)
	}
	result.ServerURL = setting.AppURL
	result.GitSSHKnownHosts = transports.sshKnownHosts
	return result, nil
}

// Commit the token and the key binding together so a rejected key can't leave a usable token.
func issueRuntimeCredentials(ctx context.Context, managerID int64, opts RequestRuntimeAccessOptions) (*RequestRuntimeAccessResult, error) {
	release, err := globallock.Lock(ctx, fmt.Sprintf("codespace_runtime_access_%d", opts.CodespaceID))
	if err != nil {
		return nil, err
	}
	defer release()

	return db.WithTx2(ctx, func(ctx context.Context) (*RequestRuntimeAccessResult, error) {
		codespace, err := loadRuntimeAccessCodespace(ctx, managerID, opts)
		if err != nil {
			return nil, err
		}
		user, err := user_model.GetUserByID(ctx, codespace.UserID)
		if user_model.IsErrUserNotExist(err) {
			return nil, ErrRequestRuntimeAccessUserNotFound
		}
		if err != nil {
			return nil, err
		}
		key, err := normalizeGitSSHPublicKey(opts.GitSSHPublicKey)
		if err != nil {
			return nil, err
		}
		allowed, err := codespaceUserCanLogIn(ctx, user)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, ErrRuntimeGitSSHKeyLoginRestricted
		}
		secrets, err := decryptCodespaceSecrets(codespace)
		if err != nil {
			return nil, err
		}
		if err := ensureGitSSHKeyBinding(ctx, codespace, key); err != nil {
			return nil, err
		}
		token, err := getOrCreateGiteaToken(ctx, codespace.ID)
		if err != nil {
			return nil, err
		}
		return &RequestRuntimeAccessResult{Token: token, Secrets: secrets}, nil
	})
}

func loadRuntimeAccessCodespace(ctx context.Context, managerID int64, opts RequestRuntimeAccessOptions) (*codespace_model.Codespace, error) {
	allowed, err := currentManagerAllowsOnlineOrRecovering(ctx, managerID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrRequestRuntimeAccessManagerOffline
	}
	codespace := new(codespace_model.Codespace)
	has, err := db.GetEngine(ctx).ID(opts.CodespaceID).Get(codespace)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, ErrRequestRuntimeAccessNotFound
	}
	if codespace.ManagerID != managerID {
		return nil, ErrRequestRuntimeAccessManagerMismatch
	}
	running := codespace.Status == codespace_model.StatusRunning && !hasActiveOperation(codespace)
	if codespace.OperationRVersion != opts.OperationRVersion || (!running && !hasActiveStartup(codespace, time.Now().Unix())) {
		return nil, ErrRequestRuntimeAccessStateUnavailable
	}
	return codespace, nil
}

// ResolveGiteaToken authenticates a plaintext Codespace Token and returns the request snapshot.
func ResolveGiteaToken(ctx context.Context, token string) (*GiteaTokenAuthSnapshot, error) {
	if !isGiteaTokenPlaintext(token) {
		return nil, ErrResolveGiteaTokenRejected
	}
	if !setting.Codespace.Enabled {
		return nil, fmt.Errorf("%w: state_unavailable", ErrResolveGiteaTokenForbidden)
	}

	candidates, err := findGiteaTokenAuthCandidates(ctx, token[len(token)-8:])
	if err != nil {
		return nil, err
	}
	for _, candidate := range candidates {
		if !verifyCodespaceGiteaToken(candidate.Token, token) {
			continue
		}
		codespace := candidate.Codespace
		if codespace == nil {
			return nil, ErrResolveGiteaTokenRejected
		}
		if !gitAccessAllowed(codespace, time.Now().Unix()) {
			return nil, fmt.Errorf("%w: codespace_not_running", ErrResolveGiteaTokenForbidden)
		}
		user := candidate.User
		if user == nil || user.ID == 0 {
			return nil, ErrResolveGiteaTokenRejected
		}
		allowed, err := codespaceUserCanLogIn(ctx, user)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, fmt.Errorf("%w: login_restricted", ErrResolveGiteaTokenForbidden)
		}
		scope, err := giteaTokenScope.Normalize()
		if err != nil {
			return nil, err
		}
		permissions, err := loadTokenRepositoryPermissions(ctx, codespace)
		if err != nil {
			return nil, err
		}
		user.ExtDoerData = user_model.NewTokenExtDoerData("codespace", codespace.ID, scope)
		return &GiteaTokenAuthSnapshot{
			User:                  user,
			CodespaceID:           codespace.ID,
			RepoID:                codespace.RepoID,
			RepositoryPermissions: permissions,
		}, nil
	}
	return nil, ErrResolveGiteaTokenRejected
}

func loadTokenRepositoryPermissions(ctx context.Context, codespace *codespace_model.Codespace) (map[int64]map[unit_model.Type]perm_model.AccessMode, error) {
	permissions := make(map[int64]map[unit_model.Type]perm_model.AccessMode)
	if codespace.PermissionAuthorizationID == 0 {
		return permissions, nil
	}
	var rules []*codespace_model.PermissionRepository
	if err := db.GetEngine(ctx).In("authorization_id", activePermissionAuthorization(codespace)).Find(&rules); err != nil {
		return nil, err
	}
	for _, rule := range rules {
		if rule.GrantedMode < perm_model.AccessModeRead || rule.GrantedMode > perm_model.AccessModeWrite {
			continue
		}
		if permissions[rule.TargetRepoID] == nil {
			permissions[rule.TargetRepoID] = make(map[unit_model.Type]perm_model.AccessMode)
		}
		permissions[rule.TargetRepoID][rule.UnitType] = rule.GrantedMode
	}
	return permissions, nil
}

func findGiteaTokenAuthCandidates(ctx context.Context, tokenLastEight string) ([]*giteaTokenAuthCandidate, error) {
	var candidates []*giteaTokenAuthCandidate
	err := db.GetEngine(ctx).
		Table("codespace_gitea_token").
		Select("codespace_gitea_token.codespace_id, codespace_gitea_token.token_hash, codespace_gitea_token.token_salt, codespace_gitea_token.token_last_eight, "+codespaceStateColumns+", `user`.*").
		Where("codespace_gitea_token.token_last_eight = ?", tokenLastEight).
		Join("INNER", "codespace", "codespace.id = codespace_gitea_token.codespace_id").
		Join("INNER", "`user`", "`user`.id = codespace.user_id").
		Limit(20).
		Find(&candidates)
	return candidates, err
}

// A damaged row still exists, but only credential issuance may replace it.
func readCurrentGiteaToken(ctx context.Context, codespaceID int64) (token string, found bool, err error) {
	row := new(codespace_model.GiteaToken)
	found, err = db.GetEngine(ctx).ID(codespaceID).Get(row)
	if err != nil || !found {
		return "", false, err
	}
	token, err = secret_module.DecryptSecret(setting.SecretKey, row.TokenEncrypted)
	if err != nil || !verifyCodespaceGiteaToken(row, token) {
		return "", true, nil
	}
	return token, true, nil
}

func getOrCreateGiteaToken(ctx context.Context, codespaceID int64) (string, error) {
	token, found, err := readCurrentGiteaToken(ctx, codespaceID)
	if err != nil || token != "" {
		return token, err
	}
	if found {
		if _, err := db.GetEngine(ctx).ID(codespaceID).Delete(new(codespace_model.GiteaToken)); err != nil {
			return "", err
		}
	}
	return insertNewGiteaToken(ctx, codespaceID)
}

func insertNewGiteaToken(ctx context.Context, codespaceID int64) (string, error) {
	token := codespaceTokenPrefix + hex.EncodeToString(util.CryptoRandomBytes(32))
	salt := util.CryptoRandomString(10)
	encrypted, err := secret_module.EncryptSecret(setting.SecretKey, token)
	if err != nil {
		return "", err
	}
	row := &codespace_model.GiteaToken{
		CodespaceID:    codespaceID,
		TokenHash:      auth_model.HashToken(token, salt),
		TokenSalt:      salt,
		TokenLastEight: token[len(token)-8:],
		TokenEncrypted: encrypted,
	}
	if _, err := db.GetEngine(ctx).Insert(row); err != nil {
		return "", err
	}
	return token, nil
}

func verifyCodespaceGiteaToken(row *codespace_model.GiteaToken, token string) bool {
	if row == nil || row.TokenHash == "" || row.TokenSalt == "" {
		return false
	}
	if !isGiteaTokenPlaintext(token) || row.TokenLastEight != token[len(token)-8:] {
		return false
	}
	hash := auth_model.HashToken(token, row.TokenSalt)
	return subtle.ConstantTimeCompare([]byte(row.TokenHash), []byte(hash)) == 1
}

func isGiteaTokenPlaintext(token string) bool {
	raw, ok := strings.CutPrefix(token, codespaceTokenPrefix)
	if !ok || len(raw) != 64 {
		return false
	}
	_, err := hex.DecodeString(raw)
	return err == nil
}

// IsGiteaTokenCandidate reports whether token uses the Codespace Token prefix.
func IsGiteaTokenCandidate(token string) bool {
	return strings.HasPrefix(token, codespaceTokenPrefix)
}
