// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"errors"
	"net/http"

	user_model "gitea.dev/models/user"
	module_auth "gitea.dev/modules/auth"
	"gitea.dev/modules/auth/httpauth"
	codespace_service "gitea.dev/services/codespace"
)

// CodespaceTokenMethodName is the constant name of the Codespace Token authentication method.
const CodespaceTokenMethodName = "codespace_token"

// ErrAuthMethodTerminal stops the auth group from trying fallback methods.
var ErrAuthMethodTerminal = errors.New("auth method rejected credential")

// ErrCodespaceTokenForbidden is returned when a valid Codespace Token cannot be used for this request.
var ErrCodespaceTokenForbidden = errors.New("codespace token forbidden")

// IsCodespaceTokenForbidden reports whether an auth error should be returned as authorization failure.
func IsCodespaceTokenForbidden(err error) bool {
	return errors.Is(err, ErrCodespaceTokenForbidden)
}

// CodespaceToken recognizes Codespace Tokens on routes that do not otherwise allow token auth.
type CodespaceToken struct {
	RejectValid bool
}

func (m *CodespaceToken) Name() string {
	return CodespaceTokenMethodName
}

func (m *CodespaceToken) Verify(req *http.Request, w http.ResponseWriter, store DataStore, sess SessionStore) (*user_model.User, error) {
	token := parseCodespaceAuthHeaderToken(req)
	if token == "" {
		return nil, nil //nolint:nilnil // the auth method is not applicable
	}
	codespaceToken, err := codespace_service.ResolveGiteaToken(req.Context(), token)
	if errors.Is(err, codespace_service.ErrResolveGiteaTokenForbidden) || err == nil && m.RejectValid {
		return nil, errors.Join(ErrAuthMethodTerminal, ErrCodespaceTokenForbidden)
	}
	if err != nil {
		// A recognized Codespace credential must not fall through to a broader auth method.
		return nil, errors.Join(ErrAuthMethodTerminal, err)
	}
	data := store.GetData()
	data["LoginMethod"] = CodespaceTokenMethodName
	data["IsApiToken"] = true
	data[module_auth.CodespaceTokenAuthDataKey] = codespaceToken
	return codespaceToken.User, nil
}

func parseCodespaceAuthHeaderToken(req *http.Request) string {
	parsed, ok := httpauth.ParseAuthorizationHeader(req.Header.Get("Authorization"))
	if !ok {
		return ""
	}
	switch {
	case parsed.BearerToken != nil && codespace_service.IsGiteaTokenCandidate(parsed.BearerToken.Token):
		return parsed.BearerToken.Token
	case parsed.BasicAuth != nil:
		username, password := parsed.BasicAuth.Username, parsed.BasicAuth.Password
		if codespace_service.IsGiteaTokenCandidate(password) {
			return password
		}
		if (password == "" || password == "x-oauth-basic") && codespace_service.IsGiteaTokenCandidate(username) {
			return username
		}
	}
	return ""
}

var _ Method = &CodespaceToken{}
