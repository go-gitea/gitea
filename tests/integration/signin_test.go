// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/modules/translation"
	"gitea.dev/modules/web"
	"gitea.dev/modules/web/middleware"
	"gitea.dev/routers"
	"gitea.dev/routers/web/auth"
	"gitea.dev/services/auth/source/oauth2"
	"gitea.dev/services/auth/source/sspi"
	"gitea.dev/services/context"
	user_service "gitea.dev/services/user"
	"gitea.dev/tests"

	"github.com/markbates/goth"
	"github.com/markbates/goth/gothic"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testLoginFailed(t *testing.T, username, password, message string) {
	session := emptyTestSession(t)
	req := NewRequestWithValues(t, "POST", "/user/login", map[string]string{
		"user_name": username,
		"password":  password,
	})
	resp := session.MakeRequest(t, req, http.StatusOK)

	htmlDoc := NewHTMLParser(t, resp.Body)
	resultMsg := strings.TrimSpace(htmlDoc.doc.Find(".ui.message.flash-message").Text())
	assert.Equal(t, message, resultMsg)
}

func TestSignIn(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	// add new user with user2's email
	user.Name = "testuser"
	user.LowerName = strings.ToLower(user.Name)
	user.ID = 0
	require.NoError(t, db.Insert(t.Context(), user))

	samples := []struct {
		username string
		password string
		message  string
	}{
		{username: "wrongUsername", password: "wrongPassword", message: translation.NewLocale("en-US").TrString("form.username_password_incorrect")},
		{username: "wrongUsername", password: "password", message: translation.NewLocale("en-US").TrString("form.username_password_incorrect")},
		{username: "user15", password: "wrongPassword", message: translation.NewLocale("en-US").TrString("form.username_password_incorrect")},
		{username: "user1@example.com", password: "wrongPassword", message: translation.NewLocale("en-US").TrString("form.username_password_incorrect")},
	}

	for _, s := range samples {
		testLoginFailed(t, s.username, s.password, s.message)
	}

	t.Run("UnusableAuthSource", func(t *testing.T) {
		for _, source := range []*auth_model.Source{
			{Type: auth_model.OAuth2, Name: "test-inactive", Cfg: &oauth2.Source{}},
			{Type: auth_model.SSPI, Name: "test-no-password-support", IsActive: true, Cfg: &sspi.Source{}},
		} {
			require.NoError(t, auth_model.CreateSource(t.Context(), source))
			require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 2, LoginType: source.Type, LoginSource: source.ID}, "login_type", "login_source"))
			testLoginFailed(t, "user2", userPassword, translation.NewLocale("en-US").TrString("form.username_password_incorrect"))
		}
	})
}

func TestSignInWithRememberMe(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	baseURL, _ := url.Parse(setting.AppURL)

	for _, tc := range []struct {
		mode, remember    string
		shown, remembered bool
	}{
		{mode: "checked", remember: "on", shown: true, remembered: true},
		{mode: "unchecked", remember: "false", shown: true, remembered: false},
		{mode: "never", remember: "on", shown: false, remembered: false},
		{mode: "always", remember: "", shown: false, remembered: true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			defer test.MockVariableValue(&setting.LogInRememberMe, tc.mode)()
			doc := NewHTMLParser(t, MakeRequest(t, NewRequest(t, "GET", "/user/login"), http.StatusOK).Body)
			AssertHTMLElement(t, doc, "[type=checkbox][name=remember]", tc.shown)
			AssertHTMLElement(t, doc, "[type=checkbox][name=remember][checked]", tc.mode == "checked")

			session := emptyTestSession(t)
			session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/login", map[string]string{
				"user_name": user.Name,
				"password":  userPassword,
				"remember":  tc.remember,
			}), http.StatusSeeOther)
			c := session.GetRawCookie(setting.CookieRememberName)
			require.Equal(t, tc.remembered, c != nil)
			if !tc.remembered {
				return
			}

			session = emptyTestSession(t)
			session.MakeRequest(t, NewRequest(t, "GET", "/user/settings"), http.StatusSeeOther)
			session.jar.SetCookies(baseURL, []*http.Cookie{c})
			session.MakeRequest(t, NewRequest(t, "GET", "/user/login"), http.StatusSeeOther)
			session.MakeRequest(t, NewRequest(t, "GET", "/user/settings"), http.StatusOK)
		})
	}
}

