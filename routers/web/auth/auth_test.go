// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/session"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"
	auth_service "gitea.dev/services/auth"
	"gitea.dev/services/auth/source/oauth2"
	"gitea.dev/services/context"
	"gitea.dev/services/contexttest"

	"github.com/markbates/goth"
	"github.com/markbates/goth/gothic"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func addOAuth2Source(t *testing.T, authName string, cfg oauth2.Source) *auth_model.Source {
	cfg.Provider = util.IfZero(cfg.Provider, "gitea")
	source := &auth_model.Source{
		Type:     auth_model.OAuth2,
		Name:     authName,
		IsActive: true,
		Cfg:      &cfg,
	}
	require.NoError(t, auth_model.CreateSource(t.Context(), source))
	return source
}

func TestWebAuthUserLogin(t *testing.T) {
	ctx, resp := contexttest.MockContext(t, "/user/login")
	SignIn(ctx)
	assert.Equal(t, http.StatusOK, resp.Code)

	ctx, resp = contexttest.MockContext(t, "/user/login")
	ctx.IsSigned = true
	SignIn(ctx)
	assert.Equal(t, http.StatusSeeOther, resp.Code)
	assert.Equal(t, "/", test.RedirectURL(resp))

	ctx, resp = contexttest.MockContext(t, "/user/login?redirect_to=/other")
	ctx.IsSigned = true
	SignIn(ctx)
	assert.Equal(t, "/other", test.RedirectURL(resp))

	ctx, resp = contexttest.MockContext(t, "/user/login")
	ctx.Req.AddCookie(&http.Cookie{Name: "redirect_to", Value: "/other-cookie"})
	ctx.IsSigned = true
	SignIn(ctx)
	assert.Equal(t, "/other-cookie", test.RedirectURL(resp))

	ctx, resp = contexttest.MockContext(t, "/user/login?redirect_to="+url.QueryEscape("https://example.com"))
	ctx.IsSigned = true
	SignIn(ctx)
	assert.Equal(t, "/", test.RedirectURL(resp))
}

