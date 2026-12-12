// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package packages

import (
	"net/http"
	"time"

	auth_model "gitea.dev/models/auth"
	user_model "gitea.dev/models/user"
	auth_module "gitea.dev/modules/auth"

	"github.com/golang-jwt/jwt/v5"
)

type packageClaims struct {
	jwt.RegisteredClaims
	PackageMeta
}
type PackageMeta struct {
	UserID            int64
	Scope             auth_model.AccessTokenScope
	ActionsUserTaskID int64
}

func CreateAuthorizationToken(u *user_model.User, packageScope auth_model.AccessTokenScope) (string, error) {
	actionsUserTaskID, _ := user_model.GetActionsUserTaskID(u)
	claims := packageClaims{
		RegisteredClaims: auth_module.NewRegisteredClaims(24 * time.Hour),
		PackageMeta: PackageMeta{
			UserID:            u.ID,
			Scope:             packageScope,
			ActionsUserTaskID: actionsUserTaskID,
		},
	}
	return auth_module.SignGeneralJWTToken(claims)
}

func ParseAuthorizationRequest(req *http.Request) (*PackageMeta, error) {
	token, err := auth_module.ExtractAuthorizationToken(req)
	if err != nil || token == "" {
		return nil, err //nolint:nilnil // the auth method is not applicable
	}
	return ParseAuthorizationToken(token)
}

func ParseAuthorizationToken(tokenStr string) (*PackageMeta, error) {
	c, err := auth_module.ParseGeneralJWTToken(tokenStr, &packageClaims{})
	if err != nil {
		return nil, err
	}
	return &c.PackageMeta, nil
}