func TestEnablePasswordSignInFormAndEnablePasskeyAuth(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	mockLinkAccount := func(ctx *context.Context) {
		authSource := auth_model.Source{ID: 1}
		gothUser := goth.User{Email: "invalid-email", Name: "."}
		_ = auth.Oauth2SetLinkAccountData(ctx, auth.LinkAccountData{AuthSourceID: authSource.ID, GothUser: gothUser})
	}

	for _, enabled := range []bool{false, true} {
		t.Run("EnablePasswordSignInForm="+strconv.FormatBool(enabled), func(t *testing.T) {
			defer tests.PrintCurrentTest(t)()
			defer test.MockVariableValue(&setting.Service.EnablePasswordSignInForm, enabled)()

			req := NewRequest(t, "GET", "/user/login")
			resp := MakeRequest(t, req, http.StatusOK)
			doc := NewHTMLParser(t, resp.Body)
			AssertHTMLElement(t, doc, "form[action='/user/login']", enabled)

			postStatus := http.StatusForbidden
			if enabled {
				postStatus = http.StatusOK
			}
			req = NewRequest(t, "POST", "/user/login")
			MakeRequest(t, req, postStatus)

			req = NewRequest(t, "GET", "/user/link_account")
			defer web.RouteMockReset()
			web.RouteMock(web.MockAfterMiddlewares, mockLinkAccount)
			resp = MakeRequest(t, req, http.StatusOK)
			doc = NewHTMLParser(t, resp.Body)
			AssertHTMLElement(t, doc, "form[action='/user/link_account_signin']", enabled)
		})
	}

	for _, enabled := range []bool{false, true} {
		t.Run("EnablePasskeyAuth="+strconv.FormatBool(enabled), func(t *testing.T) {
			defer tests.PrintCurrentTest(t)()
			defer test.MockVariableValue(&setting.Service.EnablePasskeyAuth, enabled)()

			req := NewRequest(t, "GET", "/user/login")
			resp := MakeRequest(t, req, http.StatusOK)
			doc := NewHTMLParser(t, resp.Body)
			AssertHTMLElement(t, doc, ".signin-passkey", enabled)
		})
	}
}

func TestRequireSignInView(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	t.Run("NoRequireSignInView", func(t *testing.T) {
		require.False(t, setting.Service.RequireSignInViewStrict)
		require.False(t, setting.Service.BlockAnonymousAccessExpensive)
		req := NewRequest(t, "GET", "/user2/repo1/src/branch/master")
		MakeRequest(t, req, http.StatusOK)
		req = NewRequest(t, "GET", "/-/ws")
		MakeRequest(t, req, http.StatusUpgradeRequired)

		req = NewRequestWithJSON(t, "POST", "/user2/repo1/markup", &api.MarkupOption{Mode: "comment", Text: "text"})
		MakeRequest(t, req, http.StatusSeeOther)
		loginUser(t, "user2").MakeRequest(t, req, http.StatusOK)
	})
	t.Run("RequireSignInView", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Service.RequireSignInViewStrict, true)()
		defer test.MockVariableValue(&testWebRoutes, routers.NormalRoutes())()
		t.Run("AccessPublicRepo", func(t *testing.T) {
			req := NewRequest(t, "GET", "/user2/repo1/src/branch/master")
			resp := MakeRequest(t, req, http.StatusSeeOther)
			assert.Equal(t, "/user/login?redirect_to=%2Fuser2%2Frepo1%2Fsrc%2Fbranch%2Fmaster", resp.Header().Get("Location"))
			req = NewRequest(t, "GET", "/user2/repo1/src/branch/master").SetHeader("Sec-Fetch-Mode", "cors") // fetch request
			resp = MakeRequest(t, req, http.StatusSeeOther)
			assert.Equal(t, "/user/login", resp.Header().Get("Location"))
		})
		t.Run("UpdateTheme", func(t *testing.T) {
			session := emptyTestSession(t)
			req := NewRequest(t, "POST", "/-/web-theme/apply?theme=gitea-dark")
			session.MakeRequest(t, req, http.StatusOK)
			assert.Equal(t, "gitea-dark", session.GetSiteCookie(middleware.CookieTheme))
		})
	})
	t.Run("BlockAnonymousAccessExpensive", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Service.RequireSignInViewStrict, false)()
		defer test.MockVariableValue(&setting.Service.BlockAnonymousAccessExpensive, true)()
		defer test.MockVariableValue(&testWebRoutes, routers.NormalRoutes())()

		req := NewRequest(t, "GET", "/user2/repo1")
		MakeRequest(t, req, http.StatusOK)
		req = NewRequest(t, "GET", "/-/ws")
		MakeRequest(t, req, http.StatusSeeOther)

		req = NewRequest(t, "GET", "/user2/repo1/src/branch/master")
		resp := MakeRequest(t, req, http.StatusSeeOther)
		assert.Equal(t, "/user/login?redirect_to=%2Fuser2%2Frepo1%2Fsrc%2Fbranch%2Fmaster", resp.Header().Get("Location"))

		req = NewRequest(t, "GET", "/user2/repo1/media/branch/master/README.md")
		MakeRequest(t, req, http.StatusOK)
		req = NewRequest(t, "GET", "/user2/repo1/raw/commit/65f1bf27bc3bf70f64657658635e66094edbcb4d/README.md")
		MakeRequest(t, req, http.StatusOK)
	})
}

