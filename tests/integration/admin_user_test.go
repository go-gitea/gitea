// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	asymkey_model "gitea.dev/models/asymkey"
	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/services/auth/source/ldap"
	"gitea.dev/tests"

	"github.com/42wim/sshsig"
	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestAdminViewUsers(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("List", func(t *testing.T) {
		session := loginUser(t, "user1")
		req := NewRequest(t, "GET", "/-/admin/users")
		resp := session.MakeRequest(t, req, http.StatusOK)
		doc := NewHTMLParser(t, resp.Body)
		assert.Equal(t, "(User One)", doc.Find(`a[href$="/user1"] + .username-fullname`).Text())

		session = loginUser(t, "user2")
		req = NewRequest(t, "GET", "/-/admin/users")
		session.MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("ViewUser", func(t *testing.T) {
		session := loginUser(t, "user1")
		req := NewRequest(t, "GET", "/-/admin/users/1")
		session.MakeRequest(t, req, http.StatusOK)

		session = loginUser(t, "user2")
		req = NewRequest(t, "GET", "/-/admin/users/1")
		session.MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("FilterAuthSource", func(t *testing.T) {
		source := &auth_model.Source{Type: auth_model.LDAP, Name: "test-user-list-filter", IsActive: false, Cfg: &ldap.Source{}} // users stay attached to a deactivated source
		require.NoError(t, auth_model.CreateSource(t.Context(), source))

		user2 := &user_model.User{ID: 2, LoginType: auth_model.LDAP, LoginSource: source.ID}
		require.NoError(t, user_model.UpdateUserCols(t.Context(), user2, "login_type", "login_source"))

		session := loginUser(t, "user1")
		listUsers := func(query string) (*HTMLDoc, []string) {
			req := NewRequest(t, "GET", "/-/admin/users?"+query)
			resp := session.MakeRequest(t, req, http.StatusOK)
			doc := NewHTMLParser(t, resp.Body)
			return doc, doc.Find("table tbody tr td:nth-child(2) a").Map(func(_ int, s *goquery.Selection) string {
				return s.Text()
			})
		}

		doc, users := listUsers("source_id=") // the "All" option submits an empty value
		AssertHTMLElement(t, doc, `input[name="source_id"][value=""][checked]`, true)
		assert.Subset(t, users, []string{"user1", "user2"})

		doc, users = listUsers(fmt.Sprintf("source_id=%d", source.ID)) // the "test-user-list-filter" LDAP source
		AssertHTMLElement(t, doc, fmt.Sprintf(`input[name="source_id"][value="%d"][checked]`, source.ID), true)
		assert.Equal(t, []string{"user2"}, users)
		assert.Equal(t, source.Name, doc.Find("table tbody tr td:nth-child(4)").Text())

		_, users = listUsers("source_id=0") // 0 means the "Local" source
		assert.Contains(t, users, "user1")
		assert.NotContains(t, users, "user2")

		token := getUserToken(t, "user1", auth_model.AccessTokenScopeReadAdmin)
		req := NewRequest(t, "GET", "/api/v1/admin/users?source_id=0").AddTokenAuth(token) // the API also treats 0 as local users
		apiUsers := DecodeJSON(t, MakeRequest(t, req, http.StatusOK), []api.User{})
		apiUserNames := make([]string, 0, len(apiUsers))
		for _, u := range apiUsers {
			apiUserNames = append(apiUserNames, u.UserName)
		}
		assert.Contains(t, apiUserNames, "user1")
		assert.NotContains(t, apiUserNames, "user2")
	})
}

func TestAdminEditUser(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	testSuccessfulEdit(t, user_model.User{ID: 2, Name: "newusername", LoginName: "otherlogin", Email: "new@e-mail.gitea"})
}

func testSuccessfulEdit(t *testing.T, formData user_model.User) {
	makeRequest(t, formData, http.StatusOK)
}

func makeRequest(t *testing.T, formData user_model.User, headerCode int) {
	session := loginUser(t, "user1")
	req := NewRequestWithValues(t, "POST", "/-/admin/users/"+strconv.Itoa(int(formData.ID))+"/edit", map[string]string{
		"user_name":  formData.Name,
		"login_name": formData.LoginName,
		"login_type": "0-0",
		"email":      formData.Email,
	})

	session.MakeRequest(t, req, headerCode)
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: formData.ID})
	assert.Equal(t, formData.Name, user.Name)
	assert.Equal(t, formData.LoginName, user.LoginName)
	assert.Equal(t, formData.Email, user.Email)
}

func TestAdminDeleteUser(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	session := loginUser(t, "user1")

	usersToDelete := []struct {
		userID int64
		purge  bool
	}{
		{
			userID: 2,
			purge:  true,
		},
		{
			userID: 8,
		},
	}

	for _, entry := range usersToDelete {
		t.Run(fmt.Sprintf("DeleteUser%d", entry.userID), func(t *testing.T) {
			user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: entry.userID})
			assert.NotNil(t, user)

			var query string
			if entry.purge {
				query = "?purge=true"
			}

			req := NewRequest(t, "POST", fmt.Sprintf("/-/admin/users/%d/delete%s", entry.userID, query))
			session.MakeRequest(t, req, http.StatusSeeOther)

			assertUserDeleted(t, entry.userID)
			unittest.CheckConsistencyFor(t, &user_model.User{})
		})
	}
}

