// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/translation"
	"gitea.dev/routers"
	user_service "gitea.dev/services/user"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSignup(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&setting.Service.EnableCaptcha, false)()
	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()

	req := NewRequestWithValues(t, "POST", "/user/sign_up", map[string]string{
		"user_name": "exampleUser",
		"email":     "exampleUser@example.com",
		"password":  "examplePassword!1",
		"retype":    "examplePassword!1",
	})
	MakeRequest(t, req, http.StatusSeeOther)
	unittest.AssertExistsAndLoadBean(t, &audit_model.Event{Action: audit_model.UserCreate, ActorName: "exampleUser", ScopeName: "exampleUser"})

	// should be able to view new user's page
	req = NewRequest(t, "GET", "/exampleUser")
	MakeRequest(t, req, http.StatusOK)

	t.Run("ImageCaptcha", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Service.EnableCaptcha, true)()
		defer test.MockVariableValue(&setting.Service.CaptchaType, setting.ImageCaptcha)()
		defer test.MockVariableValue(&testWebRoutes, routers.NormalRoutes())()

		resp := MakeRequest(t, NewRequest(t, "GET", "/user/sign_up"), http.StatusOK)
		captchaID := NewHTMLParser(t, resp.Body).GetInputValueByName("captcha_id")
		resp = MakeRequest(t, NewRequest(t, "GET", "/captcha?id="+captchaID), http.StatusOK)
		assert.Equal(t, "image/png", resp.Header().Get("Content-Type"))
		assert.Equal(t, "no-store", resp.Header().Get("Cache-Control"))

		values := map[string]string{
			"user_name":  "captchaUser",
			"email":      "captchaUser@example.com",
			"password":   "examplePassword!1",
			"retype":     "examplePassword!1",
			"captcha_id": captchaID,
			"captcha":    "wrong",
		}
		resp = MakeRequest(t, NewRequestWithValues(t, "POST", "/user/sign_up", values), http.StatusOK)
		htmlDoc := NewHTMLParser(t, resp.Body)
		assert.Equal(t, translation.NewLocale("en-US").TrString("form.captcha_incorrect"), strings.TrimSpace(htmlDoc.Find(".ui.message").Text()))

		values["captcha_id"] = htmlDoc.GetInputValueByName("captcha_id")
		captchaCode, _ := cache.GetCache().Get("captcha_" + values["captcha_id"])
		values["captcha"] = captchaCode
		MakeRequest(t, NewRequestWithValues(t, "POST", "/user/sign_up", values), http.StatusSeeOther)
	})
}

func TestSignupAsRestricted(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&setting.Service.EnableCaptcha, false)()
	defer test.MockVariableValue(&setting.Service.DefaultUserIsRestricted, true)()

	req := NewRequestWithValues(t, "POST", "/user/sign_up", map[string]string{
		"user_name": "restrictedUser",
		"email":     "restrictedUser@example.com",
		"password":  "examplePassword!1",
		"retype":    "examplePassword!1",
	})
	MakeRequest(t, req, http.StatusSeeOther)

	// should be able to view new user's page
	req = NewRequest(t, "GET", "/restrictedUser")
	MakeRequest(t, req, http.StatusOK)

	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "restrictedUser"})
	assert.True(t, user2.IsRestricted)
}

func TestSignupEmailValidation(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&setting.Service.EnableCaptcha, false)()

	tests := []struct {
		email      string
		wantStatus int
		wantMsg    string
	}{
		{"exampleUser@example.com\r\n", http.StatusOK, translation.NewLocale("en-US").TrString("form.email_invalid")},
		{"exampleUser@example.com\r", http.StatusOK, translation.NewLocale("en-US").TrString("form.email_invalid")},
		{"exampleUser@example.com\n", http.StatusOK, translation.NewLocale("en-US").TrString("form.email_invalid")},
		{"exampleUser@example.com", http.StatusSeeOther, ""},
	}

	for i, test := range tests {
		req := NewRequestWithValues(t, "POST", "/user/sign_up", map[string]string{
			"user_name": fmt.Sprintf("exampleUser%d", i),
			"email":     test.email,
			"password":  "examplePassword!1",
			"retype":    "examplePassword!1",
		})
		resp := MakeRequest(t, req, test.wantStatus)
		if test.wantMsg != "" {
			htmlDoc := NewHTMLParser(t, resp.Body)
			assert.Equal(t,
				test.wantMsg,
				strings.TrimSpace(htmlDoc.doc.Find(".ui.message").Text()),
			)
		}
	}
}

