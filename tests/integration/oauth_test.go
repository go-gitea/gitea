// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	asymkey_model "gitea.dev/models/asymkey"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/routers/web/auth"
	"gitea.dev/services/auth/source/oauth2"
	"gitea.dev/services/context"
	"gitea.dev/services/oauth2_provider"
	"gitea.dev/tests"

	"github.com/PuerkitoBio/goquery"
	jwt "github.com/golang-jwt/jwt/v5"
	"github.com/markbates/goth"
	"github.com/markbates/goth/gothic"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOAuth2AvatarFromPicture(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&setting.OAuth2Client.UpdateAvatar, true)()
	// the SSRF-protected avatar client blocks loopback by default; allow the loopback mock server here
	defer test.MockVariableValue(&setting.Security.AllowedHostList, "loopback,external")()

	mockServer := createOAuth2MockProvider()
	defer mockServer.Close()
	addOAuth2Source(t, "test-oidc-avatar", oauth2.Source{
		Provider:                      "openidConnect",
		ClientID:                      "test-client-id",
		OpenIDConnectAutoDiscoveryURL: mockServer.URL + "/.well-known/openid-configuration",
	})
	authSource, err := auth_model.GetActiveOAuth2SourceByAuthName(t.Context(), "test-oidc-avatar")
	require.NoError(t, err)
	oauth2Source, ok := authSource.Cfg.(*oauth2.Source)
	require.True(t, ok)
	providerName := oauth2Source.Provider

	t.Run("AutoRegister", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2Client.Username, "")()
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true)()
		defer test.MockVariableValue(&gothic.CompleteUserAuth, func(res http.ResponseWriter, req *http.Request) (goth.User, error) {
			return goth.User{
				Provider:  providerName,
				UserID:    "oidc-user-ua-pic",
				Email:     "oidc-user-ua-pic@example.com",
				Name:      "OIDC UA Pic",
				AvatarURL: mockServer.URL + "/avatar.png",
			}, nil
		})()

		req := NewRequest(t, "GET", "/user/oauth2/test-oidc-avatar/callback?code=XYZ&state=XYZ")
		emptyTestSession(t).MakeRequest(t, req, http.StatusSeeOther)

		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{LoginName: "oidc-user-ua-pic"})
		assert.True(t, user.UseCustomAvatar, "avatar must sync (requires Gitea UA)")
		assert.NotEmpty(t, user.Avatar)
	})

	t.Run("LinkAccountRegister", func(t *testing.T) {
		const newUserName = "oidc-link-register"
		defer web.RouteMockReset()
		web.RouteMock(web.MockAfterMiddlewares, func(ctx *context.Context) {
			require.NoError(t, auth.Oauth2SetLinkAccountData(ctx, auth.LinkAccountData{
				AuthSourceID: authSource.ID,
				GothUser: goth.User{
					Provider:  providerName,
					UserID:    "oidc-link-register-sub",
					Email:     "oidc-link-register-a@example.com",
					Name:      "OIDC Link Register",
					AvatarURL: mockServer.URL + "/avatar.png",
				},
			}))
		})

		req := NewRequestWithValues(t, "POST", "/user/link_account_signup", map[string]string{
			"user_name": newUserName,
			"email":     "oidc-link-register-b@example.com",
			"password":  "AVeryStrongPassword!1",
			"retype":    "AVeryStrongPassword!1",
		})
		emptyTestSession(t).MakeRequest(t, req, http.StatusSeeOther)

		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: newUserName})
		require.Equal(t, auth_model.OAuth2, user.LoginType)
		assert.True(t, user.UseCustomAvatar, "register-link flow must sync avatar from `picture` claim")
		assert.NotEmpty(t, user.Avatar)
	})
}

func TestOAuth2LinkAccountSignupAutoLinking(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto)()
	defer test.MockVariableValue(&setting.Service.RequireExternalRegistrationPassword, false)()

	addOAuth2Source(t, "test-link-signup", oauth2.Source{})
	authSource, err := auth_model.GetActiveOAuth2SourceByAuthName(t.Context(), "test-link-signup")
	require.NoError(t, err)

	signUp := func(t *testing.T, gothUser goth.User, userName, email string, expectedStatus int) (*TestSession, *httptest.ResponseRecorder) {
		defer web.RouteMockReset()
		web.RouteMock(web.MockAfterMiddlewares, func(ctx *context.Context) {
			require.NoError(t, auth.Oauth2SetLinkAccountData(ctx, auth.LinkAccountData{AuthSourceID: authSource.ID, GothUser: gothUser}))
		})
		session := emptyTestSession(t)
		req := NewRequestWithValues(t, "POST", "/user/link_account_signup", map[string]string{
			"user_name": userName,
			"email":     email,
		})
		return session, session.MakeRequest(t, req, expectedStatus)
	}

	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	for _, form := range []struct{ name, userName, email, errMsg string }{
		{"FormNamesOtherUser", user2.Name, "new-user@example.com", "The username is already taken."},
		{"FormUsesOtherUsersEmail", "new-user", user2.Email, "The email address is already used."},
	} {
		t.Run(form.name, func(t *testing.T) {
			gothUser := goth.User{UserID: form.name, Email: "external@example.com"}
			_, resp := signUp(t, gothUser, form.userName, form.email, http.StatusOK)
			assert.Contains(t, resp.Body.String(), form.errMsg)
			unittest.AssertNotExistsBean(t, &user_model.ExternalLoginUser{ExternalID: gothUser.UserID}, unittest.OrderBy("external_id"))
		})
	}

	t.Run("ExternalIdentityMatchesUser", func(t *testing.T) {
		gothUser := goth.User{UserID: "user2-sub", Email: user2.Email}
		session, _ := signUp(t, gothUser, user2.Name, user2.Email, http.StatusSeeOther)
		unittest.AssertExistsAndLoadBean(t, &user_model.ExternalLoginUser{ExternalID: gothUser.UserID, UserID: user2.ID}, unittest.OrderBy("external_id"))
		session.MakeRequest(t, NewRequest(t, "GET", "/user/settings"), http.StatusOK)
	})
}

func testOAuth2PrepareTestCode(t *testing.T) {
	require.NoError(t, db.TruncateBeans(t.Context(), &auth_model.OAuth2AuthorizationCode{}))
	err := db.Insert(t.Context(), &auth_model.OAuth2AuthorizationCode{
		GrantID:             1,
		Code:                "authcode",
		CodeChallenge:       "CjvyTLSdR47G5zYenDA-eDWW4lRrO8yvjcWwbD_deOg", // Code Verifier: N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt
		CodeChallengeMethod: "S256",
		RedirectURI:         "https://example.com",
		ValidUntil:          timeutil.TimeStampNow() + 86400,
	}, &auth_model.OAuth2AuthorizationCode{
		GrantID:             4,
		Code:                "authcodepublic",
		CodeChallenge:       "CjvyTLSdR47G5zYenDA-eDWW4lRrO8yvjcWwbD_deOg", //# Code Verifier: N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt
		CodeChallengeMethod: "S256",
		RedirectURI:         "http://127.0.0.1/",
		ValidUntil:          timeutil.TimeStampNow() + 86400,
	})
	require.NoError(t, err)
}

func createOAuthTestApplication(t *testing.T, userName, name string, redirectURIs []string) *api.OAuth2Application {
	t.Helper()
	req := NewRequestWithJSON(t, "POST", "/api/v1/user/applications/oauth2", &api.CreateOAuth2ApplicationOptions{
		Name:               name,
		RedirectURIs:       redirectURIs,
		ConfidentialClient: true,
	}).AddBasicAuth(userName)
	resp := MakeRequest(t, req, http.StatusCreated)
	created := DecodeJSON(t, resp, &api.OAuth2Application{})
	require.NotEmpty(t, created.ClientID)
	require.NotEmpty(t, created.ClientSecret)
	return created
}

func issueOAuthAuthorizationCode(t *testing.T, user *user_model.User, app *api.OAuth2Application, redirectURI, scope string) (string, string) {
	t.Helper()

	grant := &auth_model.OAuth2Grant{
		ApplicationID: app.ID,
		UserID:        user.ID,
		Scope:         scope,
	}
	require.NoError(t, db.Insert(t.Context(), grant))

	verifier := "phase3-verifier-" + util.FastCryptoRandomHex(12)
	challengeBytes := sha256.Sum256([]byte(verifier))
	code := "phase3-code-" + util.FastCryptoRandomHex(10)

	require.NoError(t, db.Insert(t.Context(), &auth_model.OAuth2AuthorizationCode{
		GrantID:             grant.ID,
		Code:                code,
		CodeChallenge:       base64.RawURLEncoding.EncodeToString(challengeBytes[:]),
		CodeChallengeMethod: "S256",
		RedirectURI:         redirectURI,
		ValidUntil:          timeutil.TimeStampNow() + 86400,
	}))

	return code, verifier
}