func TestAdminImpersonatedUser(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// user2 never signed in yet, only the user themselves should be asked to set a password
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	user2.MustChangePassword = true
	require.NoError(t, user_model.UpdateUserCols(t.Context(), user2, "must_change_password"))

	session := loginUser(t, "user1")
	homeDoc := func(t *testing.T) *HTMLDoc {
		t.Helper()
		resp := session.MakeRequest(t, NewRequest(t, "GET", "/"), http.StatusOK)
		return NewHTMLParser(t, resp.Body)
	}
	currentUsername := func(doc *HTMLDoc) string {
		return doc.Find("[data-signed-in-username]").AttrOr("data-signed-in-username", "")
	}
	const impersonationBanner = `.site-banner-container:has(a[href$="/user/logout"])`

	// user1 is admin, can visit admin pages
	doc := homeDoc(t)
	assert.Equal(t, "user1", currentUsername(doc))
	AssertHTMLElement(t, doc, impersonationBanner, false)
	session.MakeRequest(t, NewRequest(t, "GET", "/-/admin/users/2"), http.StatusOK)

	// impersonate to user2, user2 can't visit admin pages
	session.MakeRequest(t, NewRequest(t, "POST", "/-/admin/users/2/impersonate"), http.StatusOK)
	doc = homeDoc(t)
	assert.Equal(t, "user2", currentUsername(doc))
	assert.Contains(t, doc.Find(impersonationBanner).Text(), "user2")
	session.MakeRequest(t, NewRequest(t, "GET", "/-/admin/users/2"), http.StatusForbidden)
	// the impersonating admin must not set the password of the impersonated user
	session.MakeRequest(t, NewRequest(t, "GET", "/user/settings/change_password"), http.StatusSeeOther)

	// exit impersonation, current user is user1(admin) again
	session.MakeRequest(t, NewRequest(t, "GET", "/user/logout"), http.StatusSeeOther)
	assert.Equal(t, "user1", currentUsername(homeDoc(t)))
	session.MakeRequest(t, NewRequest(t, "GET", "/-/admin/users/2"), http.StatusOK)

	// completely logout
	session.MakeRequest(t, NewRequest(t, "GET", "/user/logout"), http.StatusSeeOther)
	assert.Equal(t, "", currentUsername(homeDoc(t)))
}

