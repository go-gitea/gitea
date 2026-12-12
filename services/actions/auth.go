// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	auth_module "gitea.dev/modules/auth"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"

	"github.com/golang-jwt/jwt/v5"
)

const idTokenRequestScope = "Actions.IDTokenRequest" // separate from the runtime token, which runners also send to cache servers

type actionsClaims struct {
	jwt.RegisteredClaims
	Scp    string `json:"scp"`
	TaskID int64
	RunID  int64
	JobID  int64
	Ac     string `json:"ac"`
}

type actionsCacheScope struct {
	Scope      string
	Permission actionsCachePermission
}

type actionsCachePermission int

const (
	actionsCachePermissionRead = 1 << iota
	actionsCachePermissionWrite
)

func CreateAuthorizationToken(taskID, runID, jobID int64) (string, error) {
	ac, err := json.Marshal(&[]actionsCacheScope{
		{
			Scope:      "",
			Permission: actionsCachePermissionWrite,
		},
	})
	if err != nil {
		return "", err
	}

	return signActionsClaims(actionsClaims{
		Scp:    fmt.Sprintf("Actions.Results:%d:%d", runID, jobID),
		Ac:     string(ac),
		TaskID: taskID,
		RunID:  runID,
		JobID:  jobID,
	})
}

func signActionsClaims(claims actionsClaims) (string, error) {
	claims.RegisteredClaims = auth_module.NewRegisteredClaims(1*time.Hour + setting.Actions.EndlessTaskTimeout)
	return auth_module.SignGeneralJWTToken(claims)
}

func ParseAuthorizationToken(req *http.Request) (int64, error) {
	token, err := auth_module.ExtractAuthorizationToken(req)
	if err != nil || token == "" {
		return 0, err
	}
	return TokenToTaskID(token)
}

// TokenToTaskID returns the TaskID associated with the provided JWT token
func TokenToTaskID(token string) (int64, error) {
	return taskIDFromToken(token, false)
}

func taskIDFromToken(token string, idTokenRequest bool) (int64, error) {
	claims, err := auth_module.ParseGeneralJWTToken(token, &actionsClaims{})
	if err != nil {
		return 0, err
	}
	if (claims.Scp == idTokenRequestScope) != idTokenRequest {
		return 0, errors.New("unexpected token scope")
	}

	return claims.TaskID, nil
}