func TestOAuth2(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// TestOAuthUserInfoTokenScope verifies the OIDC userinfo endpoint enforces the
	// read:user token scope, so a restrictively-scoped token cannot read identity claims.
	t.Run("UserInfoTokenScope", func(t *testing.T) {
		// a token without the user scope must be rejected
		miscToken := getUserToken(t, "user2", auth_model.AccessTokenScopeReadMisc)
		req := NewRequest(t, "GET", "/login/oauth/userinfo")
		req.SetHeader("Authorization", "Bearer "+miscToken)
		MakeRequest(t, req, http.StatusForbidden)

		// a token with read:user is allowed and returns the identity claims
		userToken := getUserToken(t, "user2", auth_model.AccessTokenScopeReadUser)
		req = NewRequest(t, "GET", "/login/oauth/userinfo")
		req.SetHeader("Authorization", "Bearer "+userToken)
		resp := MakeRequest(t, req, http.StatusOK)
		assert.Contains(t, resp.Body.String(), "user2@example.com")

		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		for _, tc := range []struct {
			scope, wantScope string
			status           int
		}{
			{"invalid:scope", "no-token-scope", http.StatusForbidden},
			{"openid invalid:scope", "openid no-token-scope", http.StatusForbidden},
			{"no-token-scope", "no-token-scope", http.StatusForbidden},
			{"openid read:user invalid:scope", "openid read:user", http.StatusOK},
		} {
			t.Run(tc.scope, func(t *testing.T) {
				response := issueOAuthAccessTokenResponseForScope(t, user, tc.scope)
				assert.Equal(t, tc.wantScope, response.Scope)
				req := NewRequest(t, "GET", "/login/oauth/userinfo")
				req.SetHeader("Authorization", "Bearer "+response.AccessToken)
				MakeRequest(t, req, tc.status)
			})
		}
	})

	t.Run("Provider", func(t *testing.T) {
		t.Run("AuthorizeNoClientID", testAuthorizeNoClientID)
		t.Run("AuthorizeUnregisteredRedirect", testAuthorizeUnregisteredRedirect)
		t.Run("AuthorizeUnsupportedResponseType", testAuthorizeUnsupportedResponseType)
		t.Run("AuthorizeUnsupportedResponseTypeIDToken", testAuthorizeUnsupportedResponseTypeIDToken)
		t.Run("AuthorizeUnsupportedCodeChallengeMethod", testAuthorizeUnsupportedCodeChallengeMethod)
		t.Run("AuthorizeLoginRedirect", testAuthorizeLoginRedirect)
		t.Run("AuthorizeShow", testAuthorizeShow)
		t.Run("AuthorizeGrantS256RequiresVerifier", testAuthorizeGrantS256RequiresVerifier)
		t.Run("AuthorizeRedirectWithExistingGrant", testAuthorizeRedirectWithExistingGrant)
		t.Run("AuthorizePKCERequiredForPublicClient", testAuthorizePKCERequiredForPublicClient)
		t.Run("AccessTokenExchange", testAccessTokenExchange)
		t.Run("AccessTokenExchangeRedirectURIMismatch", testAccessTokenExchangeRedirectURIMismatch)
		t.Run("AccessTokenExchangeWithPublicClient", testAccessTokenExchangeWithPublicClient)
		t.Run("AccessTokenExchangeJSON", testAccessTokenExchangeJSON)
		t.Run("AccessTokenExchangeWithoutPKCE", testAccessTokenExchangeWithoutPKCE)
		t.Run("AccessTokenExchangeWithInvalidCredentials", testAccessTokenExchangeWithInvalidCredentials)
		t.Run("AccessTokenExchangeWithBasicAuth", testAccessTokenExchangeWithBasicAuth)
		t.Run("RefreshTokenInvalidation", testRefreshTokenInvalidation)
		t.Run("RefreshTokenCrossClientUsage", testRefreshTokenCrossClientUsage)
		t.Run("OAuthIntrospection", testOAuthIntrospection)
		t.Run("OAuthIntrospectionCrossClientIsolation", testOAuthIntrospectionCrossClientIsolation)
		t.Run("OAuthGrantScopesReadUserFailRepos", testOAuthGrantScopesReadUserFailRepos)
		t.Run("OAuthGrantScopesBasicRespectsWriteUser", testOAuthGrantScopesBasicRespectsWriteUser)
		t.Run("OAuthGrantScopesReadRepositoryFailOrganization", testOAuthGrantScopesReadRepositoryFailOrganization)
		t.Run("OAuthGrantScopesClaimPublicOnlyGroups", testOAuthGrantScopesClaimPublicOnlyGroups)
		t.Run("OAuthGrantScopesClaimAllGroups", testOAuthGrantScopesClaimAllGroups)
		t.Run("OAuth2WellKnown", testOAuth2WellKnown)
	})
	t.Run("Client", func(t *testing.T) {
		t.Run("OAuthSourceSpecialChars", testOAuthSourceSpecialChars)
		t.Run("SignInOauthCallbackSyncSSHKeys", testSignInOauthCallbackSyncSSHKeys)
	})
	// TODO: move more tests as sub-tests here, avoid unnecessary PrepareTestEnv
}

func testAuthorizeNoClientID(t *testing.T) {
	req := NewRequest(t, "GET", "/login/oauth/authorize")
	ctx := loginUser(t, "user2")
	resp := ctx.MakeRequest(t, req, http.StatusBadRequest)
	assert.Contains(t, resp.Body.String(), "Client ID not registered")
}

func testAuthorizeUnregisteredRedirect(t *testing.T) {
	req := NewRequest(t, "GET", "/login/oauth/authorize?client_id=da7da3ba-9a13-4167-856f-3899de0b0138&redirect_uri=UNREGISTERED&response_type=code&state=thestate")
	ctx := loginUser(t, "user1")
	resp := ctx.MakeRequest(t, req, http.StatusBadRequest)
	assert.Contains(t, resp.Body.String(), "Unregistered Redirect URI")
}

func testAuthorizeUnsupportedResponseType(t *testing.T) {
	req := NewRequest(t, "GET", "/login/oauth/authorize?client_id=da7da3ba-9a13-4167-856f-3899de0b0138&redirect_uri=https://example.com&response_type=UNEXPECTED&state=thestate")
	ctx := loginUser(t, "user1")
	resp := ctx.MakeRequest(t, req, http.StatusSeeOther)
	u, err := resp.Result().Location()
	assert.NoError(t, err)
	assert.Equal(t, "unsupported_response_type", u.Query().Get("error"))
	assert.Equal(t, "Only code response type is supported.", u.Query().Get("error_description"))
}

func testAuthorizeUnsupportedResponseTypeIDToken(t *testing.T) {
	req := NewRequest(t, "GET", "/login/oauth/authorize?client_id=da7da3ba-9a13-4167-856f-3899de0b0138&redirect_uri=https://example.com&response_type=id_token&state=thestate")
	ctx := loginUser(t, "user1")
	resp := ctx.MakeRequest(t, req, http.StatusSeeOther)
	u, err := resp.Result().Location()
	assert.NoError(t, err)
	assert.Equal(t, "unsupported_response_type", u.Query().Get("error"))
	assert.Equal(t, "Only code response type is supported.", u.Query().Get("error_description"))
}

func testAuthorizeUnsupportedCodeChallengeMethod(t *testing.T) {
	req := NewRequest(t, "GET", "/login/oauth/authorize?client_id=da7da3ba-9a13-4167-856f-3899de0b0138&redirect_uri=https://example.com&response_type=code&state=thestate&code_challenge_method=UNEXPECTED")
	ctx := loginUser(t, "user1")
	resp := ctx.MakeRequest(t, req, http.StatusSeeOther)
	u, err := resp.Result().Location()
	assert.NoError(t, err)
	assert.Equal(t, "invalid_request", u.Query().Get("error"))
	assert.Equal(t, "unsupported code challenge method", u.Query().Get("error_description"))
}

func testAuthorizeLoginRedirect(t *testing.T) {
	req := NewRequest(t, "GET", "/login/oauth/authorize")
	assert.Contains(t, MakeRequest(t, req, http.StatusSeeOther).Body.String(), "/user/login")
}

func testAuthorizeShow(t *testing.T) {
	req := NewRequest(t, "GET", "/login/oauth/authorize?client_id=da7da3ba-9a13-4167-856f-3899de0b0138&redirect_uri=https://example.com&response_type=code&state=thestate")
	ctx := loginUser(t, "user4")
	resp := ctx.MakeRequest(t, req, http.StatusOK)

	htmlDoc := NewHTMLParser(t, resp.Body)
	AssertHTMLElement(t, htmlDoc, "#authorize-app", true)
}

func testAuthorizeGrantS256RequiresVerifier(t *testing.T) {
	ctx := loginUser(t, "user4")
	codeChallenge := "CjvyTLSdR47G5zYenDA-eDWW4lRrO8yvjcWwbD_deOg"
	req := NewRequest(t, "GET", "/login/oauth/authorize?client_id=da7da3ba-9a13-4167-856f-3899de0b0138&redirect_uri=https://example.com&response_type=code&state=thestate&code_challenge_method=S256&code_challenge="+url.QueryEscape(codeChallenge))
	resp := ctx.MakeRequest(t, req, http.StatusOK)

	htmlDoc := NewHTMLParser(t, resp.Body)
	AssertHTMLElement(t, htmlDoc, "#authorize-app", true)

	grantReq := NewRequestWithValues(t, "POST", "/login/oauth/grant", map[string]string{
		"client_id":    "da7da3ba-9a13-4167-856f-3899de0b0138",
		"state":        "thestate",
		"scope":        "",
		"nonce":        "",
		"redirect_uri": "https://example.com",
		"granted":      "true",
	})
	grantResp := ctx.MakeRequest(t, grantReq, http.StatusSeeOther)
	u, err := grantResp.Result().Location()
	assert.NoError(t, err)
	code := u.Query().Get("code")
	assert.NotEmpty(t, code)

	accessReq := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"code":          code,
	})
	accessResp := MakeRequest(t, accessReq, http.StatusBadRequest)
	parsedError := new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(accessResp.Body.Bytes(), parsedError))
	assert.Equal(t, "unauthorized_client", string(parsedError.ErrorCode))
	assert.Equal(t, "failed PKCE code challenge", parsedError.ErrorDescription)
}