func TestAdminBotUser(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	session := loginUser(t, "user1")

	t.Run("CreateWithoutPassword", func(t *testing.T) {
		req := NewRequestWithValues(t, "POST", "/-/admin/users/new", map[string]string{
			"user_type":  "Bot",
			"login_type": "0-0",
			"user_name":  "bot-user",
			"email":      "bot-user@example.com",
			"visibility": "0",
		})
		session.MakeRequest(t, req, http.StatusOK)

		bot := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: "bot-user"})
		assert.True(t, bot.IsTypeBot())
		assert.Empty(t, bot.Passwd)
		assert.False(t, bot.MustChangePassword)

		doc := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/-/admin/users/%d/edit", bot.ID)), http.StatusOK).Body)
		assert.Equal(t, "Bot", doc.Find("#user_type").AttrOr("value", ""))
		assert.Empty(t, doc.Find("#login_type").Nodes)
		assert.Empty(t, doc.Find("#password").Nodes)
		doc = NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/-/admin/users/%d", bot.ID)), http.StatusOK).Body)
		assert.NotEmpty(t, doc.Find(`form[action$="/access_tokens"]`).Nodes)
		assert.NotEmpty(t, doc.Find("template#regenerate-token dialog").Nodes)
	})

	t.Run("EditWithoutAuthSource", func(t *testing.T) {
		bot := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: "bot-user"})
		req := NewRequestWithValues(t, "POST", fmt.Sprintf("/-/admin/users/%d/edit", bot.ID), map[string]string{
			"user_name":  "bot-user",
			"login_type": "0-0",
			"email":      "bot-user@example.com",
			"full_name":  "Bot User",
		})
		session.MakeRequest(t, req, http.StatusOK)

		assert.Equal(t, "Bot User", unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: bot.ID}).FullName)
	})

	t.Run("TokenScope", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()
		bot := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: "bot-user"})
		tokenURL := fmt.Sprintf("/-/admin/users/%d/access_tokens", bot.ID)

		resp := session.MakeRequest(t, NewRequestWithValues(t, "POST", tokenURL, map[string]string{
			"name": "no-scope",
		}), http.StatusBadRequest)
		assert.Contains(t, resp.Body.String(), "at least one permission")
		assert.Equal(t, 0, unittest.GetCount(t, &auth_model.AccessToken{UID: bot.ID}))

		resp = session.MakeRequest(t, NewRequestWithValues(t, "POST", tokenURL, map[string]string{
			"name":             "ci",
			"scope-repository": "write:repository",
		}), http.StatusOK)
		panel := NewHTMLParser(t, resp.Body)
		assert.NotEmpty(t, panel.Find("#new-access-token-value").Text())
		assert.Equal(t, 1, panel.Find(`[data-clipboard-target="#new-access-token-value"]`).Length())
		assert.Equal(t, tokenURL, panel.Find("form.form-fetch-action").AttrOr("action", ""))
		assert.Equal(t, 1, unittest.GetCount(t, &auth_model.AccessToken{UID: bot.ID}))

		resp = session.MakeRequest(t, NewRequestWithValues(t, "POST", "/-/admin/users/2/access_tokens", map[string]string{
			"name":             "not-a-bot",
			"scope-repository": "write:repository",
		}), http.StatusBadRequest)
		assert.Contains(t, resp.Body.String(), "only be generated for bot accounts")
		unittest.AssertNotExistsBean(t, &auth_model.AccessToken{UID: 2, Name: "not-a-bot"})

		token := unittest.AssertExistsAndLoadBean(t, &auth_model.AccessToken{UID: bot.ID, Name: "ci"})
		tokenID := map[string]string{"id": strconv.FormatInt(token.ID, 10)}
		session.MakeRequest(t, NewRequestWithValues(t, "POST", tokenURL+"/regenerate", tokenID), http.StatusOK)
		assert.NotEqual(t, token.TokenHash, unittest.AssertExistsAndLoadBean(t, &auth_model.AccessToken{ID: token.ID}).TokenHash)
		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/-/admin/users/2/access_tokens/regenerate", map[string]string{"id": "3"}), http.StatusBadRequest)

		session.MakeRequest(t, NewRequestWithValues(t, "POST", tokenURL+"/delete", tokenID), http.StatusOK)
		assert.Equal(t, 0, unittest.GetCount(t, &auth_model.AccessToken{UID: bot.ID}))

		for _, action := range []audit_model.Action{audit_model.UserAccessTokenAdd, audit_model.UserAccessTokenRegenerate, audit_model.UserAccessTokenRemove} {
			events, _, err := audit_model.FindEvents(t.Context(), &audit_model.EventSearchOptions{Action: action, ScopeType: audit_model.ScopeUser, ScopeID: bot.ID})
			require.NoError(t, err)
			require.Len(t, events, 1, "audit events for %s", action)
			assert.Equal(t, int64(1), events[0].ActorID)
			assert.Equal(t, "ci", audit_model.DecodeMetadata(events[0].Metadata)["token"])
		}
	})

	t.Run("SSHKeys", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()
		defer test.MockVariableValue(&setting.SSH.MinimumKeySizeCheck, false)()
		bot := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: "bot-user"})
		viewURL := fmt.Sprintf("/-/admin/users/%d", bot.ID)
		keysURL := viewURL + "/ssh_keys"
		post := func(link string, values map[string]string, expectedStatus int) string {
			return session.MakeRequest(t, NewRequestWithValues(t, "POST", link, values), expectedStatus).Body.String()
		}

		signer, err := ssh.ParsePrivateKey([]byte(httpsigPrivateKey))
		require.NoError(t, err)
		addForm := map[string]string{"type": "ssh", "title": "deploy", "content": string(ssh.MarshalAuthorizedKey(signer.PublicKey()))}
		assert.Contains(t, post("/-/admin/users/2/ssh_keys", addForm, http.StatusBadRequest), "only be generated for bot accounts")
		post(keysURL, addForm, http.StatusOK)
		assert.Contains(t, post(keysURL, addForm, http.StatusBadRequest), "already been added")

		source := &auth_model.Source{Type: auth_model.LDAP, Name: "ldap-keys", Cfg: &ldap.Source{AttributeSSHPublicKey: "sshPublicKey"}}
		require.NoError(t, auth_model.CreateSource(t.Context(), source))
		key := unittest.AssertExistsAndLoadBean(t, &asymkey_model.PublicKey{OwnerID: bot.ID, Name: "deploy"})
		_, err = db.GetEngine(t.Context()).ID(key.ID).Cols("login_source_id").Update(&asymkey_model.PublicKey{LoginSourceID: source.ID})
		require.NoError(t, err)

		resp := session.MakeRequest(t, NewRequest(t, "GET", viewURL+"?verify_ssh="+url.QueryEscape(key.Fingerprint)), http.StatusOK)
		panel := NewHTMLParser(t, resp.Body).Find("#keys-ssh")
		assert.Equal(t, 1, panel.Find(".link-action:not(.disabled)").Length(), "formerly synced key is removable")
		token := panel.Find(fmt.Sprintf(`form[action="%s"] input[readonly]`, keysURL)).AttrOr("value", "")
		signature, err := sshsig.Sign([]byte(httpsigPrivateKey), strings.NewReader(token), "gitea")
		require.NoError(t, err)
		verifyForm := map[string]string{"type": "verify_ssh", "title": "none", "content": key.Content, "fingerprint": key.Fingerprint, "signature": "invalid"}
		assert.Contains(t, post(keysURL, verifyForm, http.StatusOK), "?verify_ssh="+url.QueryEscape(key.Fingerprint))
		assert.Contains(t, session.GetCookieFlashMessage().ErrorMsg, "do not match")
		verifyForm["signature"] = string(signature)
		post(keysURL, verifyForm, http.StatusOK)
		assert.True(t, unittest.AssertExistsAndLoadBean(t, &asymkey_model.PublicKey{ID: key.ID}).Verified)

		otherKey := unittest.AssertExistsAndLoadBean(t, &asymkey_model.PublicKey{OwnerID: 2})
		post(keysURL+"/delete", map[string]string{"id": strconv.FormatInt(otherKey.ID, 10)}, http.StatusBadRequest)
		post(keysURL+"/delete", map[string]string{"id": strconv.FormatInt(key.ID, 10)}, http.StatusOK)
		unittest.AssertCount(t, &asymkey_model.PublicKey{OwnerID: bot.ID}, 0)

		for _, action := range []audit_model.Action{audit_model.UserKeySSHAdd, audit_model.UserKeySSHRemove} {
			events, _, err := audit_model.FindEvents(t.Context(), &audit_model.EventSearchOptions{Action: action, ScopeType: audit_model.ScopeUser, ScopeID: bot.ID})
			require.NoError(t, err)
			require.Len(t, events, 1, "audit events for %s", action)
			assert.Equal(t, int64(1), events[0].ActorID)
		}
	})

	t.Run("TokenIgnoresMustChangePassword", func(t *testing.T) {
		bot := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: "bot-user"})
		bot.IsActive, bot.MustChangePassword = true, true
		require.NoError(t, user_model.UpdateUserCols(t.Context(), bot, "is_active", "must_change_password"))
		token := &auth_model.AccessToken{UID: bot.ID, Name: "git", Scope: auth_model.AccessTokenScopeAll}
		require.NoError(t, auth_model.NewAccessToken(t.Context(), token))

		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1").AddTokenAuth(token.Token), http.StatusOK)
		MakeRequest(t, NewRequest(t, "GET", "/user2/repo1.git/info/refs?service=git-upload-pack").AddBasicAuth(bot.Name, token.Token), http.StatusOK)
	})

	t.Run("APIRejectsAuthSource", func(t *testing.T) {
		bot := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: "bot-user"})
		req := NewRequestWithJSON(t, "PATCH", "/api/v1/admin/users/"+bot.Name, map[string]any{"source_id": 1}).AddBasicAuth("user1")
		MakeRequest(t, req, http.StatusBadRequest)

		bot = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: bot.ID})
		assert.True(t, bot.IsLocal())
		assert.Empty(t, bot.LoginName)
	})

	t.Run("ConvertType", func(t *testing.T) {
		editUserType := func(userID int64, userType string) {
			user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: userID})
			session.MakeRequest(t, NewRequestWithValues(t, "POST", fmt.Sprintf("/-/admin/users/%d/edit", userID), map[string]string{
				"user_name":  user.Name,
				"login_type": "0-0",
				"login_name": user.LoginName,
				"password":   "Bot-Password-1234",
				"email":      user.Email,
				"user_type":  userType,
				"visibility": "0",
			}), http.StatusOK)
		}

		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/admin/users/org3", map[string]string{"type": "Organization"}).AddBasicAuth("user1"), http.StatusOK)
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/admin/users/user4", map[string]string{"type": "Bot", "password": "Bot-Password-1234"}).AddBasicAuth("user1"), http.StatusBadRequest)
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/admin/users/user4", map[string]string{"type": "Bot"}).AddBasicAuth("user1"), http.StatusOK)
		user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
		assert.True(t, user4.IsTypeBot())
		resp := MakeRequest(t, NewRequest(t, "GET", "/api/v1/users/user4"), http.StatusOK)
		assert.Equal(t, api.UserTypeStringBot, DecodeJSON(t, resp, &api.User{}).Type)
		session.MakeRequest(t, NewRequest(t, "POST", "/-/admin/users/4/impersonate"), http.StatusBadRequest)

		editUserType(4, "User")
		assert.True(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4}).IsIndividual())

		editUserType(4, "Bot")
		converted := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
		assert.True(t, converted.IsTypeBot())
		assert.Equal(t, user4.Passwd, converted.Passwd)
	})

	t.Run("Emails", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Service.RegisterEmailConfirm, true)()
		defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()
		bot := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: "bot-user"})
		viewURL := fmt.Sprintf("/-/admin/users/%d", bot.ID)
		emailsURL := viewURL + "/emails"

		doc := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", viewURL), http.StatusOK).Body)
		assert.Equal(t, 1, doc.Find(fmt.Sprintf(`form[action="%s"]`, emailsURL)).Length())
		assert.Equal(t, 0, doc.Find(`[data-url^="/-/admin/emails/delete"]`).Length())

		session.MakeRequest(t, NewRequestWithValues(t, "POST", emailsURL, map[string]string{
			"email": "bot-alias@example.com",
		}), http.StatusOK)

		added := unittest.AssertExistsAndLoadBean(t, &user_model.EmailAddress{UID: bot.ID, LowerEmail: "bot-alias@example.com"})
		assert.True(t, added.IsActivated)
		assert.False(t, added.IsPrimary)

		resp := session.MakeRequest(t, NewRequestWithValues(t, "POST", emailsURL, map[string]string{
			"email": "bot-alias@example.com",
		}), http.StatusBadRequest)
		assert.Contains(t, resp.Body.String(), `"errorFields":["Email"]`)

		doc = NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", viewURL), http.StatusOK).Body)
		deleteURL := fmt.Sprintf("/-/admin/emails/delete?id=%d&uid=%d", added.ID, bot.ID)
		assert.Equal(t, 1, doc.Find(fmt.Sprintf(`[data-url="%s"]`, deleteURL)).Length())

		session.MakeRequest(t, NewRequest(t, "POST", deleteURL), http.StatusOK)
		unittest.AssertNotExistsBean(t, &user_model.EmailAddress{ID: added.ID})

		for _, action := range []audit_model.Action{audit_model.UserEmailAdd, audit_model.UserEmailRemove} {
			events, _, err := audit_model.FindEvents(t.Context(), &audit_model.EventSearchOptions{Action: action, ScopeType: audit_model.ScopeUser, ScopeID: bot.ID})
			require.NoError(t, err)
			require.Len(t, events, 1, "audit events for %s", action)
			assert.Equal(t, int64(1), events[0].ActorID)
			assert.Equal(t, "bot-alias@example.com", audit_model.DecodeMetadata(events[0].Metadata)["email"])
		}
	})
}