func TestSignOut(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("NormalLogout", func(t *testing.T) {
		session := loginUser(t, "user2")

		req := NewRequest(t, "GET", "/user/logout")
		resp := session.MakeRequest(t, req, http.StatusSeeOther)
		assert.Equal(t, "/", resp.Header().Get("Location"))

		// logged out, try to view a private repo, should fail
		req = NewRequest(t, "GET", "/user2/repo2")
		session.MakeRequest(t, req, http.StatusNotFound)
	})

	t.Run("ReverseProxyLogoutRedirect", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Service.EnableReverseProxyAuth, true)()
		defer test.MockVariableValue(&setting.ReverseProxyLogoutRedirect, "/my-sso/logout?return_to=/my-sso/home")()

		session := loginUser(t, "user2")
		req := NewRequest(t, "GET", "/user/logout")
		resp := session.MakeRequest(t, req, http.StatusSeeOther)
		assert.Equal(t, "/my-sso/logout?return_to=/my-sso/home", resp.Header().Get("Location"))

		// logged out, try to view a private repo, should fail
		req = NewRequest(t, "GET", "/user2/repo2")
		session.MakeRequest(t, req, http.StatusNotFound)
	})
}

func TestPasswordChangeEndsOtherSessions(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	changePassword := func(t *testing.T, session *TestSession, link, oldPassword, newPassword string) string {
		t.Helper()
		resp := session.MakeRequest(t, NewRequestWithValues(t, "POST", link, map[string]string{
			"old_password": oldPassword,
			"password":     newPassword,
			"retype":       newPassword,
		}), http.StatusSeeOther)
		return test.RedirectURL(resp)
	}

	oldSession := loginUser(t, "user2")
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	require.NoError(t, user_service.UpdateAuth(t.Context(), user2, &user_service.UpdateAuthOptions{
		Password:           optional.Some("temporary-password"),
		MustChangePassword: optional.Some(true),
	}))
	assert.Equal(t, "/user/login?redirect_to=%2Fuser%2Fsettings%2Fchange_password", changePassword(t, oldSession, "/user/settings/change_password", "", "stolen-password"))

	session := loginUserWithPassword(t, "user2", "temporary-password")
	otherSession := loginUserWithPassword(t, "user2", "temporary-password")
	assert.Equal(t, "/", changePassword(t, session, "/user/settings/change_password", "", "chosen-password"))
	assert.Equal(t, "/user/settings/account", changePassword(t, session, "/user/settings/account", "chosen-password", "final-password"))
	session.MakeRequest(t, NewRequest(t, "GET", "/user/settings"), http.StatusOK)
	otherSession.MakeRequest(t, NewRequest(t, "GET", "/user/settings"), http.StatusSeeOther)
}