func testAuthorizeRedirectWithExistingGrant(t *testing.T) {
	req := NewRequest(t, "GET", "/login/oauth/authorize?client_id=da7da3ba-9a13-4167-856f-3899de0b0138&redirect_uri=https://example.com/&response_type=code&state=thestate")
	ctx := loginUser(t, "user1")
	resp := ctx.MakeRequest(t, req, http.StatusSeeOther)
	u, err := resp.Result().Location()
	assert.NoError(t, err)
	assert.Equal(t, "thestate", u.Query().Get("state"))
	assert.Greaterf(t, len(u.Query().Get("code")), 30, "authorization code '%s' should be longer then 30", u.Query().Get("code"))
	u.RawQuery = ""
	assert.Equal(t, "https://example.com/", u.String())
}

func testAuthorizePKCERequiredForPublicClient(t *testing.T) {
	testOAuth2PrepareTestCode(t)
	req := NewRequest(t, "GET", "/login/oauth/authorize?client_id=ce5a1322-42a7-11ed-b878-0242ac120002&redirect_uri=http%3A%2F%2F127.0.0.1&response_type=code&state=thestate")
	ctx := loginUser(t, "user1")
	resp := ctx.MakeRequest(t, req, http.StatusSeeOther)
	u, err := resp.Result().Location()
	assert.NoError(t, err)
	assert.Equal(t, "invalid_request", u.Query().Get("error"))
	assert.Equal(t, "PKCE is required for public clients", u.Query().Get("error_description"))
}

func testAccessTokenExchange(t *testing.T) {
	testOAuth2PrepareTestCode(t)
	req := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	resp := MakeRequest(t, req, http.StatusOK)
	type response struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	parsed := new(response)

	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsed))
	assert.Greater(t, len(parsed.AccessToken), 10)
	assert.Greater(t, len(parsed.RefreshToken), 10)
}

func testAccessTokenExchangeRedirectURIMismatch(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	redirectURIs := []string{"https://phase3.example/callback", "https://phase3.example/callback-alt"}
	app := createOAuthTestApplication(t, user.Name, "phase3-redirect-uri-guard", redirectURIs)
	code, verifier := issueOAuthAuthorizationCode(t, user, app, redirectURIs[0], "openid profile")

	req := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     app.ClientID,
		"client_secret": app.ClientSecret,
		"redirect_uri":  redirectURIs[1],
		"code":          code,
		"code_verifier": verifier,
	})
	resp := MakeRequest(t, req, http.StatusBadRequest)
	parsedError := new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "invalid_grant", string(parsedError.ErrorCode))
	assert.Equal(t, "redirect_uri differs from the original authorization request", parsedError.ErrorDescription)

	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     app.ClientID,
		"client_secret": app.ClientSecret,
		"redirect_uri":  redirectURIs[0],
		"code":          code,
		"code_verifier": verifier,
	})
	MakeRequest(t, req, http.StatusOK)
}

func testAccessTokenExchangeWithPublicClient(t *testing.T) {
	testOAuth2PrepareTestCode(t)
	req := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "ce5a1322-42a7-11ed-b878-0242ac120002",
		"redirect_uri":  "http://127.0.0.1/",
		"code":          "authcodepublic",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	resp := MakeRequest(t, req, http.StatusOK)
	type response struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	parsed := new(response)

	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsed))
	assert.Greater(t, len(parsed.AccessToken), 10)
	assert.Greater(t, len(parsed.RefreshToken), 10)
}

func testAccessTokenExchangeJSON(t *testing.T) {
	testOAuth2PrepareTestCode(t)
	req := NewRequestWithJSON(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	resp := MakeRequest(t, req, http.StatusOK)
	type response struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	parsed := new(response)

	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsed))
	assert.Greater(t, len(parsed.AccessToken), 10)
	assert.Greater(t, len(parsed.RefreshToken), 10)
}

func testAccessTokenExchangeWithoutPKCE(t *testing.T) {
	testOAuth2PrepareTestCode(t)
	req := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
	})
	resp := MakeRequest(t, req, http.StatusBadRequest)
	parsedError := new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "unauthorized_client", string(parsedError.ErrorCode))
	assert.Equal(t, "failed PKCE code challenge", parsedError.ErrorDescription)
}

type deviceAuthorizationResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int64  `json:"expires_in"`
	Interval                int64  `json:"interval"`
}

func startDeviceAuthorization(t *testing.T, clientID, scope string) *deviceAuthorizationResponse {
	reqValues := map[string]string{"client_id": clientID}
	if scope != "" {
		reqValues["scope"] = scope
	}

	req := NewRequestWithValues(t, "POST", "/login/oauth/device_authorization", reqValues)
	resp := MakeRequest(t, req, http.StatusOK)

	parsed := new(deviceAuthorizationResponse)
	DecodeJSON(t, resp, parsed)
	return parsed
}

// verifyDeviceUserCode submits the user code and follows the JSON redirect the
// "form-fetch-action" entry form expects, returning the consent page response.
func verifyDeviceUserCode(t *testing.T, session *TestSession, userCode string, expectedStatus int) *httptest.ResponseRecorder {
	t.Helper()
	req := NewRequestWithValues(t, "POST", "/login/oauth/device", map[string]string{"user_code": userCode})
	redirect := struct {
		Redirect string `json:"redirect"`
	}{}
	require.NoError(t, json.Unmarshal(session.MakeRequest(t, req, http.StatusOK).Body.Bytes(), &redirect))
	require.Equal(t, "/login/oauth/device/authorize", redirect.Redirect)
	return session.MakeRequest(t, NewRequest(t, "GET", redirect.Redirect), expectedStatus)
}

// confirmDeviceAuthorization posts the consent decision and follows the JSON redirect the
// "form-fetch-action" consent form expects, returning the result page response.
func confirmDeviceAuthorization(t *testing.T, session *TestSession, deviceAuthorizationID int64, granted bool) *httptest.ResponseRecorder {
	t.Helper()
	req := NewRequestWithValues(t, "POST", "/login/oauth/device/confirm", map[string]string{
		"device_authorization_id": strconv.FormatInt(deviceAuthorizationID, 10),
		"granted":                 strconv.FormatBool(granted),
	})
	redirect := struct {
		Redirect string `json:"redirect"`
	}{}
	require.NoError(t, json.Unmarshal(session.MakeRequest(t, req, http.StatusOK).Body.Bytes(), &redirect))
	require.Equal(t, "/login/oauth/device/authorize", redirect.Redirect)
	return session.MakeRequest(t, NewRequest(t, "GET", redirect.Redirect), http.StatusOK)
}

func newDeviceTokenPollRequest(t *testing.T, clientID, deviceCode string) *RequestWrapper {
	return NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		"client_id":   clientID,
		"device_code": deviceCode,
	})
}

func testAccessTokenExchangeWithInvalidCredentials(t *testing.T) {
	testOAuth2PrepareTestCode(t)
	// invalid client id
	req := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "???",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	resp := MakeRequest(t, req, http.StatusBadRequest)
	parsedError := new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "invalid_client", string(parsedError.ErrorCode))
	assert.Equal(t, "cannot load client with client id: '???'", parsedError.ErrorDescription)

	// invalid client secret
	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "???",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError = new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "unauthorized_client", string(parsedError.ErrorCode))
	assert.Equal(t, "invalid client secret", parsedError.ErrorDescription)

	// invalid redirect uri
	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "???",
		"code":          "authcode",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError = new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "unauthorized_client", string(parsedError.ErrorCode))
	assert.Equal(t, "unexpected redirect URI", parsedError.ErrorDescription)

	// invalid authorization code
	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"code":          "???",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError = new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "unauthorized_client", string(parsedError.ErrorCode))
	assert.Equal(t, "client is not authorized", parsedError.ErrorDescription)

	// invalid grant_type
	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "???",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError = new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "unsupported_grant_type", string(parsedError.ErrorCode))
	assert.Equal(t, "Only refresh_token, authorization_code, or device_code grant type is supported", parsedError.ErrorDescription)
}

func TestDeviceAuthorizationRejectsConfidentialClient(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	req := NewRequestWithValues(t, "POST", "/login/oauth/device_authorization", map[string]string{
		"client_id": "da7da3ba-9a13-4167-856f-3899de0b0138",
	})
	resp := MakeRequest(t, req, http.StatusBadRequest)

	parsedError := new(oauth2_provider.AccessTokenError)
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "unauthorized_client", string(parsedError.ErrorCode))
	assert.Equal(t, "device authorization is only supported for public clients", parsedError.ErrorDescription)
}

