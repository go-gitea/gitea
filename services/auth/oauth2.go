// Copyright 2014 The Gogs Authors. All rights reserved.
// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	actions_model "gitea.dev/models/actions"
	auth_model "gitea.dev/models/auth"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/auth/httpauth"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/services/actions"
	"gitea.dev/services/oauth2_provider"
)

var _ Method = &OAuth2{}

// GetOAuthAccessTokenScopeAndUserID returns access token scope, user id and the
// grant the token was issued for.
func GetOAuthAccessTokenScopeAndUserID(ctx context.Context, accessToken string) (_ auth_model.AccessTokenScope, userID, grantID int64) {
	var accessTokenScope auth_model.AccessTokenScope
	if !setting.OAuth2.Enabled {
		return accessTokenScope, 0, 0
	}

	// JWT tokens require a ".", if the token isn't like that, return early
	if !strings.Contains(accessToken, ".") {
		return accessTokenScope, 0, 0
	}

	token, err := oauth2_provider.ParseToken(accessToken, oauth2_provider.DefaultSigningKey)
	if err != nil {
		log.Trace("oauth2.ParseToken: %v", err)
		return accessTokenScope, 0, 0
	}
	var grant *auth_model.OAuth2Grant
	if grant, err = auth_model.GetOAuth2GrantByID(ctx, token.GrantID); err != nil || grant == nil {
		return accessTokenScope, 0, 0
	}
	if token.Kind != oauth2_provider.KindAccessToken {
		return accessTokenScope, 0, 0
	}
	if token.ExpiresAt.Before(time.Now()) || token.IssuedAt.After(time.Now()) {
		return accessTokenScope, 0, 0
	}
	accessTokenScope = oauth2_provider.GrantAdditionalScopes(grant.Scope)
	return accessTokenScope, grant.UserID, grant.ID
}

// CheckTaskIsRunning verifies that the TaskID corresponds to a running task
func CheckTaskIsRunning(ctx context.Context, taskID int64) bool {
	// Verify the task exists
	task, err := actions_model.GetTaskByID(ctx, taskID)
	if err != nil {
		return false
	}

	// Verify that it's running
	return task.Status == actions_model.StatusRunning
}

// OAuth2 implements the Auth interface and authenticates requests
// (API requests only) by looking for an OAuth token in query parameters or the
// "Authorization" header.
type OAuth2 struct{}

// Name represents the name of auth method
func (o *OAuth2) Name() string {
	return "oauth2"
}

// parseToken returns the token from request, and a boolean value
// representing whether the token exists or not
func parseToken(req *http.Request) (string, bool) {
	if strings.Contains(req.URL.RawQuery, "token=") {
		// only parse the legacy query parameters if the query parameters contain "token=" (also includes "access_token=")
		queryParams := req.URL.Query()
		if !setting.DisableQueryAuthToken {
			if token := queryParams.Get("token"); token != "" {
				return token, true
			}
			if token := queryParams.Get("access_token"); token != "" {
				return token, true
			}
		} else if queryParams.Get("token") != "" || queryParams.Get("access_token") != "" {
			log.Warn("API token sent in query string but DISABLE_QUERY_AUTH_TOKEN=true")
		}
	}

	// check header token
	if auHead := req.Header.Get("Authorization"); auHead != "" {
		parsed, ok := httpauth.ParseAuthorizationHeader(auHead)
		if ok && parsed.BearerToken != nil {
			return parsed.BearerToken.Token, true
		}
	}
	return "", false
}

func userFromOAuthAccessToken(ctx context.Context, accessToken string) (*user_model.User, bool, error) {
	accessTokenScope, uid, grantID := GetOAuthAccessTokenScopeAndUserID(ctx, accessToken)
	if uid == 0 {
		return nil, false, nil
	}
	u, err := user_model.GetUserByID(ctx, uid)
	if err != nil {
		return nil, true, err
	}
	if !u.IsIndividual() {
		return nil, true, nil
	}
	u.ExtDoerData = user_model.NewTokenExtDoerData(user_model.CredentialOAuth2Grant, grantID, accessTokenScope)
	return u, true, nil
}

func userFromAccessToken(ctx context.Context, token *auth_model.AccessToken) (*user_model.User, error) {
	u, err := user_model.GetUserByID(ctx, token.UID)
	if err != nil {
		return nil, err
	}
	if err = auth_model.TouchAccessToken(ctx, token); err != nil {
		log.Error("TouchAccessToken: %v", err)
	}
	u.ExtDoerData = user_model.NewTokenExtDoerData(user_model.CredentialAccessToken, token.ID, token.Scope)
	return u, nil
}

// userFromToken returns the user corresponding to the OAuth token.
func (o *OAuth2) userFromToken(ctx context.Context, tokenSHA string) (*user_model.User, error) {
	// Let's see if token is valid.
	if strings.Contains(tokenSHA, ".") {
		// First attempt to decode an actions JWT, returning the actions user
		if taskID, err := actions.TokenToTaskID(tokenSHA); err == nil {
			if CheckTaskIsRunning(ctx, taskID) {
				return user_model.NewActionsUserWithTaskID(taskID), nil
			}
		}

		// Otherwise, check if this is an OAuth access token
		u, matched, err := userFromOAuthAccessToken(ctx, tokenSHA)
		if !matched {
			return nil, user_model.ErrUserNotExist{UID: 0}
		}
		return u, err
	}
	t, err := auth_model.GetAccessTokenBySHA(ctx, tokenSHA)
	if err != nil {
		if errors.Is(err, util.ErrNotExist) {
			// check task token
			if task, err := actions_model.GetRunningTaskByToken(ctx, tokenSHA); err == nil {
				log.Trace("Basic Authorization: Valid AccessToken for task[%d]", task.ID)
				return user_model.NewActionsUserWithTaskID(task.ID), nil
			}
		}
		return nil, err
	}

	return userFromAccessToken(ctx, t)
}

// Verify extracts the user ID from the OAuth token in the query parameters
// or the "Authorization" header and returns the corresponding user object for that ID.
// If verification is successful returns an existing user object.
// Returns nil if verification fails.
func (o *OAuth2) Verify(req *http.Request, w http.ResponseWriter, _ DataStore, sess SessionStore) (*user_model.User, error) {
	token, ok := parseToken(req)
	if !ok {
		return nil, nil //nolint:nilnil // the auth method is not applicable
	}

	user, err := o.userFromToken(req.Context(), token)
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		log.Error("userFromToken: %v", err) // the callers might ignore the error, so log it here
	}
	return user, err
}
