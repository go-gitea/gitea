// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/services/auth/source/oauth2"
	"gitea.dev/tests"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/builder"
)

func TestAuthOAuth2Flows(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// TestMigrateAzureADV2ToOIDC simulates a login source migration from the Azure AD V2 OAuth2 provider to the OpenID Connect provider,
	// and verifies that setting ExternalIDClaim = "oid" restores account continuity.
	//
	// Background: Azure AD V2 (goth's azureadv2 provider) fetches the user profile from Microsoft Graph API (/v1.0/me)
	// and uses the "id" field - the stable Object ID (OID) - as gothUser.UserID. That OID is stored as ExternalID in external_login_user.
	//
	// When the admin migrates the same source to OpenID Connect, the goth openidConnect provider defaults to ["sub"] for UserIdClaims.
	// Azure AD's "sub" is pairwise (unique per application), so it differs from the OID that was previously stored,
	// causing every existing user to appear as a new account.
	//
	// Setting ExternalIDClaim = "oid" on the OIDC source overrides UserIdClaims to ["oid"],
	// so the same OID is extracted and matched against the existing rows, restoring continuity.
	t.Run("MigrateAzureADV2ToOIDC", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true)()
		// Use UserID (gothUser.UserID) as the Gitea username so that different ExternalID values produce different, non-conflicting usernames.
		defer test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameUserid)()

		const (
			sourceName = "test-migrate-azure"

			// oidValue is the stable Azure AD Object ID, used as ExternalID by the Azure AD V2 provider.
			oidValue = "oid-object-id-stable"

			// subValue is the pairwise sub issued by Azure AD for OpenID Connect; it differs from oidValue and would produce a separate account if used.
			subValue = "sub-pairwise-value"
		)

		// The fake OIDC server issues tokens containing both sub and oid claims, mirroring what Azure AD v2.0 returns.
		srv := newFakeOIDCServer(t, FakeOIDCConfig{Sub: subValue, OID: oidValue})

		// --- Step 1: Establish the legacy Azure AD V2 state ---
		// Create an azureadv2 auth source. In production this would have been the source used before the migration.
		addOAuth2Source(t, sourceName, oauth2.Source{
			Provider:     "azureadv2",
			ClientID:     "test-client-id",
			ClientSecret: "test-client-secret",
			CustomURLMapping: &oauth2.CustomURLMapping{
				Tenant: "test-tenant-id",
			},
		})
		authSource, err := auth_model.GetActiveOAuth2SourceByAuthName(t.Context(), sourceName)
		require.NoError(t, err)

		// Create a user to represent the "legacy" account that was originally registered through the Azure AD V2 provider.
		legacyUser := &user_model.User{
			Name:  "legacy-azure-user",
			Email: "legacy-azure-user@example.com",
		}
		require.NoError(t, user_model.CreateUser(t.Context(), legacyUser, &user_model.Meta{}))
		require.NoError(t, user_model.LinkExternalToUser(t.Context(), legacyUser, &user_model.ExternalLoginUser{
			ExternalID:    oidValue,
			UserID:        legacyUser.ID,
			LoginSourceID: authSource.ID,
			Provider:      authSource.Name,
		}))

		// --- Step 2: Migrate the source to OIDC without ExternalIDClaim ---
		// The provider type of the OAuth2 source is changed from azureadv2 to openidConnect.
		// Without ExternalIDClaim the goth provider defaults to "sub", which does not match the stored OID, so every sign-in creates a fresh account.
		authSource.Cfg = &oauth2.Source{
			Provider:                      "openidConnect",
			ClientID:                      "test-client-id",
			ClientSecret:                  "test-client-secret",
			OpenIDConnectAutoDiscoveryURL: srv.URL + "/.well-known/openid-configuration",
			// ExternalIDClaim intentionally not set; goth defaults to "sub".
		}
		err = auth_model.UpdateSource(t.Context(), authSource)
		require.NoError(t, err)

		t.Run("without ExternalIDClaim: legacy user is NOT matched", func(t *testing.T) {
			// Confirm the external user with ExternalID=subValue doesn't exist.
			unittest.AssertNotExistsBean(t, &user_model.ExternalLoginUser{ExternalID: subValue, LoginSourceID: authSource.ID}, unittest.OrderBy("external_id ASC"))

			doOIDCSignIn(t, sourceName)

			// "sub" is now the ExternalID - a new user was auto-registered.
			subEntry := unittest.AssertExistsAndLoadBean(t, &user_model.ExternalLoginUser{ExternalID: subValue, LoginSourceID: authSource.ID}, unittest.OrderBy("external_id ASC"))
			// The auto-registered user is NOT the legacy user.
			assert.NotEqual(t, legacyUser.ID, subEntry.UserID)
		})

		// --- Step 3: Set ExternalIDClaim = "oid" to restore account continuity ---
		// Set ExternalIDClaim = "oid" so that the OIDC source extracts the same Object ID that the Azure AD V2 provider previously stored.
		oauth2Source, ok := authSource.Cfg.(*oauth2.Source)
		require.True(t, ok)
		oauth2Source.ExternalIDClaim = "oid"
		err = auth_model.UpdateSource(t.Context(), authSource)
		require.NoError(t, err)

		t.Run("with ExternalIDClaim=oid: legacy user IS matched", func(t *testing.T) {
			// Confirm the legacy oid row has no RawData yet - it was created directly via LinkExternalToUser in setup, without going through an OAuth flow.
			oidEntry := unittest.AssertExistsAndLoadBean(t, &user_model.ExternalLoginUser{ExternalID: oidValue, LoginSourceID: authSource.ID}, unittest.OrderBy("external_id ASC"))
			require.Nil(t, oidEntry.RawData)

			doOIDCSignIn(t, sourceName)

			// After sign-in, RawData should contain both "oid" and "name".
			oidEntry = unittest.AssertExistsAndLoadBean(t, &user_model.ExternalLoginUser{ExternalID: oidValue, LoginSourceID: authSource.ID}, unittest.OrderBy("external_id ASC"))
			assert.Equal(t, oidValue, oidEntry.RawData["oid"])
			assert.Equal(t, "OIDC Test User", oidEntry.RawData["name"])

			// The matched user must still be the original legacy user.
			assert.Equal(t, legacyUser.ID, oidEntry.UserID)
		})
	})

	t.Run("OIDCIgnoresStaleExternalLoginLinks", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true)()
		defer test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto)()
		defer test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail)()

		for _, tc := range []struct {
			name, sourceName, sub, userName string
			staleUserID                     int64
		}{
			{"organization", "test-oidc-stale-org-link", "oidc-stale-org-link-sub", "guizar_m", 3},
			// link the external account to a user id that does not exist, simulating a deleted user
			{"deleted user", "test-oidc-stale-deleted", "oidc-stale-deleted-link-sub", "guizar_d", 999999},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := newFakeOIDCServer(t, FakeOIDCConfig{Sub: tc.sub, OID: tc.sub + "-oid", Email: tc.userName + "@example.com", Name: "OIDC Test User"})
				addOAuth2Source(t, tc.sourceName, oauth2.Source{
					Provider:                      "openidConnect",
					ClientID:                      "test-client-id",
					ClientSecret:                  "test-client-secret",
					OpenIDConnectAutoDiscoveryURL: srv.URL + "/.well-known/openid-configuration",
				})
				authSource, err := auth_model.GetActiveOAuth2SourceByAuthName(t.Context(), tc.sourceName)
				require.NoError(t, err)
				correctUser := &user_model.User{Name: tc.userName, Email: tc.userName + "@example.com"}
				require.NoError(t, user_model.CreateUser(t.Context(), correctUser, &user_model.Meta{}))

				staleUser := &user_model.User{ID: tc.staleUserID}
				if tc.staleUserID == 3 {
					staleUser = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3, Type: user_model.UserTypeOrganization})
				}
				require.NoError(t, user_model.LinkExternalToUser(t.Context(), staleUser, &user_model.ExternalLoginUser{
					ExternalID:    tc.sub,
					UserID:        staleUser.ID,
					LoginSourceID: authSource.ID,
					Provider:      authSource.Name,
				}))
				doOIDCSignIn(t, authSource.Name)
				// external_login_user has no "id" column, so order by the primary key instead
				externalLink := unittest.AssertExistsAndLoadBean(t, &user_model.ExternalLoginUser{ExternalID: tc.sub, LoginSourceID: authSource.ID}, unittest.OrderBy("external_id ASC"))
				assert.Equal(t, correctUser.ID, externalLink.UserID)
				assert.Equal(t, correctUser.Email, externalLink.Email)
				assert.Equal(t, "OIDC Test User", externalLink.Name)
			})
		}
	})

	// an inactive user can only be reactivated when who was disabled by auto-sync
	t.Run("OAuth2CallbackReactivationGating", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true)()
		defer test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameUserid)()

		srv := newFakeOIDCServer(t, FakeOIDCConfig{Sub: "test-sub", Email: "test@example.com", Name: "Test User"})
		addOAuth2Source(t, "test-oauth-source", oauth2.Source{
			Provider:                      "openidConnect",
			ClientID:                      "test-client-id",
			ClientSecret:                  "test-client-secret",
			OpenIDConnectAutoDiscoveryURL: srv.URL + "/.well-known/openid-configuration",
		})
		authSource, err := auth_model.GetActiveOAuth2SourceByAuthName(t.Context(), "test-oauth-source")
		require.NoError(t, err)

		u := &user_model.User{Name: "test-user", Email: "test@example.com"}
		require.NoError(t, user_model.CreateUser(t.Context(), u, &user_model.Meta{}))

		extLink := &user_model.ExternalLoginUser{
			UserID:        u.ID,
			LoginSourceID: authSource.ID,
			Provider:      authSource.Name,
			ExternalID:    "test-sub",
		}
		require.NoError(t, user_model.LinkExternalToUser(t.Context(), u, extLink))

		prepareUserExternalLink := func(t *testing.T, accessToken, refreshToken string, expiresAt time.Time) {
			err := user_model.UpdateUserCols(t.Context(), &user_model.User{ID: u.ID, IsActive: false}, "is_active")
			require.NoError(t, err)
			_, err = db.GetEngine(t.Context()).Where(builder.Eq{"user_id": u.ID}).Cols("access_token", "refresh_token", "expires_at").
				Update(&user_model.ExternalLoginUser{AccessToken: accessToken, RefreshToken: refreshToken, ExpiresAt: expiresAt})
			require.NoError(t, err)
			require.False(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: u.ID}).IsActive)
		}

		t.Run("admin-disabled user is not reactivated", func(t *testing.T) {
			prepareUserExternalLink(t, "an-access-token", "non-empty-refresh-token", time.Now().Add(time.Hour))
			doOIDCSignIn(t, authSource.Name)
			after := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: u.ID})
			assert.False(t, after.IsActive, "OAuth callback must not re-enable an administrator-disabled account")
		})

		t.Run("admin-disabled user without refresh token is not reactivated", func(t *testing.T) {
			// GitHub / OIDC-without-offline_access sources never store a refresh token, so a
			// stored access token (and no refresh token) is the normal admin-disabled state
			prepareUserExternalLink(t, "an-access-token", "" /* no refresh token */, time.Now().Add(time.Hour))
			doOIDCSignIn(t, authSource.Name)
			after := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: u.ID})
			assert.False(t, after.IsActive, "OAuth callback must not re-enable an admin-disabled account on a no-refresh-token source")
		})

		t.Run("auto-sync-disabled user is reactivated", func(t *testing.T) {
			// the auto-sync cron clears all three token fields when it disables a user
			prepareUserExternalLink(t, "", "", time.Time{})
			doOIDCSignIn(t, authSource.Name)
			after := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: u.ID})
			assert.True(t, after.IsActive, "OAuth callback must reactivate a sync-disabled account on successful login")
		})
	})

	// TestOAuth2GroupClaimsAppliedOnFirstLogin verifies that group claims from OAuth2/OIDC
	// are correctly applied to newly created users on the first login
	t.Run("OAuth2GroupClaimsAppliedOnFirstLogin", func(t *testing.T) {
		// Enable auto-registration to ensure first login creates user with group claims
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true)()
		// Use sub claim as username for deterministic user naming
		defer test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameUserid)()

		tt := []struct {
			Name         string
			IsAdmin      bool
			IsRestricted bool
			SourceName   string
		}{
			{
				Name:         "user in both admin and restricted groups",
				IsAdmin:      true,
				IsRestricted: true,
				SourceName:   "test-group-claims",
			},
			{
				Name:         "no groups",
				IsAdmin:      false,
				IsRestricted: false,
				SourceName:   "test-no-groups",
			},
		}
		for _, tc := range tt {
			t.Run(tc.Name, func(t *testing.T) {
				// Set up OIDC server with group claims
				srv := newFakeOIDCServer(t, FakeOIDCConfig{
					Sub:    tc.SourceName,
					Email:  tc.SourceName + "@example.com",
					Name:   "Test User",
					Groups: []string{"admins", "restricted-users"},
				})

				// Ensure it's the first login so no user in database
				unittest.AssertNotExistsBean(t, &user_model.User{Name: tc.SourceName})

				addOAuth2Source(t, tc.SourceName, newOIDCSource(srv, tc.IsAdmin, tc.IsRestricted))

				doOIDCSignIn(t, tc.SourceName)

				user := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: tc.SourceName})
				assert.Equal(t, tc.IsAdmin, user.IsAdmin)
				assert.Equal(t, tc.IsRestricted, user.IsRestricted)
				assert.Equal(t, auth_model.OAuth2, user.LoginType)
			})
		}
	})

	// TestOAuth2GroupClaimsManualLinking tests that group claims are applied correctly
	// when a user goes through the manual linking flow (auto-registration disabled).
	t.Run("OAuth2GroupClaimsManualLinking", func(t *testing.T) {
		// Disable auto-registration to force manual linking flow
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, false)()
		defer test.MockVariableValue(&setting.Service.AllowOnlyInternalRegistration, false)()

		tt := []struct {
			Name         string
			IsAdmin      bool
			IsRestricted bool
			SourceName   string
		}{
			{
				Name:         "user in both admin and restricted groups",
				IsAdmin:      true,
				IsRestricted: true,
				SourceName:   "test-group-claims-link",
			},
			{
				Name:         "no groups",
				IsAdmin:      false,
				IsRestricted: false,
				SourceName:   "test-no-groups-link",
			},
		}

		for _, tc := range tt {
			t.Run(tc.Name, func(t *testing.T) {
				srv := newFakeOIDCServer(t, FakeOIDCConfig{
					Sub:    tc.SourceName,
					Email:  tc.SourceName + "@example.com",
					Name:   "Manual User",
					Groups: []string{"admins", "restricted-users"},
				})
				addOAuth2Source(t, tc.SourceName, newOIDCSource(srv, tc.IsAdmin, tc.IsRestricted))
				unittest.AssertNotExistsBean(t, &user_model.User{Name: tc.SourceName})
				session := emptyTestSession(t)
				resp := session.MakeRequest(t, NewRequest(t, "GET", "/user/oauth2/"+tc.SourceName), http.StatusTemporaryRedirect)

				location := resp.Header().Get("Location")
				u, err := url.Parse(location)
				require.NoError(t, err)
				state := u.Query().Get("state")
				require.NotEmpty(t, state, "redirect to OIDC provider must include state")

				callbackURL := fmt.Sprintf("/user/oauth2/%s/callback?code=test-code&state=%s", tc.SourceName, url.QueryEscape(state))
				session.MakeRequest(t, NewRequest(t, "GET", callbackURL), http.StatusSeeOther)

				// Submit the form to create a new account
				linkAccountResp := session.MakeRequest(t, NewRequest(t, "GET", "/user/link_account"), http.StatusOK)
				// Verify we're on the link account page
				assert.Contains(t, linkAccountResp.Body.String(), "link_account")

				// Use NewRequestWithValues to POST form data (no CSRF needed in tests)
				// Field names are lowercase in HTML forms: user_name, email, password, retype
				req := NewRequestWithValues(t, "POST", "/user/link_account_signup", map[string]string{
					"user_name": tc.SourceName,
					"email":     tc.SourceName + "@example.com",
					"password":  "", // AllowOnlyExternalRegistration means no password needed
					"retype":    "",
				})
				session.MakeRequest(t, req, http.StatusSeeOther)

				user := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: tc.SourceName})
				assert.Equal(t, tc.IsAdmin, user.IsAdmin)
				assert.Equal(t, tc.IsRestricted, user.IsRestricted)
				assert.Equal(t, auth_model.OAuth2, user.LoginType)
			})
		}
	})

	t.Run("OAuth2TwoFactor", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true)()
		defer test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto)()
		defer test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail)()

		for _, linked := range []bool{false, true} {
			t.Run(fmt.Sprintf("linked=%v", linked), func(t *testing.T) {
				userName := fmt.Sprintf("oidc-2fa-%v", linked)
				sourceName, sub, email := "test-"+userName, "sub-"+userName, userName+"@example.com"

				srv := newFakeOIDCServer(t, FakeOIDCConfig{Sub: sub, Email: email, Groups: []string{"admins"}})
				addOAuth2Source(t, sourceName, newOIDCSource(srv, true, false))
				authSource, err := auth_model.GetActiveOAuth2SourceByAuthName(t.Context(), sourceName)
				require.NoError(t, err)

				localUser := &user_model.User{Name: userName, Email: email}
				require.NoError(t, user_model.CreateUser(t.Context(), localUser, &user_model.Meta{}))
				if linked {
					require.NoError(t, user_model.LinkExternalToUser(t.Context(), localUser, &user_model.ExternalLoginUser{
						ExternalID: sub, UserID: localUser.ID, LoginSourceID: authSource.ID, Provider: "openidConnect",
					}))
				}

				otpKey, err := totp.Generate(totp.GenerateOpts{SecretSize: 40, Issuer: "gitea-test", AccountName: localUser.Name})
				require.NoError(t, err)
				tfa := &auth_model.TwoFactor{UID: localUser.ID}
				require.NoError(t, tfa.SetSecret(otpKey.Secret()))
				scratchToken, err := tfa.GenerateScratchToken()
				require.NoError(t, err)
				require.NoError(t, auth_model.NewTwoFactor(t.Context(), tfa))

				firstFactor := func() *TestSession {
					session := emptyTestSession(t)
					resp := session.MakeRequest(t, NewRequest(t, "GET", "/user/oauth2/"+sourceName+util.Iif(linked, "", "?remember=false")), http.StatusTemporaryRedirect)
					u, err := url.Parse(resp.Header().Get("Location"))
					require.NoError(t, err)
					callbackURL := fmt.Sprintf("/user/oauth2/%s/callback?code=test-code&state=%s", sourceName, url.QueryEscape(u.Query().Get("state")))
					resp = session.MakeRequest(t, NewRequest(t, "GET", callbackURL), http.StatusSeeOther)
					assert.Contains(t, resp.Header().Get("Location"), "/user/two_factor")
					return session
				}

				session := firstFactor()
				assert.False(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: localUser.ID}).IsAdmin)
				externalLink := &user_model.ExternalLoginUser{ExternalID: sub, LoginSourceID: authSource.ID}
				if !linked {
					unittest.AssertCount(t, externalLink, 0)
				}

				// a second factor answered too late applies nothing and keeps the scratch code
				unmockTime := timeutil.MockSet(time.Now().Add(time.Hour))
				resp := session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/two_factor/scratch", map[string]string{"token": scratchToken}), http.StatusOK)
				unmockTime()
				assert.Equal(t, "/user/login", test.RedirectURL(resp))
				assert.False(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: localUser.ID}).IsAdmin)
				assert.True(t, unittest.AssertExistsAndLoadBean(t, &auth_model.TwoFactor{UID: localUser.ID}).VerifyScratchToken(scratchToken))

				session = firstFactor()
				passcode, err := totp.GenerateCode(otpKey.Secret(), time.Now())
				require.NoError(t, err)
				session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/two_factor", map[string]string{"passcode": passcode}), http.StatusSeeOther)
				assert.True(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: localUser.ID}).IsAdmin)
				assert.Equal(t, localUser.ID, unittest.AssertExistsAndLoadBean(t, externalLink, unittest.OrderBy("external_id ASC")).UserID)
				unittest.AssertCount(t, &auth_model.AuthToken{UserID: localUser.ID, SignInMethod: "oauth2"}, util.Iif(linked, 1, 0))
				session.MakeRequest(t, NewRequest(t, "GET", "/user/settings"), http.StatusOK)
			})
		}
	})

	// "Skip local 2FA" of an OAuth2 source only applies to its OAuth2 sign-in, its users' passwords are checked by the local db
	t.Run("SkipLocalTwoFAOnlyForOAuth2SignIn", func(t *testing.T) {
		const sourceName, sub, otpSecret = "oauth-skip-2fa", "skip-2fa-sub", "JBSWY3DPEHPK3PXP"
		srv := newFakeOIDCServer(t, FakeOIDCConfig{Sub: sub})
		cfg := newOIDCSource(srv, false, false)
		authSource := &auth_model.Source{Type: auth_model.OAuth2, Name: sourceName, IsActive: true, TwoFactorPolicy: "skip", Cfg: &cfg}
		require.NoError(t, auth_model.CreateSource(t.Context(), authSource))

		u := &user_model.User{Name: "oauth-skip-2fa", Email: sub + "@example.com", Passwd: userPassword, LoginType: auth_model.OAuth2, LoginSource: authSource.ID, LoginName: sub}
		require.NoError(t, user_model.CreateUser(t.Context(), u, &user_model.Meta{}))
		require.NoError(t, user_model.LinkExternalToUser(t.Context(), u, &user_model.ExternalLoginUser{
			ExternalID: sub, UserID: u.ID, LoginSourceID: authSource.ID, Provider: "openidConnect",
		}))
		tfa := &auth_model.TwoFactor{UID: u.ID}
		require.NoError(t, tfa.SetSecret(otpSecret))
		require.NoError(t, auth_model.NewTwoFactor(t.Context(), tfa))

		session := emptyTestSession(t)
		resp := session.MakeRequest(t, NewRequest(t, "GET", "/user/oauth2/"+sourceName), http.StatusTemporaryRedirect)
		location, err := url.Parse(resp.Header().Get("Location"))
		require.NoError(t, err)
		callbackURL := fmt.Sprintf("/user/oauth2/%s/callback?code=test-code&state=%s", sourceName, url.QueryEscape(location.Query().Get("state")))
		resp = session.MakeRequest(t, NewRequest(t, "GET", callbackURL), http.StatusSeeOther)
		assert.NotContains(t, resp.Header().Get("Location"), "/user/two_factor")
		unittest.AssertExistsAndLoadBean(t, &auth_model.AuthToken{UserID: u.ID, SignInMethod: "oauth2"})
		session.MakeRequest(t, NewRequest(t, "GET", "/user/settings"), http.StatusOK)

		passwordSession := emptyTestSession(t)
		req := NewRequestWithValues(t, "POST", "/user/login", map[string]string{"user_name": u.Name, "password": userPassword})
		resp = passwordSession.MakeRequest(t, req, http.StatusSeeOther)
		assert.Contains(t, resp.Header().Get("Location"), "/user/two_factor")
		passwordSession.MakeRequest(t, NewRequest(t, "GET", "/user/settings"), http.StatusSeeOther)

		MakeRequest(t, NewRequest(t, "GET", "/api/v1/user").AddBasicAuth(u.Name), http.StatusUnauthorized)
		passcode, err := totp.GenerateCode(otpSecret, time.Now())
		require.NoError(t, err)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/user").AddBasicAuth(u.Name).SetHeader("X-Gitea-OTP", passcode), http.StatusOK)
	})

	t.Run("AutoRegistrationConflictAsksForLogin", func(t *testing.T) {
		defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true)()
		defer test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto)()
		defer test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail)()

		for sourceName, email := range map[string]string{
			"conflict-user-name":       "user2@other.example",
			"conflict-org-name":        "org3@other.example",
			"conflict-secondary-email": "user101@example.com",
		} {
			t.Run(sourceName, func(t *testing.T) {
				srv := newFakeOIDCServer(t, FakeOIDCConfig{Sub: sourceName, Email: email})
				addOAuth2Source(t, sourceName, newOIDCSource(srv, false, false))

				session := emptyTestSession(t)
				resp := session.MakeRequest(t, NewRequest(t, "GET", "/user/oauth2/"+sourceName), http.StatusTemporaryRedirect)
				u, err := url.Parse(resp.Header().Get("Location"))
				require.NoError(t, err)
				callbackURL := fmt.Sprintf("/user/oauth2/%s/callback?code=test-code&state=%s", sourceName, url.QueryEscape(u.Query().Get("state")))
				resp = session.MakeRequest(t, NewRequest(t, "GET", callbackURL), http.StatusSeeOther)
				assert.Equal(t, "/user/link_account", resp.Header().Get("Location"))
				session.MakeRequest(t, NewRequest(t, "GET", "/user/settings"), http.StatusSeeOther)
				unittest.AssertNotExistsBean(t, &user_model.ExternalLoginUser{ExternalID: sourceName}, unittest.OrderBy("external_id"))
			})
		}
	})

	// a security key must be challenged on every path that issues a session, not just the password login
	t.Run("WebAuthnSecondFactorRequired", func(t *testing.T) {
		newWebAuthnUser := func(t *testing.T, name string) *user_model.User {
			u := &user_model.User{Name: name, Email: name + "@example.com"}
			require.NoError(t, user_model.CreateUser(t.Context(), u, &user_model.Meta{}))
			_, err := auth_model.CreateCredential(t.Context(), u.ID, "test-key", &webauthn.Credential{ID: []byte(name)})
			require.NoError(t, err)
			return u
		}

		assertOAuth2Challenged := func(t *testing.T, sourceName string) {
			session := emptyTestSession(t)
			resp := session.MakeRequest(t, NewRequest(t, "GET", "/user/oauth2/"+sourceName), http.StatusTemporaryRedirect)
			u, err := url.Parse(resp.Header().Get("Location"))
			require.NoError(t, err)
			state := u.Query().Get("state")
			require.NotEmpty(t, state)

			callbackURL := fmt.Sprintf("/user/oauth2/%s/callback?code=test-code&state=%s", sourceName, url.QueryEscape(state))
			resp = session.MakeRequest(t, NewRequest(t, "GET", callbackURL), http.StatusSeeOther)
			assert.Contains(t, resp.Header().Get("Location"), "/user/webauthn")
			session.MakeRequest(t, NewRequest(t, "GET", "/user/settings"), http.StatusSeeOther) // the redirect alone does not prove no session was issued
		}

		t.Run("OAuth2AutoLink", func(t *testing.T) {
			defer test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true)()
			defer test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto)()
			defer test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail)()

			const sourceName, sub = "oauth-autolink-webauthn", "autolink-sub"
			u := newWebAuthnUser(t, "autolink-webauthn")
			srv := newFakeOIDCServer(t, FakeOIDCConfig{Sub: sub, Email: u.Email, Name: u.Name})
			addOAuth2Source(t, sourceName, newOIDCSource(srv, false, false))
			assertOAuth2Challenged(t, sourceName)
		})

		t.Run("OAuth2LinkedIdentity", func(t *testing.T) {
			const sourceName, sub = "oauth-signin-webauthn", "signin-sub"
			u := newWebAuthnUser(t, "signin-webauthn")
			srv := newFakeOIDCServer(t, FakeOIDCConfig{Sub: sub, Email: u.Email, Name: u.Name})
			addOAuth2Source(t, sourceName, newOIDCSource(srv, false, false))
			authSource, err := auth_model.GetActiveOAuth2SourceByAuthName(t.Context(), sourceName)
			require.NoError(t, err)
			require.NoError(t, user_model.LinkExternalToUser(t.Context(), u, &user_model.ExternalLoginUser{
				ExternalID: sub, UserID: u.ID, LoginSourceID: authSource.ID, Provider: "openidConnect",
			}))
			assertOAuth2Challenged(t, sourceName)
		})

		t.Run("PasswordReset", func(t *testing.T) {
			u := newWebAuthnUser(t, "reset-webauthn")
			code := user_model.GenerateUserTimeLimitCode(&user_model.TimeLimitCodeOptions{Purpose: user_model.TimeLimitCodeResetPassword}, u)
			session := emptyTestSession(t)
			req := NewRequestWithValues(t, "POST", "/user/recover_account", map[string]string{"code": code, "password": "new-Password!1"})
			resp := session.MakeRequest(t, req, http.StatusSeeOther)
			assert.Contains(t, resp.Header().Get("Location"), "/user/webauthn")
			session.MakeRequest(t, NewRequest(t, "GET", "/user/settings"), http.StatusSeeOther)
		})
	})
}