func TestDeviceAuthorizationFlow(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	deviceAuth := startDeviceAuthorization(t, "ce5a1322-42a7-11ed-b878-0242ac120002", "openid profile")
	assert.NotEmpty(t, deviceAuth.DeviceCode)
	assert.NotEmpty(t, deviceAuth.UserCode)
	assert.Contains(t, deviceAuth.VerificationURI, "/login/oauth/device")
	assert.Contains(t, deviceAuth.VerificationURIComplete, "user_code="+deviceAuth.UserCode)
	assert.Equal(t, int64(5), deviceAuth.Interval)
	assert.Positive(t, deviceAuth.ExpiresIn)

	resp := MakeRequest(t, newDeviceTokenPollRequest(t, "ce5a1322-42a7-11ed-b878-0242ac120002", deviceAuth.DeviceCode), http.StatusBadRequest)
	parsedError := new(oauth2_provider.AccessTokenError)
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "authorization_pending", string(parsedError.ErrorCode))

	resp = MakeRequest(t, newDeviceTokenPollRequest(t, "ce5a1322-42a7-11ed-b878-0242ac120002", deviceAuth.DeviceCode), http.StatusBadRequest)
	parsedError = new(oauth2_provider.AccessTokenError)
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "slow_down", string(parsedError.ErrorCode))

	session := loginUser(t, "user1")
	htmlDoc := NewHTMLParser(t, verifyDeviceUserCode(t, session, deviceAuth.UserCode, http.StatusOK).Body)
	AssertHTMLElement(t, htmlDoc, "#authorize-device-app", true)

	record, err := auth_model.GetOAuth2DeviceAuthorizationByDeviceCode(t.Context(), deviceAuth.DeviceCode)
	require.NoError(t, err)
	require.NotNil(t, record)

	record.LastPolledUnix = 0
	_, err = db.GetEngine(t.Context()).ID(record.ID).Cols("last_polled_unix").Update(record)
	require.NoError(t, err)

	confirmDeviceAuthorization(t, session, record.ID, true)

	resp = MakeRequest(t, newDeviceTokenPollRequest(t, "ce5a1322-42a7-11ed-b878-0242ac120002", deviceAuth.DeviceCode), http.StatusOK)
	type tokenResponse struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	parsedToken := new(tokenResponse)
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedToken))
	assert.NotEmpty(t, parsedToken.AccessToken)
	assert.NotEmpty(t, parsedToken.RefreshToken)

	resp = MakeRequest(t, newDeviceTokenPollRequest(t, "ce5a1322-42a7-11ed-b878-0242ac120002", deviceAuth.DeviceCode), http.StatusBadRequest)
	parsedError = new(oauth2_provider.AccessTokenError)
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "invalid_grant", string(parsedError.ErrorCode))
	assert.Equal(t, "device code already used", parsedError.ErrorDescription)
}

func TestDeviceAuthorizationDenied(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	deviceAuth := startDeviceAuthorization(t, "ce5a1322-42a7-11ed-b878-0242ac120002", "")
	record, err := auth_model.GetOAuth2DeviceAuthorizationByDeviceCode(t.Context(), deviceAuth.DeviceCode)
	require.NoError(t, err)
	require.NotNil(t, record)

	session := loginUser(t, "user1")
	verifyDeviceUserCode(t, session, deviceAuth.UserCode, http.StatusOK)
	confirmDeviceAuthorization(t, session, record.ID, false)

	resp := MakeRequest(t, newDeviceTokenPollRequest(t, "ce5a1322-42a7-11ed-b878-0242ac120002", deviceAuth.DeviceCode), http.StatusBadRequest)
	parsedError := new(oauth2_provider.AccessTokenError)
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "access_denied", string(parsedError.ErrorCode))
	assert.Equal(t, "device authorization denied", parsedError.ErrorDescription)
}

func TestDeviceAuthorizationConfirmRequiresVerifiedSession(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	deviceAuth := startDeviceAuthorization(t, "ce5a1322-42a7-11ed-b878-0242ac120002", "")
	record, err := auth_model.GetOAuth2DeviceAuthorizationByDeviceCode(t.Context(), deviceAuth.DeviceCode)
	require.NoError(t, err)
	require.NotNil(t, record)

	session := loginUser(t, "user1")
	approveReq := NewRequestWithValues(t, "POST", "/login/oauth/device/confirm", map[string]string{
		"device_authorization_id": strconv.FormatInt(record.ID, 10),
		"granted":                 "true",
	})
	session.MakeRequest(t, approveReq, http.StatusBadRequest)
}

func TestDeviceAuthorizationExpired(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	deviceAuth := startDeviceAuthorization(t, "ce5a1322-42a7-11ed-b878-0242ac120002", "")
	record, err := auth_model.GetOAuth2DeviceAuthorizationByDeviceCode(t.Context(), deviceAuth.DeviceCode)
	require.NoError(t, err)
	require.NotNil(t, record)

	record.ExpiresAtUnix = timeutil.TimeStampNow() - 1
	_, err = db.GetEngine(t.Context()).ID(record.ID).Cols("expires_at_unix").Update(record)
	require.NoError(t, err)

	resp := MakeRequest(t, newDeviceTokenPollRequest(t, "ce5a1322-42a7-11ed-b878-0242ac120002", deviceAuth.DeviceCode), http.StatusBadRequest)
	parsedError := new(oauth2_provider.AccessTokenError)
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "expired_token", string(parsedError.ErrorCode))
	assert.Equal(t, "device code expired", parsedError.ErrorDescription)
}

func TestDeviceAuthorizationSkipSecondaryAuthorization(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// public client with skip-secondary-authorization enabled
	createReq := NewRequestWithJSON(t, "POST", "/api/v1/user/applications/oauth2", &api.CreateOAuth2ApplicationOptions{
		Name:                       "device-skip-app",
		RedirectURIs:               []string{"http://127.0.0.1"},
		ConfidentialClient:         false,
		SkipSecondaryAuthorization: true,
		EnableDeviceFlow:           true,
	}).AddBasicAuth("user1")
	app := DecodeJSON(t, MakeRequest(t, createReq, http.StatusCreated), &api.OAuth2Application{})

	require.NoError(t, db.Insert(t.Context(), &auth_model.OAuth2Grant{
		ApplicationID: app.ID,
		UserID:        1,
		Scope:         "openid profile",
	}))

	t.Run("ScopeMatchesGrant", func(t *testing.T) {
		deviceAuth := startDeviceAuthorization(t, app.ClientID, "openid profile")
		record, err := auth_model.GetOAuth2DeviceAuthorizationByDeviceCode(t.Context(), deviceAuth.DeviceCode)
		require.NoError(t, err)

		// the device may not be the user's, so consent is shown even for a skip-secondary-auth app
		session := loginUser(t, "user1")
		htmlDoc := NewHTMLParser(t, verifyDeviceUserCode(t, session, deviceAuth.UserCode, http.StatusOK).Body)
		AssertHTMLElement(t, htmlDoc, "#authorize-device-app", true)

		confirmDeviceAuthorization(t, session, record.ID, true)

		resp := MakeRequest(t, newDeviceTokenPollRequest(t, app.ClientID, deviceAuth.DeviceCode), http.StatusOK)
		parsedToken := struct {
			AccessToken string `json:"access_token"`
		}{}
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &parsedToken))
		assert.NotEmpty(t, parsedToken.AccessToken)
	})
}

func TestDeviceAuthorizationInvalidUserCodeShowsError(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	session := loginUser(t, "user1")
	req := NewRequestWithValues(t, "POST", "/login/oauth/device", map[string]string{"user_code": "ZZZZ-ZZZZ"})
	resp := session.MakeRequest(t, req, http.StatusBadRequest)
	assert.Contains(t, resp.Body.String(), "The device code is invalid or has expired.")
}

func TestDeviceAuthorizationRequiresEnabledApp(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	createReq := NewRequestWithJSON(t, "POST", "/api/v1/user/applications/oauth2", &api.CreateOAuth2ApplicationOptions{
		Name:         "device-disabled-app",
		RedirectURIs: []string{"http://127.0.0.1"},
	}).AddBasicAuth("user1")
	app := DecodeJSON(t, MakeRequest(t, createReq, http.StatusCreated), &api.OAuth2Application{})
	assert.False(t, app.EnableDeviceFlow)

	req := NewRequestWithValues(t, "POST", "/login/oauth/device_authorization", map[string]string{"client_id": app.ClientID})
	resp := MakeRequest(t, req, http.StatusBadRequest)
	parsedError := new(oauth2_provider.AccessTokenError)
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "unauthorized_client", string(parsedError.ErrorCode))

	enable := true
	updateReq := NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/user/applications/oauth2/%d", app.ID), &api.CreateOAuth2ApplicationOptions{
		Name:             app.Name,
		RedirectURIs:     []string{"http://127.0.0.1"},
		EnableDeviceFlow: enable,
	}).AddBasicAuth("user1")
	MakeRequest(t, updateReq, http.StatusOK)
	assert.NotEmpty(t, startDeviceAuthorization(t, app.ClientID, "").DeviceCode)
}

func TestDeviceAuthorizationLifetimeSetting(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&setting.OAuth2.DeviceFlowExpirationTime, int64(120))()

	deviceAuth := startDeviceAuthorization(t, "ce5a1322-42a7-11ed-b878-0242ac120002", "")
	assert.Positive(t, deviceAuth.ExpiresIn)
	assert.LessOrEqual(t, deviceAuth.ExpiresIn, int64(120))
}

func TestDeviceAuthorizationUserCodeRateLimit(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&auth.DeviceUserCodeMaxFailures, 2)()

	session := loginUser(t, "user2")
	for range 2 {
		req := NewRequestWithValues(t, "POST", "/login/oauth/device", map[string]string{"user_code": "ZZZZ-ZZZZ"})
		session.MakeRequest(t, req, http.StatusBadRequest)
	}

	deviceAuth := startDeviceAuthorization(t, "ce5a1322-42a7-11ed-b878-0242ac120002", "")
	req := NewRequestWithValues(t, "POST", "/login/oauth/device", map[string]string{"user_code": deviceAuth.UserCode})
	session.MakeRequest(t, req, http.StatusTooManyRequests)
}

