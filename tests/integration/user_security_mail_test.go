// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"testing"
	"time"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/services/mailer"
	sender_service "gitea.dev/services/mailer/sender"
	"gitea.dev/tests"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserSecurityNotifyMails(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	var sent []*sender_service.Message
	defer test.MockVariableValue(&mailer.SendAsync, func(msgs ...*sender_service.Message) { sent = append(sent, msgs...) })()

	// takeMails returns the mails which were sent since the last call
	takeMails := func() []*sender_service.Message {
		mails := sent
		sent = nil
		return mails
	}
	addSecurityKey := func(t *testing.T, userID int64, name string) *auth_model.WebAuthnCredential {
		cred := &auth_model.WebAuthnCredential{Name: name, LowerName: name, UserID: userID, CredentialID: []byte(name)}
		require.NoError(t, db.Insert(t.Context(), cred))
		return cred
	}

	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	notYouLink := `<a href="` + setting.AppURL + `user/settings/security">security settings</a>`

	t.Run("ChangePassword", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()
		session := loginUser(t, "user2")

		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/settings/account", map[string]string{
			"old_password": "wrong-password",
			"password":     "new-password",
			"retype":       "new-password",
		}), http.StatusSeeOther)
		assert.Empty(t, takeMails())

		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/settings/account", map[string]string{
			"old_password": userPassword,
			"password":     userPassword,
			"retype":       userPassword,
		}), http.StatusSeeOther)
		mails := takeMails()
		require.Len(t, mails, 1)
		assert.Equal(t, user2.EmailTo(), mails[0].To)
		assert.Equal(t, "Your password was changed", mails[0].Subject)
		assert.Contains(t, mails[0].Body, "The password of your account <b>user2</b> on ")
		assert.Contains(t, mails[0].Body, notYouLink)
	})

	t.Run("RecoverAccount", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()
		user5 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
		code := user_model.GenerateUserTimeLimitCode(&user_model.TimeLimitCodeOptions{Purpose: user_model.TimeLimitCodeResetPassword}, user5)
		MakeRequest(t, NewRequestWithValues(t, "POST", "/user/recover_account", map[string]string{
			"code":     code,
			"password": "examplePassword!1",
		}), http.StatusSeeOther)
		mails := takeMails()
		require.Len(t, mails, 1)
		assert.Equal(t, user5.EmailTo(), mails[0].To)
		assert.Equal(t, "Your password was changed", mails[0].Subject)
	})

	t.Run("ChangePrimaryEmail", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()
		email, err := user_model.InsertEmailAddress(t.Context(), &user_model.EmailAddress{UID: 2, Email: "user2-new@example.com", IsActivated: true})
		require.NoError(t, err)

		session := loginUser(t, "user2")
		for range 2 { // the second request changes nothing, so it sends nothing
			session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/settings/account/email", map[string]string{
				"_method": "PRIMARY",
				"id":      strconv.FormatInt(email.ID, 10),
			}), http.StatusOK)
		}
		mails := takeMails()
		require.Len(t, mails, 1)
		assert.Equal(t, "user2@example.com", mails[0].To)
		assert.Equal(t, "Your primary email address was changed", mails[0].Subject)
		assert.Contains(t, mails[0].Body, "was changed from <b>user2@example.com</b> to <b>user2-new@example.com</b>.")
		assert.Contains(t, mails[0].Body, notYouLink)
	})

	t.Run("TwoFactor", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()
		session := loginUser(t, "user2")

		resp := session.MakeRequest(t, NewRequest(t, "GET", "/user/settings/security/two_factor/enroll"), http.StatusOK)
		secret := NewHTMLParser(t, resp.Body).Find(".twofa img").AttrOr("alt", "")
		require.NotEmpty(t, secret)

		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/settings/security/two_factor/enroll", map[string]string{
			"passcode": "000000",
		}), http.StatusSeeOther)
		assert.Empty(t, takeMails())

		passcode, err := totp.GenerateCode(secret, time.Now())
		require.NoError(t, err)
		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/settings/security/two_factor/enroll", map[string]string{
			"passcode": passcode,
		}), http.StatusSeeOther)
		unittest.AssertExistsAndLoadBean(t, &auth_model.TwoFactor{UID: 2})
		mails := takeMails()
		require.Len(t, mails, 1)
		assert.Equal(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}).EmailTo(), mails[0].To)
		assert.Equal(t, "Two-factor authentication was enabled", mails[0].Subject)
		assert.Contains(t, mails[0].Body, "Two-factor authentication was enabled for your account <b>user2</b> on ")
		assert.Contains(t, mails[0].Body, notYouLink)

		session.MakeRequest(t, NewRequest(t, "POST", "/user/settings/security/two_factor/regenerate_scratch"), http.StatusSeeOther)
		mails = takeMails()
		require.Len(t, mails, 1)
		assert.Equal(t, "Your two-factor recovery key was regenerated", mails[0].Subject)
		assert.Contains(t, mails[0].Body, "of your account <b>user2</b> on ")
		assert.Contains(t, mails[0].Body, notYouLink)

		for range 2 { // the second request has nothing to disable, so it sends nothing
			session.MakeRequest(t, NewRequest(t, "POST", "/user/settings/security/two_factor/disable"), http.StatusSeeOther)
		}
		unittest.AssertNotExistsBean(t, &auth_model.TwoFactor{UID: 2})
		mails = takeMails()
		require.Len(t, mails, 1)
		assert.Equal(t, "Two-factor authentication was disabled", mails[0].Subject)
		assert.Contains(t, mails[0].Body, "Two-factor authentication was disabled for your account <b>user2</b> on ")
	})

	t.Run("AddSecurityKey", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()
		session := loginUser(t, "user2")

		resp := session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/settings/security/webauthn/request_register", map[string]string{
			"name": "my <new> key",
		}), http.StatusOK)
		var options struct {
			PublicKey struct {
				Challenge string `json:"challenge"`
			} `json:"publicKey"`
		}
		DecodeJSON(t, resp, &options)
		require.NotEmpty(t, options.PublicKey.Challenge)
		assert.Empty(t, takeMails())

		session.MakeRequest(t, NewRequestWithJSON(t, "POST", "/user/settings/security/webauthn/register", newWebAuthnRegistration(t, options.PublicKey.Challenge)), http.StatusCreated)
		unittest.AssertExistsAndLoadBean(t, &auth_model.WebAuthnCredential{UserID: 2, Name: "my <new> key"})
		mails := takeMails()
		require.Len(t, mails, 1)
		assert.Equal(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}).EmailTo(), mails[0].To)
		assert.Equal(t, "A security key was added", mails[0].Subject)
		assert.Contains(t, mails[0].Body, "The security key <b>my &lt;new&gt; key</b> was added to your account <b>user2</b> on ")
		assert.Contains(t, mails[0].Body, notYouLink)

		// the registration is finished, a replay of the response adds no key and sends no mail
		session.MakeRequest(t, NewRequestWithJSON(t, "POST", "/user/settings/security/webauthn/register", newWebAuthnRegistration(t, options.PublicKey.Challenge)), http.StatusInternalServerError)
		assert.Empty(t, takeMails())
		require.NoError(t, db.TruncateBeans(t.Context(), &auth_model.WebAuthnCredential{}))
	})

	t.Run("RemoveSecurityKey", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()
		session := loginUser(t, "user2") // sign in first, the security key would be asked for otherwise
		cred := addSecurityKey(t, 2, "my <key>")
		otherUserCred := addSecurityKey(t, 4, "other key")
		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/settings/security/webauthn/delete", map[string]string{
			"id": strconv.FormatInt(otherUserCred.ID, 10),
		}), http.StatusNotFound)
		assert.Empty(t, takeMails())

		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/settings/security/webauthn/delete", map[string]string{
			"id": strconv.FormatInt(cred.ID, 10),
		}), http.StatusOK)
		mails := takeMails()
		require.Len(t, mails, 1)
		assert.Equal(t, "Security keys were removed", mails[0].Subject)
		assert.Contains(t, mails[0].Body, "The following security key was removed from your account <b>user2</b> on ")
		assert.Contains(t, mails[0].Body, "<li>my &lt;key&gt;</li>")
		assert.Contains(t, mails[0].Body, notYouLink)
	})

	t.Run("AdminAPI", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()
		token := getUserToken(t, "user1", auth_model.AccessTokenScopeWriteAdmin)
		user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})

		// a change of something else sends nothing
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/admin/users/user4", &api.EditUserOption{
			LoginName: &user4.LoginName,
			Email:     &user4.Email,
			FullName:  new("User Four"),
		}).AddTokenAuth(token), http.StatusOK)
		assert.Empty(t, takeMails())

		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/admin/users/user4", &api.EditUserOption{
			LoginName: &user4.LoginName,
			Email:     new("user4-new@example.com"),
			Password:  "examplePassword!1",
		}).AddTokenAuth(token), http.StatusOK)
		mails := takeMails()
		require.Len(t, mails, 2)
		assert.Equal(t, "User Four <user4@example.com>", mails[0].To) // the password mail is sent before the address changes
		assert.Equal(t, "Your password was changed", mails[0].Subject)
		assert.Equal(t, user4.Email, mails[1].To)
		assert.Equal(t, "Your primary email address was changed", mails[1].Subject)
		assert.Contains(t, mails[1].Body, "to <b>user4-new@example.com</b>.")
	})

	t.Run("AdminEditUser", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()
		addSecurityKey(t, 24, "key 1")
		addSecurityKey(t, 24, "key 2")

		session := loginUser(t, "user1")
		form := map[string]string{
			"login_name": "user24",
			"login_type": "0-0",
			"email":      "user24-new@example.com",
			"password":   "examplePassword!1",
			"active":     "on",
			"reset_2fa":  "on",
		}
		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/-/admin/users/24/edit", form), http.StatusOK)
		mails := takeMails()
		require.Len(t, mails, 4)
		assert.Equal(t, "Your password was changed", mails[0].Subject)
		assert.Equal(t, "Your primary email address was changed", mails[1].Subject)
		assert.Equal(t, "user24@example.com", mails[1].To)
		assert.Equal(t, "Two-factor authentication was disabled", mails[2].Subject)
		assert.Equal(t, "Security keys were removed", mails[3].Subject)
		assert.Contains(t, mails[3].Body, "The following security keys were removed from your account <b>user24</b> on ")
		assert.Contains(t, mails[3].Body, "<li>key 1</li><li>key 2</li>")

		// the same form without a new password changes nothing, so it sends nothing
		form["password"] = ""
		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/-/admin/users/24/edit", form), http.StatusOK)
		assert.Empty(t, takeMails())
	})
}