func TestWebAuthOAuth2(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true)()

	_ = oauth2.Init(t.Context())
	authSource := addOAuth2Source(t, "dummy+auth's source", oauth2.Source{})

	t.Run("OAuth2MissingField", func(t *testing.T) {
		defer test.MockVariableValue(&gothic.CompleteUserAuth, func(res http.ResponseWriter, req *http.Request) (goth.User, error) {
			return goth.User{Provider: "dummy+auth's source", UserID: "dummy-user"}, nil
		})()
		mockOpt := contexttest.MockContextOption{SessionStore: session.NewMockMemStore("dummy-sid")}
		ctx, resp := contexttest.MockContext(t, "/user/oauth2/..../callback?code=dummy-code", mockOpt)
		ctx.SetPathParamRaw("provider", "dummy+auth%27s%20source")
		SignInOAuthCallback(ctx)
		assert.Equal(t, http.StatusSeeOther, resp.Code)
		assert.Equal(t, "/user/link_account", test.RedirectURL(resp))

		// then the user will be redirected to the link account page, and see a message about the missing fields
		ctx, _ = contexttest.MockContext(t, "/user/link_account", mockOpt)
		LinkAccount(ctx)
		assert.Equal(t, template.HTML("auth.oauth_callback_unable_auto_reg:dummy+auth&#39;s source,email"), ctx.Data["AutoRegistrationFailedPrompt"])
	})

	testCallbackError := func(t *testing.T, isSigned bool, expectedRedirect string) {
		mockOpt := contexttest.MockContextOption{SessionStore: session.NewMockMemStore("dummy-sid")}
		ctx, resp := contexttest.MockContext(t, "/user/oauth2/...../callback", mockOpt)
		ctx.SetPathParamRaw("provider", "dummy+auth%27s%20source")
		ctx.IsSigned = isSigned
		SignInOAuthCallback(ctx)
		assert.Equal(t, http.StatusSeeOther, resp.Code)
		assert.Equal(t, expectedRedirect, test.RedirectURL(resp))
		assert.Contains(t, ctx.Flash.ErrorMsg, "auth.oauth.signin.error.general")
	}

	t.Run("OAuth2CallbackError", func(t *testing.T) {
		testCallbackError(t, true, "/user/login")
	})

	t.Run("OAuth2MissingUserIDIgnoresExistingLink", func(t *testing.T) {
		var userID string
		defer test.MockVariableValue(&gothic.CompleteUserAuth, func(res http.ResponseWriter, req *http.Request) (goth.User, error) {
			return goth.User{UserID: userID}, nil
		})()
		for _, userID = range []string{"", "0"} {
			require.NoError(t, db.Insert(t.Context(), &user_model.ExternalLoginUser{ExternalID: userID, UserID: 2, LoginSourceID: authSource.ID}))
			testCallbackError(t, false, "/user/login")
			testCallbackError(t, true, "/user/settings/security")
		}
	})

	t.Run("RedirectSingleProvider", func(t *testing.T) {
		enablePassword := &setting.Service.EnablePasswordSignInForm
		enablePasskey := &setting.Service.EnablePasskeyAuth
		defer test.MockVariableValue(enablePassword, false)()
		defer test.MockVariableValue(enablePasskey, false)()

		testSignIn := func(t *testing.T, link string, expectedCode int, expectedRedirect string) {
			ctx, resp := contexttest.MockContext(t, link)
			SignIn(ctx)
			assert.Equal(t, expectedCode, resp.Code)
			if expectedCode == http.StatusSeeOther {
				assert.Equal(t, expectedRedirect, test.RedirectURL(resp))
			}
		}
		testSignIn(t, "/user/login", http.StatusSeeOther, "/user/oauth2/dummy+auth%27s%20source")
		testSignIn(t, "/user/login?redirect_to=/", http.StatusSeeOther, "/user/oauth2/dummy+auth%27s%20source?redirect_to=%2F")

		ctx, resp := contexttest.MockContext(t, "/user/login")
		ctx.Flash.Error("dummy-error", true)
		SignIn(ctx)
		assert.Equal(t, http.StatusOK, resp.Code)

		*enablePassword, *enablePasskey = true, false
		testSignIn(t, "/user/login", http.StatusOK, "")
		*enablePassword, *enablePasskey = false, true
		testSignIn(t, "/user/login", http.StatusOK, "")

		*enablePassword, *enablePasskey = false, false
		addOAuth2Source(t, "dummy-auth-source-2", oauth2.Source{})
		testSignIn(t, "/user/login", http.StatusOK, "")
	})

	t.Run("OIDCLogout", func(t *testing.T) {
		var mockServer *httptest.Server
		mockServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/openid-configuration":
				_, _ = w.Write([]byte(`{
				"issuer": "` + mockServer.URL + `",
				"authorization_endpoint": "` + mockServer.URL + `/authorize",
				"token_endpoint": "` + mockServer.URL + `/token",
				"userinfo_endpoint": "` + mockServer.URL + `/userinfo",
				"end_session_endpoint": "https://example.com/oidc-logout?oidc-key=oidc-val"
			}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer mockServer.Close()

		addOAuth2Source(t, "oidc-auth-source", oauth2.Source{
			Provider:                      "openidConnect",
			ClientID:                      "mock-client-id",
			OpenIDConnectAutoDiscoveryURL: mockServer.URL + "/.well-known/openid-configuration",
		})
		authSource, err := auth_model.GetActiveOAuth2SourceByAuthName(t.Context(), "oidc-auth-source")
		require.NoError(t, err)

		oauthUser := &user_model.User{ID: 1, LoginType: auth_model.OAuth2, LoginSource: authSource.ID}

		for _, tc := range []struct {
			name, signInMethod string
			oidcLogout         bool
			redirect           string
		}{
			{"OAuth2SignInRedirectsToOIDC", session.SignInMethodOAuth2, true, "https://example.com/oidc-logout?client_id=mock-client-id&oidc-key=oidc-val&post_logout_redirect_uri=" + url.QueryEscape(setting.AppURL)},
			{"PasswordSignInSkipsOIDC", "", true, "/"},
			{"DisabledSkipsOIDC", session.SignInMethodOAuth2, false, "/"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				defer test.MockVariableValue(&setting.OAuth2Client.OpenIDConnectLogout, tc.oidcLogout)()
				ctx, resp := contexttest.MockContext(t, "/user/logout", contexttest.MockContextOption{SessionStore: session.NewMockMemStore("dummy-sid")})
				ctx.Doer = oauthUser
				require.NoError(t, ctx.Session.Set(session.KeySignInMethod, tc.signInMethod))
				SignOut(ctx)
				assert.Equal(t, http.StatusSeeOther, resp.Code)
				assert.Equal(t, tc.redirect, test.RedirectURL(resp))
			})
		}
	})
}

func TestAutoSignIn(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	autoSignInWithCookie := func(t *testing.T, cookie string) (*context.Context, *httptest.ResponseRecorder, bool) {
		ctx, resp := contexttest.MockContext(t, "/user/login", contexttest.MockContextOption{SessionStore: session.NewMockMemStore("dummy-sid")})
		ctx.Req.AddCookie(&http.Cookie{Name: setting.CookieRememberName, Value: cookie})
		succeeded, err := autoSignIn(ctx)
		require.NoError(t, err)
		return ctx, resp, succeeded
	}

	t.Run("StaleCookie", func(t *testing.T) {
		at, token, err := auth_service.CreateAuthTokenForUserID(t.Context(), 2, "")
		require.NoError(t, err)
		current, currentToken, err := auth_service.RegenerateAuthToken(t.Context(), at)
		require.NoError(t, err)

		_, resp, succeeded := autoSignInWithCookie(t, at.ID+":"+token)
		require.False(t, succeeded)
		for _, cookie := range resp.Result().Cookies() {
			assert.NotEqual(t, setting.CookieRememberName, cookie.Name)
		}
		_, err = auth_service.CheckAuthToken(t.Context(), current.ID+":"+currentToken)
		require.NoError(t, err)
	})

	t.Run("RestoresSignInMethod", func(t *testing.T) {
		at, token, err := auth_service.CreateAuthTokenForUserID(t.Context(), 2, session.SignInMethodOAuth2)
		require.NoError(t, err)
		ctx, _, succeeded := autoSignInWithCookie(t, at.ID+":"+token)
		require.True(t, succeeded)
		assert.Equal(t, session.SignInMethodOAuth2, ctx.Session.Get(session.KeySignInMethod))
	})

	t.Run("RememberMeNeverRejectsCookie", func(t *testing.T) {
		defer test.MockVariableValue(&setting.LogInRememberMe, "never")()
		at, token, err := auth_service.CreateAuthTokenForUserID(t.Context(), 2, "")
		require.NoError(t, err)
		_, resp, succeeded := autoSignInWithCookie(t, at.ID+":"+token)
		require.False(t, succeeded)
		assert.Contains(t, resp.Header().Get("Set-Cookie"), setting.CookieRememberName+"=;")
	})

	t.Run("RemembersSSPI", func(t *testing.T) {
		ctx, _ := contexttest.MockContext(t, "/user/login?remember=true", contexttest.MockContextOption{SessionStore: session.NewMockMemStore("dummy-sid")})
		contexttest.LoadUser(t, ctx, 2)
		ctx.Data["AuthedMethod"] = "sspi"
		SignIn(ctx)
		unittest.AssertExistsAndLoadBean(t, &auth_model.AuthToken{UserID: 2, SignInMethod: "sspi"})
	})
}

func TestLogFailedSignIn(t *testing.T) {
	lc, cleanup := test.NewLogChecker(log.DEFAULT)
	defer cleanup()
	lc.StopMark(`Failed authentication attempt for user2\nforged from 1.2.3.4:5555: user does not exist [name: "user2\nforged\n"]`)

	ctx, _ := contexttest.MockContext(t, "/user/login")
	ctx.Req.RemoteAddr = "1.2.3.4:5555"
	name := "user2\nforged\n"
	logFailedSignIn(ctx, name, user_model.ErrUserNotExist{Name: name})
	_, logged := lc.Check(time.Second)
	assert.True(t, logged)
}

func TestWebAuthOAuth2AutoLinkWithoutAutoRegistration(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	_ = oauth2.Init(t.Context())
	addOAuth2Source(t, "autolink-oauth-source", oauth2.Source{})
	authSource, err := auth_model.GetActiveOAuth2SourceByAuthName(t.Context(), "autolink-oauth-source")
	require.NoError(t, err)

	existingUser := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	runCallback := func(t *testing.T, gothUser goth.User) *httptest.ResponseRecorder {
		t.Helper()
		defer test.MockVariableValue(&gothic.CompleteUserAuth, func(res http.ResponseWriter, req *http.Request) (goth.User, error) {
			return gothUser, nil
		})()
		mockOpt := contexttest.MockContextOption{SessionStore: session.NewMockMemStore("autolink-sid")}
		ctx, resp := contexttest.MockContext(t, "/user/oauth2/autolink-oauth-source/callback?code=dummy-code", mockOpt)
		ctx.SetPathParamRaw("provider", "autolink-oauth-source")
		SignInOAuthCallback(ctx)
		return resp
	}

	t.Run("AutoLinksExistingUserByPrimaryEmailWhenAutoRegDisabled", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, false)()
		defer test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto)()

		resp := runCallback(t, goth.User{
			Provider: "autolink-oauth-source",
			UserID:   "ext-user-id-2",
			Email:    existingUser.Email,
		})
		assert.Equal(t, http.StatusSeeOther, resp.Code)
		assert.Equal(t, "/", test.RedirectURL(resp))

		linked, has, err := user_model.GetExternalLogin(t.Context(), authSource.ID, "ext-user-id-2")
		require.NoError(t, err)
		require.True(t, has)
		assert.Equal(t, existingUser.ID, linked.UserID)
	})

	t.Run("AutoLinksWhenAllowOnlyInternalRegistrationEnabled", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Service.AllowOnlyInternalRegistration, true)()
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, false)()
		defer test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto)()

		otherUser := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
		resp := runCallback(t, goth.User{
			Provider: "autolink-oauth-source",
			UserID:   "ext-user-id-5",
			Email:    otherUser.Email,
		})
		assert.Equal(t, http.StatusSeeOther, resp.Code)
		assert.Equal(t, "/", test.RedirectURL(resp))

		linked, has, err := user_model.GetExternalLogin(t.Context(), authSource.ID, "ext-user-id-5")
		require.NoError(t, err)
		require.True(t, has)
		assert.Equal(t, otherUser.ID, linked.UserID)
	})

	t.Run("DoesNotRegisterUnknownUserWhenAutoRegDisabled", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, false)()
		defer test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto)()

		resp := runCallback(t, goth.User{
			Provider: "autolink-oauth-source",
			UserID:   "ext-unknown-user",
			Email:    "unknown-autolink@example.com",
		})
		assert.Equal(t, http.StatusSeeOther, resp.Code)
		assert.Equal(t, "/user/link_account", test.RedirectURL(resp))
		unittest.AssertNotExistsBean(t, &user_model.User{Email: "unknown-autolink@example.com"})
	})

	t.Run("DoesNotAutoLinkWhenAccountLinkingIsLogin", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, false)()
		defer test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingLogin)()

		otherUser := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
		resp := runCallback(t, goth.User{
			Provider: "autolink-oauth-source",
			UserID:   "ext-user-id-4",
			Email:    otherUser.Email,
		})
		assert.Equal(t, http.StatusSeeOther, resp.Code)
		assert.Equal(t, "/user/link_account", test.RedirectURL(resp))
		_, has, err := user_model.GetExternalLogin(t.Context(), authSource.ID, "ext-user-id-4")
		require.NoError(t, err)
		assert.False(t, has)
	})

	t.Run("DoesNotAutoLinkWithoutExternalUserID", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, false)()
		defer test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto)()

		otherUser := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
		resp := runCallback(t, goth.User{
			Provider: "autolink-oauth-source",
			UserID:   "",
			Email:    otherUser.Email,
		})
		assert.Equal(t, http.StatusSeeOther, resp.Code)
		assert.Equal(t, "/user/login", test.RedirectURL(resp))
	})
}