func TestDeviceAuthorizationGrantIsListedAndRevocable(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	const clientID = "ce5a1322-42a7-11ed-b878-0242ac120002"
	deviceAuth := startDeviceAuthorization(t, clientID, "")
	record, err := auth_model.GetOAuth2DeviceAuthorizationByDeviceCode(t.Context(), deviceAuth.DeviceCode)
	require.NoError(t, err)

	session := loginUser(t, "user1")
	verifyDeviceUserCode(t, session, deviceAuth.UserCode, http.StatusOK)
	confirmDeviceAuthorization(t, session, record.ID, true)
	MakeRequest(t, newDeviceTokenPollRequest(t, clientID, deviceAuth.DeviceCode), http.StatusOK)

	htmlDoc := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", "/user/settings/applications"), http.StatusOK).Body)
	AssertHTMLElement(t, htmlDoc, ".oauth2-device-grant", true)

	grants, err := auth_model.GetOAuth2GrantsByUserID(t.Context(), 1)
	require.NoError(t, err)
	var deviceGrant *auth_model.OAuth2Grant
	for _, g := range grants {
		if g.DeviceAuthorizationID == record.ID {
			deviceGrant = g
		}
	}
	require.NotNil(t, deviceGrant)

	revokeReq := NewRequest(t, "POST", fmt.Sprintf("/user/settings/applications/oauth2/%d/revoke/%d", deviceGrant.ApplicationID, deviceGrant.ID))
	session.MakeRequest(t, revokeReq, http.StatusOK)
	unittest.AssertNotExistsBean(t, &auth_model.OAuth2Grant{ID: deviceGrant.ID})
	unittest.AssertNotExistsBean(t, &auth_model.OAuth2DeviceAuthorization{ID: record.ID})
}

func testAccessTokenExchangeWithBasicAuth(t *testing.T) {
	testOAuth2PrepareTestCode(t)
	req := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	req.Header.Add("Authorization", "Basic ZGE3ZGEzYmEtOWExMy00MTY3LTg1NmYtMzg5OWRlMGIwMTM4OjRNSzhOYTZSNTVzbWRDWTBXdUNDdW1aNmhqUlBuR1k1c2FXVlJISGpKaUE9")
	resp := MakeRequest(t, req, http.StatusOK)
	type response struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	parsed := new(response)

	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsed))
	assert.Greater(t, len(parsed.AccessToken), 10)
	assert.Greater(t, len(parsed.RefreshToken), 10)

	// use wrong client_secret
	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	req.Header.Add("Authorization", "Basic ZGE3ZGEzYmEtOWExMy00MTY3LTg1NmYtMzg5OWRlMGIwMTM4OmJsYWJsYQ==")
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError := new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "unauthorized_client", string(parsedError.ErrorCode))
	assert.Equal(t, "invalid client secret", parsedError.ErrorDescription)

	// missing header
	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError = new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "invalid_client", string(parsedError.ErrorCode))
	assert.Equal(t, "cannot load client with client id: ''", parsedError.ErrorDescription)

	// client_id inconsistent with Authorization header
	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":   "authorization_code",
		"redirect_uri": "https://example.com",
		"code":         "authcode",
		"client_id":    "inconsistent",
	})
	req.Header.Add("Authorization", "Basic ZGE3ZGEzYmEtOWExMy00MTY3LTg1NmYtMzg5OWRlMGIwMTM4OjRNSzhOYTZSNTVzbWRDWTBXdUNDdW1aNmhqUlBuR1k1c2FXVlJISGpKaUE9")
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError = new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "invalid_request", string(parsedError.ErrorCode))
	assert.Equal(t, "client_id in request body inconsistent with Authorization header", parsedError.ErrorDescription)

	// client_secret inconsistent with Authorization header
	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
		"client_secret": "inconsistent",
	})
	req.Header.Add("Authorization", "Basic ZGE3ZGEzYmEtOWExMy00MTY3LTg1NmYtMzg5OWRlMGIwMTM4OjRNSzhOYTZSNTVzbWRDWTBXdUNDdW1aNmhqUlBuR1k1c2FXVlJISGpKaUE9")
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError = new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "invalid_request", string(parsedError.ErrorCode))
	assert.Equal(t, "client_secret in request body inconsistent with Authorization header", parsedError.ErrorDescription)
}

func testRefreshTokenInvalidation(t *testing.T) {
	testOAuth2PrepareTestCode(t)
	req := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	resp := MakeRequest(t, req, http.StatusOK)
	type response struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	parsed := new(response)

	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsed))

	// test without invalidation
	setting.OAuth2.InvalidateRefreshTokens = false

	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type": "refresh_token",
		"client_id":  "da7da3ba-9a13-4167-856f-3899de0b0138",
		// omit secret
		"redirect_uri":  "https://example.com",
		"refresh_token": parsed.RefreshToken,
	})
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError := new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "invalid_client", string(parsedError.ErrorCode))
	assert.Equal(t, "invalid empty client secret", parsedError.ErrorDescription)

	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "refresh_token",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"refresh_token": "UNEXPECTED",
	})
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError = new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "unauthorized_client", string(parsedError.ErrorCode))
	assert.Equal(t, "unable to parse refresh token", parsedError.ErrorDescription)

	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "refresh_token",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"refresh_token": parsed.AccessToken,
	})
	MakeRequest(t, req, http.StatusBadRequest)

	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "refresh_token",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"refresh_token": parsed.RefreshToken,
	})

	bs, err := io.ReadAll(req.Body)
	assert.NoError(t, err)

	req.Body = io.NopCloser(bytes.NewReader(bs))
	MakeRequest(t, req, http.StatusOK)

	req.Body = io.NopCloser(bytes.NewReader(bs))
	MakeRequest(t, req, http.StatusOK)

	// test with invalidation
	setting.OAuth2.InvalidateRefreshTokens = true
	req.Body = io.NopCloser(bytes.NewReader(bs))
	MakeRequest(t, req, http.StatusOK)

	// repeat request should fail
	req.Body = io.NopCloser(bytes.NewReader(bs))
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError = new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "unauthorized_client", string(parsedError.ErrorCode))
	assert.Equal(t, "token was already used", parsedError.ErrorDescription)

	req = NewRequestWithValues(t, "POST", "/login/oauth/introspect", map[string]string{"token": parsed.RefreshToken}).
		AddBasicAuth("da7da3ba-9a13-4167-856f-3899de0b0138", "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=")
	assert.JSONEq(t, `{"active":false}`, MakeRequest(t, req, http.StatusOK).Body.String())
}

func testRefreshTokenCrossClientUsage(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	primaryApp := createOAuthTestApplication(t, user.Name, "phase3-refresh-token-primary", []string{"https://phase3.example/refresh-primary"})
	secondaryApp := createOAuthTestApplication(t, user.Name, "refresh-token-client-guard", []string{"https://alt-client.example/oauth/callback"})
	code, verifier := issueOAuthAuthorizationCode(t, user, primaryApp, primaryApp.RedirectURIs[0], "openid profile")

	req := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     primaryApp.ClientID,
		"client_secret": primaryApp.ClientSecret,
		"redirect_uri":  primaryApp.RedirectURIs[0],
		"code":          code,
		"code_verifier": verifier,
	})
	resp := MakeRequest(t, req, http.StatusOK)
	type response struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	parsed := new(response)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsed))
	assert.NotEmpty(t, parsed.RefreshToken)

	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "refresh_token",
		"client_id":     secondaryApp.ClientID,
		"client_secret": secondaryApp.ClientSecret,
		"redirect_uri":  secondaryApp.RedirectURIs[0],
		"refresh_token": parsed.RefreshToken,
	})
	resp = MakeRequest(t, req, http.StatusBadRequest)
	parsedError := new(oauth2_provider.AccessTokenError)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsedError))
	assert.Equal(t, "invalid_grant", string(parsedError.ErrorCode))
	assert.Equal(t, "refresh token belongs to a different client", parsedError.ErrorDescription)

	req = NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "refresh_token",
		"client_id":     primaryApp.ClientID,
		"client_secret": primaryApp.ClientSecret,
		"redirect_uri":  primaryApp.RedirectURIs[0],
		"refresh_token": parsed.RefreshToken,
	})
	MakeRequest(t, req, http.StatusOK)
}