func TestSignupEmailActive(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&setting.Service.RegisterEmailConfirm, true)()
	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()

	// try to sign up and send the activation email
	req := NewRequestWithValues(t, "POST", "/user/sign_up", map[string]string{
		"user_name": "Test-User-1",
		"email":     "EmAiL-1@example.com",
		"password":  "password1",
		"retype":    "password1",
	})
	resp := MakeRequest(t, req, http.StatusOK)
	assert.Contains(t, resp.Body.String(), `A new confirmation email has been sent to <b>EmAiL-1@example.com</b>.`)

	// access "user/activate" means trying to re-send the activation email
	session := loginUserWithPassword(t, "test-user-1", "password1")
	resp = session.MakeRequest(t, NewRequest(t, "GET", "/user/activate"), http.StatusOK)
	assert.Contains(t, resp.Body.String(), "You have already requested an activation email recently")

	// access anywhere else will see an "Activate Your Account" prompt, and there is a chance to change email
	resp = session.MakeRequest(t, NewRequest(t, "GET", "/user/issues"), http.StatusOK)
	assert.Contains(t, resp.Body.String(), `<input id="change-email" name="change_email" `)

	// post to "user/activate" with a new email
	session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/activate", map[string]string{"change_email": "email-changed@example.com"}), http.StatusSeeOther)
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "Test-User-1"})
	assert.Equal(t, "email-changed@example.com", user.Email)
	email := unittest.AssertExistsAndLoadBean(t, &user_model.EmailAddress{Email: "email-changed@example.com"})
	assert.False(t, email.IsActivated)
	assert.True(t, email.IsPrimary)
	unittest.AssertExistsAndLoadBean(t, &audit_model.Event{Action: audit_model.UserEmailPrimaryChange, ScopeID: user.ID})

	// generate an activation code from lower-cased email
	activationCode := user_model.GenerateUserTimeLimitCode(&user_model.TimeLimitCodeOptions{Purpose: user_model.TimeLimitCodeActivateAccount}, user)
	// and update the user email to case-sensitive, it shouldn't affect the verification later
	_, _ = db.Exec(t.Context(), "UPDATE `user` SET email=? WHERE id=?", "EmAiL-changed@example.com", user.ID)
	user = unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "Test-User-1"})
	assert.Equal(t, "EmAiL-changed@example.com", user.Email)

	// access "user/activate" with a valid activation code, then get the "verify password" page
	resp = session.MakeRequest(t, NewRequest(t, "GET", "/user/activate?code="+activationCode), http.StatusOK)
	assert.Contains(t, resp.Body.String(), `<input id="verify-password"`)

	// try to use a wrong password, it should fail
	req = NewRequestWithValues(t, "POST", "/user/activate", map[string]string{
		"code":     activationCode,
		"password": "password-wrong",
	})
	resp = session.MakeRequest(t, req, http.StatusOK)
	assert.Contains(t, resp.Body.String(), `Your password does not match`)
	assert.Contains(t, resp.Body.String(), `<input id="verify-password"`)
	user = unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "Test-User-1"})
	assert.False(t, user.IsActive)

	// then use a correct password, the user should be activated
	req = NewRequestWithValues(t, "POST", "/user/activate", map[string]string{
		"code":     activationCode,
		"password": "password1",
	})
	resp = session.MakeRequest(t, req, http.StatusSeeOther)
	assert.Equal(t, "/", test.RedirectURL(resp))
	user = unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "Test-User-1"})
	assert.True(t, user.IsActive)
	unittest.AssertExistsAndLoadBean(t, &audit_model.Event{Action: audit_model.UserActive, ScopeID: user.ID, ActorID: user.ID})

	t.Run("Deactivated", func(t *testing.T) {
		code := user_model.GenerateUserTimeLimitCode(&user_model.TimeLimitCodeOptions{Purpose: user_model.TimeLimitCodeActivateAccount}, user)
		assertProhibited := func(t *testing.T) {
			for _, req := range []*RequestWrapper{
				NewRequest(t, "GET", "/user/activate"),
				NewRequestWithValues(t, "POST", "/user/activate", map[string]string{"change_email": "email-unconfirmed@example.com"}),
				NewRequestWithValues(t, "POST", "/user/activate", map[string]string{"code": code, "password": "password1"}),
			} {
				assert.Contains(t, session.MakeRequest(t, req, http.StatusOK).Body.String(), "Sign-In Prohibited")
			}
		}
		for _, confirmed := range []bool{true, false} {
			require.NoError(t, user_service.UpdateUser(t.Context(), user, &user_service.UpdateOptions{IsActive: user_service.UpdateOptionFieldFromValue(true)}))
			_, err := db.Exec(t.Context(), "UPDATE email_address SET is_activated=? WHERE uid=?", confirmed, user.ID)
			require.NoError(t, err)
			require.NoError(t, user_service.UpdateUser(t.Context(), user, &user_service.UpdateOptions{IsActive: user_service.UpdateOptionFieldFromValue(false)}))
			assertProhibited(t)
			assert.Equal(t, confirmed, unittest.AssertExistsAndLoadBean(t, &user_model.EmailAddress{UID: user.ID}).IsActivated)
		}

		// deactivated before the setting existed
		require.NoError(t, user_model.DeleteUserSetting(t.Context(), user.ID, user_model.SettingsKeyAccountDeactivated))
		_, err := db.Exec(t.Context(), "UPDATE email_address SET is_activated=? WHERE uid=?", true, user.ID)
		require.NoError(t, err)
		assertProhibited(t)
	})

	t.Run("EmailDeactivated", func(t *testing.T) {
		// an email that has to be confirmed again makes the account pending, but not a deactivated one
		setEmail := func(activate bool) {
			require.NoError(t, user_model.ActivateUserEmail(t.Context(), user.ID, user.Email, activate))
		}
		require.NoError(t, user_service.UpdateUser(t.Context(), user, &user_service.UpdateOptions{IsActive: user_service.UpdateOptionFieldFromValue(true)}))
		require.NoError(t, user_service.UpdateUser(t.Context(), user, &user_service.UpdateOptions{IsActive: user_service.UpdateOptionFieldFromValue(false)}))
		setEmail(false)
		assert.Contains(t, session.MakeRequest(t, NewRequest(t, "GET", "/user/activate"), http.StatusOK).Body.String(), "Sign-In Prohibited")
		setEmail(true)
		setEmail(false)
		user = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: user.ID})
		code := user_model.GenerateUserTimeLimitCode(&user_model.TimeLimitCodeOptions{Purpose: user_model.TimeLimitCodeActivateAccount}, user)
		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/activate", map[string]string{"code": code, "password": "password1"}), http.StatusSeeOther)
		assert.True(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: user.ID}).IsActive)
	})
}