// FakeOIDCConfig holds configuration for the fake OIDC server used in tests.
type FakeOIDCConfig struct {
	Sub    string
	OID    string
	Email  string
	Name   string
	Groups []string
}

// newFakeOIDCServer starts a httptest.Server that implements the minimum OIDC endpoints needed to complete a sign-in flow
func newFakeOIDCServer(t *testing.T, cfg FakeOIDCConfig) *httptest.Server {
	t.Helper()

	// Set defaults for backward compatibility with existing tests
	if cfg.Email == "" {
		cfg.Email = cfg.Sub + "@example.com"
	}
	if cfg.Name == "" {
		cfg.Name = "OIDC Test User"
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration": // discovery document
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer":                 srv.URL,
				"authorization_endpoint": srv.URL + "/authorize",
				"token_endpoint":         srv.URL + "/token",
				"userinfo_endpoint":      srv.URL + "/userinfo",
			})
		case "/token": // returns an ID token with both "sub" and "oid" claims so tests can verify which one ends up as ExternalID
			claims := map[string]any{
				"iss":   srv.URL,
				"aud":   "test-client-id",
				"exp":   time.Now().Add(time.Hour).Unix(),
				"sub":   cfg.Sub,
				"email": cfg.Email,
				"name":  cfg.Name,
			}
			if cfg.OID != "" {
				claims["oid"] = cfg.OID
			}
			if cfg.Groups != nil {
				claims["groups"] = cfg.Groups
			}
			payload, _ := json.Marshal(claims)
			header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))

			// build a JWT-shaped string whose payload encodes claims.
			// goth's decodeJWT only base64-decodes the payload without verifying the signature, so no real signing infrastructure is needed.
			idToken := header + "." + base64.RawURLEncoding.EncodeToString(payload) + ".fakesig"

			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "fake-access-token",
				"token_type":   "Bearer",
				"id_token":     idToken,
			})
		case "/userinfo":
			// sub MUST match the id_token sub; goth rejects mismatches.
			response := map[string]any{
				"sub":   cfg.Sub,
				"email": cfg.Email,
				"name":  cfg.Name,
			}
			if cfg.OID != "" {
				response["oid"] = cfg.OID
			}
			if cfg.Groups != nil {
				response["groups"] = cfg.Groups
			}
			_ = json.NewEncoder(w).Encode(response)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// doOIDCSignIn runs a mock OIDC sign-in flow for the given auth source.