func testOAuthIntrospection(t *testing.T) {
	testOAuth2PrepareTestCode(t)
	req := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "da7da3ba-9a13-4167-856f-3899de0b0138",
		"client_secret": "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=",
		"redirect_uri":  "https://example.com",
		"code":          "authcode",
		"code_verifier": "N1Zo9-8Rfwhkt68r1r29ty8YwIraXR8eh_1Qwxg7yQXsonBt",
	})
	resp := MakeRequest(t, req, http.StatusOK)
	type response struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	parsed := new(response)

	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), parsed))
	assert.Greater(t, len(parsed.AccessToken), 10)
	assert.Greater(t, len(parsed.RefreshToken), 10)

	// successful request with a valid client_id/client_secret and a valid token
	req = NewRequestWithValues(t, "POST", "/login/oauth/introspect", map[string]string{
		"token": parsed.AccessToken,
	})
	req.Header.Add("Authorization", "Basic ZGE3ZGEzYmEtOWExMy00MTY3LTg1NmYtMzg5OWRlMGIwMTM4OjRNSzhOYTZSNTVzbWRDWTBXdUNDdW1aNmhqUlBuR1k1c2FXVlJISGpKaUE9")
	resp = MakeRequest(t, req, http.StatusOK)
	type introspectResponse struct {
		Active   bool   `json:"active"`
		Scope    string `json:"scope,omitempty"`
		Username string `json:"username"`
	}
	introspectParsed := new(introspectResponse)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), introspectParsed))
	assert.True(t, introspectParsed.Active)
	assert.Equal(t, "user1", introspectParsed.Username)

	// successful request with a valid client_id/client_secret, but an invalid token
	req = NewRequestWithValues(t, "POST", "/login/oauth/introspect", map[string]string{
		"token": "xyzzy",
	})
	req.Header.Add("Authorization", "Basic ZGE3ZGEzYmEtOWExMy00MTY3LTg1NmYtMzg5OWRlMGIwMTM4OjRNSzhOYTZSNTVzbWRDWTBXdUNDdW1aNmhqUlBuR1k1c2FXVlJISGpKaUE9")
	resp = MakeRequest(t, req, http.StatusOK)
	introspectParsed = new(introspectResponse)
	assert.NoError(t, json.Unmarshal(resp.Body.Bytes(), introspectParsed))
	assert.False(t, introspectParsed.Active)

	// unsuccessful request with an invalid client_id/client_secret
	req = NewRequestWithValues(t, "POST", "/login/oauth/introspect", map[string]string{
		"token": parsed.AccessToken,
	})
	req.Header.Add("Authorization", "Basic ZGE3ZGEzYmEtOWExMy00MTY3LTg1NmYtMzg5OWRlMGIwMTM4OjRNSzhOYTZSNTVzbWRDWTBXdUNDdW1aNmhqUlBuR1k1c2FXVlJISGpK")
	resp = MakeRequest(t, req, http.StatusUnauthorized)
	assert.Contains(t, resp.Body.String(), "no valid authorization")

	require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 1, ProhibitLogin: true}, "prohibit_login"))
	defer func() {
		require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 1}, "prohibit_login"))
	}()
	for _, token := range []string{parsed.AccessToken, parsed.RefreshToken} {
		req = NewRequestWithValues(t, "POST", "/login/oauth/introspect", map[string]string{"token": token}).
			AddBasicAuth("da7da3ba-9a13-4167-856f-3899de0b0138", "4MK8Na6R55smdCY0WuCCumZ6hjRPnGY5saWVRHHjJiA=")
		assert.JSONEq(t, `{"active":false}`, MakeRequest(t, req, http.StatusOK).Body.String())
	}
}

func testOAuthIntrospectionCrossClientIsolation(t *testing.T) {
	resourceOwner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	clientA := createOAuthTestApplication(t, "user1", "introspection-primary-client", []string{"https://primary.example/oauth/callback"})
	clientB := createOAuthTestApplication(t, "user2", "introspection-secondary-client", []string{"https://secondary.example/oauth/callback"})
	code, verifier := issueOAuthAuthorizationCode(t, resourceOwner, clientA, clientA.RedirectURIs[0], "openid profile")

	req := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     clientA.ClientID,
		"client_secret": clientA.ClientSecret,
		"redirect_uri":  clientA.RedirectURIs[0],
		"code":          code,
		"code_verifier": verifier,
	})
	resp := MakeRequest(t, req, http.StatusOK)
	type tokenResponse struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	tokenParsed := new(tokenResponse)
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), tokenParsed))
	require.NotEmpty(t, tokenParsed.AccessToken)
	require.NotEmpty(t, tokenParsed.RefreshToken)

	type introspectResponse struct {
		Active   bool   `json:"active"`
		Scope    string `json:"scope,omitempty"`
		Username string `json:"username,omitempty"`
		jwt.RegisteredClaims
	}

	assertBlockedIntrospection := func(token string) {
		t.Helper()

		req = NewRequestWithValues(t, "POST", "/login/oauth/introspect", map[string]string{
			"token": token,
		})
		req.SetBasicAuth(clientB.ClientID, clientB.ClientSecret)
		resp = MakeRequest(t, req, http.StatusOK)

		blocked := new(introspectResponse)
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), blocked))
		assert.False(t, blocked.Active)
		assert.Empty(t, blocked.Scope)
		assert.Empty(t, blocked.Username)
		assert.Empty(t, blocked.Subject)
		assert.Empty(t, blocked.Audience)
	}

	assertAllowedIntrospection := func(token string) {
		t.Helper()

		req = NewRequestWithValues(t, "POST", "/login/oauth/introspect", map[string]string{
			"token": token,
		})
		req.SetBasicAuth(clientA.ClientID, clientA.ClientSecret)
		resp = MakeRequest(t, req, http.StatusOK)

		allowed := new(introspectResponse)
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), allowed))
		assert.True(t, allowed.Active)
		assert.Equal(t, "openid profile", allowed.Scope)
		assert.Equal(t, resourceOwner.Name, allowed.Username)
		assert.Equal(t, strconv.FormatInt(resourceOwner.ID, 10), allowed.Subject)
		assert.Equal(t, jwt.ClaimStrings{clientA.ClientID}, allowed.Audience)
	}

	assertBlockedIntrospection(tokenParsed.AccessToken)
	assertAllowedIntrospection(tokenParsed.AccessToken)
	assertBlockedIntrospection(tokenParsed.RefreshToken)
	assertAllowedIntrospection(tokenParsed.RefreshToken)
}

func testOAuthGrantScopesReadUserFailRepos(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	accessToken := issueOAuthAccessTokenResponseForScope(t, user, "openid read:user").AccessToken
	userReq := NewRequest(t, "GET", "/api/v1/user")
	userReq.SetHeader("Authorization", "Bearer "+accessToken)
	userResp := MakeRequest(t, userReq, http.StatusOK)

	type userResponse struct {
		Login string `json:"login"`
		Email string `json:"email"`
	}

	userParsed := new(userResponse)
	require.NoError(t, json.Unmarshal(userResp.Body.Bytes(), userParsed))
	assert.Contains(t, userParsed.Email, "user2@example.com")

	errorReq := NewRequest(t, "GET", "/api/v1/users/user2/repos")
	errorReq.SetHeader("Authorization", "Bearer "+accessToken)
	errorResp := MakeRequest(t, errorReq, http.StatusForbidden)

	type errorResponse struct {
		Message string `json:"message"`
	}

	errorParsed := new(errorResponse)
	require.NoError(t, json.Unmarshal(errorResp.Body.Bytes(), errorParsed))
	assert.Contains(t, errorParsed.Message, "token does not have at least one of required scope(s), required=[read:repository]")
}

func testOAuthGrantScopesBasicRespectsWriteUser(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	accessToken := issueOAuthAccessTokenResponseForScope(t, user, "openid read:user").AccessToken
	fullName := "oauth2-basic-scope-test"

	updateBody := &api.UserSettingsOptions{
		FullName: &fullName,
	}

	bearerReq := NewRequestWithJSON(t, "PATCH", "/api/v1/user/settings", updateBody)
	bearerReq.SetHeader("Authorization", "Bearer "+accessToken)
	bearerResp := MakeRequest(t, bearerReq, http.StatusForbidden)

	type errorResponse struct {
		Message string `json:"message"`
	}

	bearerError := new(errorResponse)
	require.NoError(t, json.Unmarshal(bearerResp.Body.Bytes(), bearerError))
	assert.Contains(t, bearerError.Message, "required=[write:user]")

	basicReq := NewRequestWithJSON(t, "PATCH", "/api/v1/user/settings", updateBody)
	basicAuth := base64.StdEncoding.EncodeToString([]byte(accessToken + ":x-oauth-basic"))
	basicReq.SetHeader("Authorization", "Basic "+basicAuth)
	basicResp := MakeRequest(t, basicReq, http.StatusForbidden)

	basicError := new(errorResponse)
	require.NoError(t, json.Unmarshal(basicResp.Body.Bytes(), basicError))
	assert.Contains(t, basicError.Message, "required=[write:user]")
}

func issueOAuthAccessTokenResponseForScope(t *testing.T, user *user_model.User, scope string) *oauth2_provider.AccessTokenResponse {
	t.Helper()

	appBody := api.CreateOAuth2ApplicationOptions{
		Name: "oauth-provider-scopes-test",
		RedirectURIs: []string{
			"https://example.com",
		},
		ConfidentialClient: true,
	}

	req := NewRequestWithJSON(t, "POST", "/api/v1/user/applications/oauth2", &appBody).
		AddBasicAuth(user.Name)
	resp := MakeRequest(t, req, http.StatusCreated)

	app := DecodeJSON(t, resp, &api.OAuth2Application{})

	grant := &auth_model.OAuth2Grant{
		ApplicationID: app.ID,
		UserID:        user.ID,
		Scope:         scope,
	}
	require.NoError(t, db.Insert(t.Context(), grant))

	ctx := loginUser(t, user.Name)
	authorizeURL := fmt.Sprintf("/login/oauth/authorize?client_id=%s&redirect_uri=https://example.com&response_type=code&state=thestate", app.ClientID)
	authorizeReq := NewRequest(t, "GET", authorizeURL)
	authorizeResp := ctx.MakeRequest(t, authorizeReq, http.StatusSeeOther)
	authcode, _, _ := strings.Cut(strings.Split(authorizeResp.Body.String(), "?code=")[1], "&amp")

	accessTokenReq := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     app.ClientID,
		"client_secret": app.ClientSecret,
		"redirect_uri":  "https://example.com",
		"code":          authcode,
	})
	accessTokenResp := ctx.MakeRequest(t, accessTokenReq, http.StatusOK)
	parsed := new(oauth2_provider.AccessTokenResponse)
	require.NoError(t, json.Unmarshal(accessTokenResp.Body.Bytes(), parsed))
	return parsed
}