// newWebAuthnRegistration builds the response of a software authenticator (ES256, no attestation) to a registration challenge
func newWebAuthnRegistration(t *testing.T, challenge string) map[string]any {
	origin, err := protocol.FullyQualifiedOrigin(setting.AppURL)
	require.NoError(t, err)
	clientData, err := json.Marshal(map[string]string{"type": "webauthn.create", "challenge": challenge, "origin": origin})
	require.NoError(t, err)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	point, err := key.PublicKey.Bytes() // 0x04 || X || Y
	require.NoError(t, err)
	credentialID := []byte("test-credential!")

	rpIDHash := sha256.Sum256([]byte(setting.AppDomain))
	authData := append([]byte{}, rpIDHash[:]...)
	authData = append(authData, 0x45)                                     // flags: user present, user verified, attested credential data
	authData = append(authData, 0, 0, 0, 0)                               // sign count
	authData = append(authData, make([]byte, 16)...)                      // AAGUID
	authData = append(authData, 0, byte(len(credentialID)))               // credential ID length
	authData = append(authData, credentialID...)                          //
	authData = append(authData, 0xa5, 0x01, 0x02, 0x03, 0x26, 0x20, 0x01) // COSE key: {1: EC2, 3: ES256, -1: P-256,
	authData = append(append(authData, 0x21, 0x58, 0x20), point[1:33]...) // -2: X,
	authData = append(append(authData, 0x22, 0x58, 0x20), point[33:]...)  // -3: Y}
	require.Less(t, len(authData), 256)

	// CBOR: {"fmt": "none", "attStmt": {}, "authData": bytes}
	attestation := []byte{0xa3, 0x63, 'f', 'm', 't', 0x64, 'n', 'o', 'n', 'e', 0x67, 'a', 't', 't', 'S', 't', 'm', 't', 0xa0, 0x68, 'a', 'u', 't', 'h', 'D', 'a', 't', 'a', 0x58, byte(len(authData))}
	attestation = append(attestation, authData...)

	id := base64.RawURLEncoding.EncodeToString(credentialID)
	return map[string]any{
		"id":    id,
		"rawId": id,
		"type":  "public-key",
		"response": map[string]string{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientData),
			"attestationObject": base64.RawURLEncoding.EncodeToString(attestation),
		},
	}
}