func TestLoginRedirectTarget(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	const target = "/user2/repo1/pulls/1"
	const repo = "/user2/repo1"
	const login = "/user/login"
	const cookie = "redirect_to"
	seed := func(t *testing.T) *TestSession {
		t.Helper()
		s := emptyTestSession(t)
		s.MakeRequest(t, NewRequest(t, "GET", login+"?redirect_to="+url.QueryEscape(target)), http.StatusOK)
		require.Equal(t, target, s.GetSiteCookie(cookie))
		return s
	}

	polls := []string{"/user/stopwatches", "/notifications/new"}
	for _, path := range polls {
		for _, mode := range []string{"missing", "cors"} {
			t.Run(strings.TrimPrefix(path, "/")+"/"+mode, func(t *testing.T) {
				s := seed(t)
				req := NewRequest(t, "GET", path).SetHeader("Referer", setting.AppURL+"user2/repo1")
				if mode != "missing" {
					req.SetHeader("Sec-Fetch-Mode", mode)
				}
				resp := s.MakeRequest(t, req, http.StatusUnauthorized)
				assert.Empty(t, resp.Header().Get("Location"))
				assert.Equal(t, target, s.GetSiteCookie(cookie))
			})
		}
	}

	t.Run("DirectNavigation", func(t *testing.T) {
		for _, path := range polls {
			req := NewRequest(t, "GET", path).SetHeader("Sec-Fetch-Mode", "navigate")
			resp := MakeRequest(t, req, http.StatusSeeOther)
			assert.Equal(t, login+"?redirect_to="+url.QueryEscape(path), resp.Header().Get("Location"))
		}
	})

	t.Run("BareLogin", func(t *testing.T) {
		s := seed(t)
		s.MakeRequest(t, NewRequest(t, "GET", login), http.StatusOK)
		assert.Equal(t, target, s.GetSiteCookie(cookie))
	})

	t.Run("NoTarget", func(t *testing.T) {
		s := emptyTestSession(t)
		s.MakeRequest(t, NewRequest(t, "GET", login), http.StatusOK)
		assert.Nil(t, s.GetRawCookie(cookie))
	})

	t.Run("ExplicitTargetWins", func(t *testing.T) {
		s := seed(t)
		s.MakeRequest(t, NewRequest(t, "GET", login+"?redirect_to="+url.QueryEscape(repo)), http.StatusOK)
		assert.Equal(t, repo, s.GetSiteCookie(cookie))
	})

	for _, tc := range []struct {
		name, saved, mode, want string
	}{
		{"NoFetchMetadata", target, "", target},
		{"BackgroundReferer", target, "cors", target},
		{"NavigationReferer", target, "navigate", repo},
		{"NoCookie", "", "", repo},
		{"UnusableCookie", "https://example.invalid/", "", repo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := emptyTestSession(t)
			if tc.saved != "" {
				base, err := url.Parse(setting.AppURL)
				require.NoError(t, err)
				s.jar.SetCookies(base, []*http.Cookie{{Name: cookie, Value: url.QueryEscape(tc.saved), Path: "/"}})
			}
			req := NewRequest(t, "GET", login).SetHeader("Referer", setting.AppURL+"user2/repo1")
			if tc.mode != "" {
				req.SetHeader("Sec-Fetch-Mode", tc.mode)
			}
			s.MakeRequest(t, req, http.StatusOK)
			assert.Equal(t, tc.want, s.GetSiteCookie(cookie))
		})
	}

	t.Run("OAuthCallbackAfterPolling", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2Client.Username, "")()
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true)()
		addOAuth2Source(t, "redirect-test", oauth2.Source{Provider: "gitea", ClientID: "test-client"})
		defer test.MockVariableValue(&gothic.CompleteUserAuth, func(http.ResponseWriter, *http.Request) (goth.User, error) {
			return goth.User{Provider: "gitea", UserID: "redirect-user", Email: "redirect-user@example.com"}, nil
		})()

		s := seed(t)
		poll := s.MakeRequest(t, NewRequest(t, "GET", "/notifications/new"), NoExpectedStatus)
		if poll.Code == http.StatusSeeOther {
			s.MakeRequest(t, NewRequest(t, "GET", poll.Header().Get("Location")), http.StatusOK)
		}
		resp := s.MakeRequest(t, NewRequest(t, "GET", "/user/oauth2/redirect-test/callback?code=test&state=test"), http.StatusSeeOther)
		assert.Equal(t, target, resp.Header().Get("Location"))
		assert.Empty(t, s.GetSiteCookie(cookie))
	})

	t.Run("SignInAfterPolling", func(t *testing.T) {
		s := seed(t)
		s.MakeRequest(t, NewRequest(t, "GET", "/user/stopwatches"), http.StatusUnauthorized)
		s.MakeRequest(t, NewRequest(t, "GET", login), http.StatusOK)
		resp := s.MakeRequest(t, NewRequestWithValues(t, "POST", login, map[string]string{
			"user_name": "user2",
			"password":  userPassword,
		}), http.StatusSeeOther)
		assert.Equal(t, target, resp.Header().Get("Location"))
		assert.Empty(t, s.GetSiteCookie(cookie))
		for _, path := range polls {
			status := s.MakeRequest(t, NewRequest(t, "GET", path), http.StatusOK)
			assert.Contains(t, status.Header().Get("Content-Type"), "application/json")
		}
	})
}