func testOAuthGrantScopesReadRepositoryFailOrganization(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	appBody := api.CreateOAuth2ApplicationOptions{
		Name: "oauth-provider-scopes-test",
		RedirectURIs: []string{
			"https://example.com",
		},
		ConfidentialClient: true,
	}

	req := NewRequestWithJSON(t, "POST", "/api/v1/user/applications/oauth2", &appBody).
		AddBasicAuth(user.Name)
	resp := MakeRequest(t, req, http.StatusCreated)

	app := DecodeJSON(t, resp, &api.OAuth2Application{})

	grant := &auth_model.OAuth2Grant{
		ApplicationID: app.ID,
		UserID:        user.ID,
		Scope:         "openid read:user read:repository",
	}

	err := db.Insert(t.Context(), grant)
	require.NoError(t, err)

	assert.Contains(t, grant.Scope, "openid read:user read:repository")

	ctx := loginUser(t, user.Name)

	authorizeURL := fmt.Sprintf("/login/oauth/authorize?client_id=%s&redirect_uri=https://example.com&response_type=code&state=thestate", app.ClientID)
	authorizeReq := NewRequest(t, "GET", authorizeURL)
	authorizeResp := ctx.MakeRequest(t, authorizeReq, http.StatusSeeOther)

	authcode, _, _ := strings.Cut(strings.Split(authorizeResp.Body.String(), "?code=")[1], "&amp")
	accessTokenReq := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     app.ClientID,
		"client_secret": app.ClientSecret,
		"redirect_uri":  "https://example.com",
		"code":          authcode,
	})
	accessTokenResp := ctx.MakeRequest(t, accessTokenReq, http.StatusOK)
	type response struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	parsed := new(response)

	require.NoError(t, json.Unmarshal(accessTokenResp.Body.Bytes(), parsed))
	userReq := NewRequest(t, "GET", "/api/v1/users/user2/repos")
	userReq.SetHeader("Authorization", "Bearer "+parsed.AccessToken)
	userResp := MakeRequest(t, userReq, http.StatusOK)

	type repo struct {
		FullRepoName string `json:"full_name"`
		Private      bool   `json:"private"`
	}

	var reposCaptured []repo
	require.NoError(t, json.Unmarshal(userResp.Body.Bytes(), &reposCaptured))

	reposExpected := []repo{
		{
			FullRepoName: "user2/repo1",
			Private:      false,
		},
		{
			FullRepoName: "user2/repo2",
			Private:      true,
		},
		{
			FullRepoName: "user2/repo15",
			Private:      true,
		},
		{
			FullRepoName: "user2/repo16",
			Private:      true,
		},
		{
			FullRepoName: "user2/repo20",
			Private:      true,
		},
		{
			FullRepoName: "user2/utf8",
			Private:      false,
		},
		{
			FullRepoName: "user2/commits_search_test",
			Private:      false,
		},
		{
			FullRepoName: "user2/git_hooks_test",
			Private:      false,
		},
		{
			FullRepoName: "user2/glob",
			Private:      false,
		},
		{
			FullRepoName: "user2/lfs",
			Private:      true,
		},
		{
			FullRepoName: "user2/scoped_label",
			Private:      true,
		},
		{
			FullRepoName: "user2/readme-test",
			Private:      true,
		},
		{
			FullRepoName: "user2/repo-release",
			Private:      false,
		},
		{
			FullRepoName: "user2/commitsonpr",
			Private:      false,
		},
	}
	assert.Equal(t, reposExpected, reposCaptured)

	errorReq := NewRequest(t, "GET", "/api/v1/users/user2/orgs")
	errorReq.SetHeader("Authorization", "Bearer "+parsed.AccessToken)
	errorResp := MakeRequest(t, errorReq, http.StatusForbidden)

	type errorResponse struct {
		Message string `json:"message"`
	}

	errorParsed := new(errorResponse)
	require.NoError(t, json.Unmarshal(errorResp.Body.Bytes(), errorParsed))
	assert.Contains(t, errorParsed.Message, "token does not have at least one of required scope(s), required=[read:user read:organization]")
}

func testOAuthGrantScopesClaimPublicOnlyGroups(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "user2"})

	appBody := api.CreateOAuth2ApplicationOptions{
		Name: "oauth-provider-scopes-test",
		RedirectURIs: []string{
			"https://example.com",
		},
		ConfidentialClient: true,
	}

	appReq := NewRequestWithJSON(t, "POST", "/api/v1/user/applications/oauth2", &appBody).
		AddBasicAuth(user.Name)
	appResp := MakeRequest(t, appReq, http.StatusCreated)

	app := DecodeJSON(t, appResp, &api.OAuth2Application{})

	grant := &auth_model.OAuth2Grant{
		ApplicationID: app.ID,
		UserID:        user.ID,
		Scope:         "openid groups read:user public-only",
	}

	err := db.Insert(t.Context(), grant)
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{"openid", "groups", "read:user", "public-only"}, strings.Split(grant.Scope, " "))

	ctx := loginUser(t, user.Name)

	authorizeURL := fmt.Sprintf("/login/oauth/authorize?client_id=%s&redirect_uri=https://example.com&response_type=code&state=thestate", app.ClientID)
	authorizeReq := NewRequest(t, "GET", authorizeURL)
	authorizeResp := ctx.MakeRequest(t, authorizeReq, http.StatusSeeOther)

	authcode, _, _ := strings.Cut(strings.Split(authorizeResp.Body.String(), "?code=")[1], "&amp")

	accessTokenReq := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     app.ClientID,
		"client_secret": app.ClientSecret,
		"redirect_uri":  "https://example.com",
		"code":          authcode,
	})
	accessTokenResp := ctx.MakeRequest(t, accessTokenReq, http.StatusOK)
	type response struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token,omitempty"`
	}
	parsed := new(response)
	require.NoError(t, json.Unmarshal(accessTokenResp.Body.Bytes(), parsed))
	parts := strings.Split(parsed.IDToken, ".")

	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	type IDTokenClaims struct {
		Groups []string `json:"groups"`
	}

	claims := new(IDTokenClaims)
	require.NoError(t, json.Unmarshal(payload, claims))

	userinfoReq := NewRequest(t, "GET", "/login/oauth/userinfo")
	userinfoReq.SetHeader("Authorization", "Bearer "+parsed.AccessToken)
	userinfoResp := MakeRequest(t, userinfoReq, http.StatusOK)

	type userinfoResponse struct {
		Login  string   `json:"login"`
		Email  string   `json:"email"`
		Groups []string `json:"groups"`
	}

	userinfoParsed := new(userinfoResponse)
	require.NoError(t, json.Unmarshal(userinfoResp.Body.Bytes(), userinfoParsed))
	assert.Contains(t, userinfoParsed.Email, "user2@example.com")

	// test both id_token and call to /login/oauth/userinfo
	for _, publicGroup := range []string{
		"org17",
		"org17:test_team",
		"org3",
		"org3:owners",
		"org3:team1",
		"org3:teamcreaterepo",
	} {
		assert.Contains(t, claims.Groups, publicGroup)
		assert.Contains(t, userinfoParsed.Groups, publicGroup)
	}
	for _, privateGroup := range []string{
		"private_org35",
		"private_org35_team24",
	} {
		assert.NotContains(t, claims.Groups, privateGroup)
		assert.NotContains(t, userinfoParsed.Groups, privateGroup)
	}
}

func testOAuthGrantScopesClaimAllGroups(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "user2"})

	appBody := api.CreateOAuth2ApplicationOptions{
		Name: "oauth-provider-scopes-test",
		RedirectURIs: []string{
			"https://example.com",
		},
		ConfidentialClient: true,
	}

	appReq := NewRequestWithJSON(t, "POST", "/api/v1/user/applications/oauth2", &appBody).
		AddBasicAuth(user.Name)
	appResp := MakeRequest(t, appReq, http.StatusCreated)

	app := DecodeJSON(t, appResp, &api.OAuth2Application{})

	grant := &auth_model.OAuth2Grant{
		ApplicationID: app.ID,
		UserID:        user.ID,
		Scope:         "openid groups",
	}

	err := db.Insert(t.Context(), grant)
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{"openid", "groups"}, strings.Split(grant.Scope, " "))

	ctx := loginUser(t, user.Name)

	authorizeURL := fmt.Sprintf("/login/oauth/authorize?client_id=%s&redirect_uri=https://example.com&response_type=code&state=thestate", app.ClientID)
	authorizeReq := NewRequest(t, "GET", authorizeURL)
	authorizeResp := ctx.MakeRequest(t, authorizeReq, http.StatusSeeOther)

	authcode, _, _ := strings.Cut(strings.Split(authorizeResp.Body.String(), "?code=")[1], "&amp")

	accessTokenReq := NewRequestWithValues(t, "POST", "/login/oauth/access_token", map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     app.ClientID,
		"client_secret": app.ClientSecret,
		"redirect_uri":  "https://example.com",
		"code":          authcode,
	})
	accessTokenResp := ctx.MakeRequest(t, accessTokenReq, http.StatusOK)
	type response struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token,omitempty"`
	}
	parsed := new(response)
	require.NoError(t, json.Unmarshal(accessTokenResp.Body.Bytes(), parsed))
	parts := strings.Split(parsed.IDToken, ".")

	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	type IDTokenClaims struct {
		Groups []string `json:"groups"`
	}

	claims := new(IDTokenClaims)
	require.NoError(t, json.Unmarshal(payload, claims))

	userinfoReq := NewRequest(t, "GET", "/login/oauth/userinfo")
	userinfoReq.SetHeader("Authorization", "Bearer "+parsed.AccessToken)
	userinfoResp := MakeRequest(t, userinfoReq, http.StatusOK)

	type userinfoResponse struct {
		Login  string   `json:"login"`
		Email  string   `json:"email"`
		Groups []string `json:"groups"`
	}

	userinfoParsed := new(userinfoResponse)
	require.NoError(t, json.Unmarshal(userinfoResp.Body.Bytes(), userinfoParsed))
	assert.Contains(t, userinfoParsed.Email, "user2@example.com")

	// test both id_token and call to /login/oauth/userinfo
	for _, group := range []string{
		"org17",
		"org17:test_team",
		"org3",
		"org3:owners",
		"org3:team1",
		"org3:teamcreaterepo",
		"private_org35",
		"private_org35:team24",
	} {
		assert.Contains(t, claims.Groups, group)
		assert.Contains(t, userinfoParsed.Groups, group)
	}
}

