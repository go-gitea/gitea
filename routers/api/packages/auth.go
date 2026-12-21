// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package packages

import (
	"errors"
	"fmt"
	"net/http"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/services/auth"
	"gitea.dev/services/packages"
)

var _ auth.Method = &Auth{}

var errPackageAuthUserLookup = errors.New("load package token user")

// Auth is for conan and container
type Auth struct {
	AllowGhostUser bool
}

func (a *Auth) Name() string {
	return "packages"
}

// Verify extracts the user from the Bearer token
func (a *Auth) Verify(req *http.Request, w http.ResponseWriter, _ auth.DataStore, sess auth.SessionStore) (*user_model.User, error) {
	packageMeta, err := packages.ParseAuthorizationRequest(req)
	if err != nil {
		log.Trace("ParseAuthorizationToken: %v", err)
		return nil, err
	}

	if packageMeta == nil || packageMeta.UserID == 0 {
		return nil, nil //nolint:nilnil // the auth method is not applicable
	}

	var u *user_model.User
	switch packageMeta.UserID {
	case user_model.GhostUserID:
		if !a.AllowGhostUser {
			return nil, nil //nolint:nilnil // the auth method is not applicable
		}
		u = user_model.NewGhostUser()
	case user_model.ActionsUserID:
		u = user_model.NewActionsUserWithTaskID(packageMeta.ActionsUserTaskID)
	default:
		u, err = user_model.GetUserByID(req.Context(), packageMeta.UserID)
		if err != nil {
			if !user_model.IsErrUserNotExist(err) {
				err = fmt.Errorf("%w: %w", errPackageAuthUserLookup, err)
			}
			return nil, err
		}
		if packageMeta.Scope != "" {
			u.ExtDoerData = user_model.NewTokenExtDoerData("", 0, packageMeta.Scope)
		}
	}
	return u, nil
}