func doOIDCSignIn(t *testing.T, sourceName string) {
	t.Helper()
	session := emptyTestSession(t)

	// Step 1: initiate login
	resp := session.MakeRequest(t, NewRequest(t, "GET", "/user/oauth2/"+sourceName), http.StatusTemporaryRedirect)

	// Step 2: extract the UUID state that Gitea embedded in the redirect URL.
	location := resp.Header().Get("Location")
	u, err := url.Parse(location)
	require.NoError(t, err)
	state := u.Query().Get("state")
	require.NotEmpty(t, state, "redirect to OIDC provider must include state")

	// Step 3: simulate the provider redirecting back.
	callbackURL := fmt.Sprintf("/user/oauth2/%s/callback?code=test-code&state=%s", sourceName, url.QueryEscape(state))
	session.MakeRequest(t, NewRequest(t, "GET", callbackURL), http.StatusSeeOther)
}

// newOIDCSource is a helper function to create a configured OAuth2 source for testing
func newOIDCSource(srv *httptest.Server, withAdmin, withRestricted bool) oauth2.Source {
	src := oauth2.Source{
		Provider:                      "openidConnect",
		ClientID:                      "test-client-id",
		ClientSecret:                  "test-client-secret",
		OpenIDConnectAutoDiscoveryURL: srv.URL + "/.well-known/openid-configuration",
		GroupClaimName:                "groups",
	}
	if withAdmin {
		src.AdminGroup = "admins"
	}
	if withRestricted {
		src.RestrictedGroup = "restricted-users"
	}
	return src
}