func testOAuth2WellKnown(t *testing.T) {
	defer test.MockVariableValue(&setting.AppURL, "https://try.gitea.io/")()
	urlOpenidConfiguration := "/.well-known/openid-configuration"

	t.Run("WellKnown", func(t *testing.T) {
		req := NewRequest(t, "GET", urlOpenidConfiguration)
		resp := MakeRequest(t, req, http.StatusOK)
		respMap := DecodeJSON(t, resp, map[string]any{})
		assert.Equal(t, "https://try.gitea.io", respMap["issuer"])
		assert.Equal(t, "https://try.gitea.io/login/oauth/authorize", respMap["authorization_endpoint"])
		assert.Equal(t, "https://try.gitea.io/login/oauth/access_token", respMap["token_endpoint"])
		assert.Equal(t, "https://try.gitea.io/login/oauth/device_authorization", respMap["device_authorization_endpoint"])
		assert.Equal(t, "https://try.gitea.io/login/oauth/keys", respMap["jwks_uri"])
		assert.Equal(t, "https://try.gitea.io/login/oauth/userinfo", respMap["userinfo_endpoint"])
		assert.Equal(t, "https://try.gitea.io/login/oauth/introspect", respMap["introspection_endpoint"])
		assert.Equal(t, []any{"RS256"}, respMap["id_token_signing_alg_values_supported"])
		assert.Contains(t, respMap["grant_types_supported"], "urn:ietf:params:oauth:grant-type:device_code")
	})

	t.Run("WellKnownWithIssuer", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2.JWTClaimIssuer, "https://try.gitea.io/")()
		req := NewRequest(t, "GET", urlOpenidConfiguration)
		resp := MakeRequest(t, req, http.StatusOK)
		respMap := DecodeJSON(t, resp, map[string]any{})
		assert.Equal(t, "https://try.gitea.io/", respMap["issuer"]) // has trailing by JWTClaimIssuer
		assert.Equal(t, "https://try.gitea.io/login/oauth/authorize", respMap["authorization_endpoint"])
	})

	defer test.MockVariableValue(&setting.OAuth2.Enabled, false)()
	MakeRequest(t, NewRequest(t, "GET", urlOpenidConfiguration), http.StatusNotFound)
}

func addOAuth2Source(t *testing.T, authName string, cfg oauth2.Source) {
	cfg.Provider = util.IfZero(cfg.Provider, "gitea")
	err := auth_model.CreateSource(t.Context(), &auth_model.Source{
		Type:     auth_model.OAuth2,
		Name:     authName,
		IsActive: true,
		Cfg:      &cfg,
	})
	require.NoError(t, err)
}

func createOAuth2MockProvider() *httptest.Server {
	var mockServer *httptest.Server
	mockServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/avatar.png":
			if !strings.HasPrefix(r.Header.Get("User-Agent"), "Gitea ") {
				http.Error(w, "user agent doesn't match", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_ = png.Encode(w, image.NewRGBA(image.Rect(0, 0, 8, 8)))
		case "/.well-known/openid-configuration":
			_, _ = w.Write([]byte(`{
				"issuer": "` + mockServer.URL + `",
				"authorization_endpoint": "` + mockServer.URL + `/authorize",
				"token_endpoint": "` + mockServer.URL + `/token",
				"userinfo_endpoint": "` + mockServer.URL + `/userinfo"
			}`))
		default:
			http.NotFound(w, r)
		}
	}))

	return mockServer
}

func testSignInOauthCallbackSyncSSHKeys(t *testing.T) {
	mockServer := createOAuth2MockProvider()
	defer mockServer.Close()

	ctx := t.Context()
	oauth2Source := oauth2.Source{
		Provider:                      "openidConnect",
		ClientID:                      "test-client-id",
		SSHPublicKeyClaimName:         "sshpubkey",
		FullNameClaimName:             "name",
		OpenIDConnectAutoDiscoveryURL: mockServer.URL + "/.well-known/openid-configuration",
	}
	addOAuth2Source(t, "test-oidc-source", oauth2Source)
	authSource, err := auth_model.GetActiveOAuth2SourceByAuthName(ctx, "test-oidc-source")
	require.NoError(t, err)
	authSourceCfg, ok := authSource.Cfg.(*oauth2.Source)
	require.True(t, ok)

	sshKey1 := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICV0MGX/W9IvLA4FXpIuUcdDcbj5KX4syHgsTy7soVgf"
	sshKey2 := "sk-ssh-ed25519@openssh.com AAAAGnNrLXNzaC1lZDI1NTE5QG9wZW5zc2guY29tAAAAIE7kM1R02+4ertDKGKEDcKG0s+2vyDDcIvceJ0Gqv5f1AAAABHNzaDo="
	sshKey3 := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEHjnNEfE88W1pvBLdV3otv28x760gdmPao3lVD5uAt9"
	cases := []struct {
		testName           string
		mockFullName       string
		mockRawData        map[string]any
		expectedSSHPubKeys []string
	}{
		{
			testName:           "Login1",
			mockFullName:       "FullName1",
			mockRawData:        map[string]any{"sshpubkey": []any{sshKey1 + " any-comment"}},
			expectedSSHPubKeys: []string{sshKey1},
		},
		{
			testName:           "Login2",
			mockFullName:       "FullName2",
			mockRawData:        map[string]any{"sshpubkey": []any{sshKey2 + " any-comment", sshKey3}},
			expectedSSHPubKeys: []string{sshKey2, sshKey3},
		},
		{
			testName:           "Login3",
			mockFullName:       "FullName3",
			mockRawData:        map[string]any{},
			expectedSSHPubKeys: []string{},
		},
	}

	session := emptyTestSession(t)
	for _, c := range cases {
		t.Run(c.testName, func(t *testing.T) {
			defer test.MockVariableValue(&setting.OAuth2Client.Username, "")()
			defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true)()
			defer test.MockVariableValue(&gothic.CompleteUserAuth, func(res http.ResponseWriter, req *http.Request) (goth.User, error) {
				return goth.User{
					Provider: authSourceCfg.Provider,
					UserID:   "oidc-userid",
					Email:    "oidc-email@example.com",
					RawData:  c.mockRawData,
					Name:     c.mockFullName,
				}, nil
			})()
			req := NewRequest(t, "GET", "/user/oauth2/test-oidc-source/callback?code=XYZ&state=XYZ")
			session.MakeRequest(t, req, http.StatusSeeOther)
			user := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "oidc-userid"})
			keys, _, err := db.FindAndCount[asymkey_model.PublicKey](ctx, asymkey_model.FindPublicKeyOptions{
				ListOptions:   db.ListOptionsAll,
				OwnerID:       user.ID,
				LoginSourceID: authSource.ID,
			})
			require.NoError(t, err)
			var sshPubKeys []string
			for _, key := range keys {
				sshPubKeys = append(sshPubKeys, key.Content)
			}
			assert.ElementsMatch(t, c.expectedSSHPubKeys, sshPubKeys)
			assert.Equal(t, c.mockFullName, user.FullName)
		})
	}
}

// Checks if an OAuth provider with spaces within the name does work,
// with the encoding of its names in the URL (PR#37327)
func testOAuthSourceSpecialChars(t *testing.T) {
	mockServer := createOAuth2MockProvider()
	defer mockServer.Close()

	addOAuth2Source(t, "test space", oauth2.Source{
		Provider:                      "openidConnect",
		OpenIDConnectAutoDiscoveryURL: mockServer.URL + "/.well-known/openid-configuration",
	})
	addOAuth2Source(t, "test+plus", oauth2.Source{
		Provider:                      "openidConnect",
		OpenIDConnectAutoDiscoveryURL: mockServer.URL + "/.well-known/openid-configuration",
	})

	testOAuth2 := func(t *testing.T, uri string, statusCode int) {
		req := NewRequest(t, "GET", uri)
		resp := MakeRequest(t, req, statusCode)
		if statusCode == http.StatusTemporaryRedirect {
			assert.NotEmpty(t, resp.Header().Get("Location"))
		} else {
			assert.Empty(t, resp.Header().Get("Location"))
		}
	}

	req := MakeRequest(t, NewRequest(t, "GET", "/user/login"), http.StatusOK)
	doc := NewHTMLParser(t, req.Body)
	var oauth2Links []string
	doc.Find(".external-login-link").Each(func(i int, s *goquery.Selection) {
		oauth2Links = append(oauth2Links, s.AttrOr("href", ""))
	})
	assert.ElementsMatch(t, []string{
		"/user/oauth2/test%20space",
		"/user/oauth2/test+plus",
	}, oauth2Links)

	testOAuth2(t, "/user/oauth2/test%20space", http.StatusTemporaryRedirect)
	testOAuth2(t, "/user/oauth2/test+space", http.StatusNotFound)

	testOAuth2(t, "/user/oauth2/test+plus", http.StatusTemporaryRedirect)
	testOAuth2(t, "/user/oauth2/test%2Bplus", http.StatusTemporaryRedirect)
	testOAuth2(t, "/user/oauth2/test%20plus", http.StatusNotFound)
}
