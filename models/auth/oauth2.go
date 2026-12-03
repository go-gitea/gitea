// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"crypto/subtle"
	"encoding/base32"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"
	"uuid"

	"gitea.dev/models/db"
	"gitea.dev/modules/container"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"
	"xorm.io/builder"
)

// Authorization codes should expire within 10 minutes per https://datatracker.ietf.org/doc/html/rfc6749#section-4.1.2
const oauth2AuthorizationCodeValidity = 10 * time.Minute

var (
	ErrOAuth2AuthorizationCodeInvalidated = errors.New("oauth2 authorization code already invalidated")
	ErrOAuth2GrantStaleCounter            = errors.New("oauth2 grant state changed during token refresh")
)

// OAuth2Application represents an OAuth2 client (RFC 6749)
type OAuth2Application struct {
	ID           int64 `xorm:"pk autoincr"`
	UID          int64 `xorm:"INDEX"`
	Name         string
	ClientID     string `xorm:"unique"`
	ClientSecret string
	// OAuth defines both Confidential and Public client types
	// https://datatracker.ietf.org/doc/html/rfc6749#section-2.1
	// "Authorization servers MUST record the client type in the client registration details"
	// https://datatracker.ietf.org/doc/html/rfc8252#section-8.4
	ConfidentialClient         bool `xorm:"NOT NULL DEFAULT TRUE"`
	SkipSecondaryAuthorization bool `xorm:"NOT NULL DEFAULT FALSE"`
	// EnableDeviceFlow allows the client to use the device authorization flow (RFC 8628). Only public clients can.
	EnableDeviceFlow bool               `xorm:"NOT NULL DEFAULT FALSE"`
	RedirectURIs     []string           `xorm:"redirect_uris JSON TEXT"`
	CreatedUnix      timeutil.TimeStamp `xorm:"INDEX created"`
	UpdatedUnix      timeutil.TimeStamp `xorm:"INDEX updated"`
}

func init() {
	db.RegisterModel(new(OAuth2Application))
	db.RegisterModel(new(OAuth2AuthorizationCode))
	db.RegisterModel(new(OAuth2Grant))
}

type BuiltinOAuth2Application struct {
	ConfigName       string
	DisplayName      string
	RedirectURIs     []string
	EnableDeviceFlow bool
}

func BuiltinApplications() map[string]*BuiltinOAuth2Application {
	m := make(map[string]*BuiltinOAuth2Application)
	m["a4792ccc-144e-407e-86c9-5e7d8d9c3269"] = &BuiltinOAuth2Application{
		ConfigName:       "git-credential-oauth",
		DisplayName:      "git-credential-oauth",
		RedirectURIs:     []string{"http://127.0.0.1", "https://127.0.0.1"},
		EnableDeviceFlow: true, // command-line tools may run where no browser can reach the redirect URI
	}
	m["e90ee53c-94e2-48ac-9358-a874fb9e0662"] = &BuiltinOAuth2Application{
		ConfigName:       "git-credential-manager",
		DisplayName:      "Git Credential Manager",
		RedirectURIs:     []string{"http://127.0.0.1", "https://127.0.0.1"},
		EnableDeviceFlow: true, // command-line tools may run where no browser can reach the redirect URI
	}
	m["d57cb8c4-630c-4168-8324-ec79935e18d4"] = &BuiltinOAuth2Application{
		ConfigName:       "gitea-cli",
		DisplayName:      "gitea-cli",
		RedirectURIs:     []string{"http://127.0.0.1", "https://127.0.0.1"},
		EnableDeviceFlow: true, // command-line tools may run where no browser can reach the redirect URI
	}
	m["b757811a-05c8-4c76-8d74-a5ee3d2073f2"] = &BuiltinOAuth2Application{
		ConfigName:   "gitea-app",
		DisplayName:  "Gitea App",
		RedirectURIs: []string{"com.gitea.app://oauth/callback"},
	}
	m["75a9ec3e-42b5-40cb-9144-9ea96ecd56a6"] = &BuiltinOAuth2Application{
		ConfigName:  "gitea-vscode",
		DisplayName: "gitea-vscode",
		RedirectURIs: []string{
			"http://127.0.0.1",
			"https://127.0.0.1",
			"vscode://gitea.gitea-for-vscode/auth/callback",
			"vscode-insiders://gitea.gitea-for-vscode/auth/callback",
		},
	}
	return m
}

func Init(ctx context.Context) error {
	builtinApps := BuiltinApplications()
	var builtinAllClientIDs []string
	for clientID := range builtinApps {
		builtinAllClientIDs = append(builtinAllClientIDs, clientID)
	}

	var registeredApps []*OAuth2Application
	if err := db.GetEngine(ctx).In("client_id", builtinAllClientIDs).Find(&registeredApps); err != nil {
		return err
	}

	clientIDsToAdd := container.Set[string]{}
	for _, configName := range setting.OAuth2.DefaultApplications {
		found := false
		for clientID, builtinApp := range builtinApps {
			if builtinApp.ConfigName == configName {
				clientIDsToAdd.Add(clientID) // add all user-configured apps to the "add" list
				found = true
			}
		}
		if !found {
			return fmt.Errorf("unknown oauth2 application: %q", configName)
		}
	}
	clientIDsToDelete := container.Set[string]{}
	for _, app := range registeredApps {
		if !clientIDsToAdd.Contains(app.ClientID) {
			clientIDsToDelete.Add(app.ClientID) // if a registered app is not in the "add" list, it should be deleted
		}
	}
	for _, app := range registeredApps {
		clientIDsToAdd.Remove(app.ClientID) // no need to re-add existing (registered) apps, so remove them from the set
	}

	for _, app := range registeredApps {
		if clientIDsToDelete.Contains(app.ClientID) {
			if err := deleteOAuth2Application(ctx, app.ID, 0); err != nil {
				return err
			}
			continue
		}
		// built-in apps are locked, so their settings follow the code, including on upgrade
		if enable := builtinApps[app.ClientID].EnableDeviceFlow; app.EnableDeviceFlow != enable {
			app.EnableDeviceFlow = enable
			if _, err := db.GetEngine(ctx).ID(app.ID).Cols("enable_device_flow").Update(app); err != nil {
				return err
			}
		}
	}
	for clientID := range clientIDsToAdd {
		builtinApp := builtinApps[clientID]
		if err := db.Insert(ctx, &OAuth2Application{
			Name:             builtinApp.DisplayName,
			ClientID:         clientID,
			RedirectURIs:     builtinApp.RedirectURIs,
			EnableDeviceFlow: builtinApp.EnableDeviceFlow,
		}); err != nil {
			return err
		}
	}

	return nil
}

// TableName sets the table name to `oauth2_application`
func (app *OAuth2Application) TableName() string {
	return "oauth2_application"
}

// ContainsRedirectURI checks if redirectURI is allowed for app
func (app *OAuth2Application) ContainsRedirectURI(redirectURI string) bool {
	// OAuth2 requires the redirect URI to be an exact match, no dynamic parts are allowed.
	// https://stackoverflow.com/questions/55524480/should-dynamic-query-parameters-be-present-in-the-redirection-uri-for-an-oauth2
	// https://www.rfc-editor.org/rfc/rfc6819#section-5.2.3.3
	// https://openid.net/specs/openid-connect-core-1_0.html#AuthRequest
	// https://datatracker.ietf.org/doc/html/draft-ietf-oauth-security-topics-12#section-3.1
	redirectCandidates := []string{redirectURI}
	if !app.ConfidentialClient {
		loopbackRedirect, ok := normalizePublicClientRedirectURI(redirectURI)
		if ok {
			redirectCandidates = append(redirectCandidates, loopbackRedirect)
		}
	}

	for _, candidate := range redirectCandidates {
		normalizedCandidate := normalizeRedirectURIForComparison(candidate)
		for _, registeredURI := range app.RedirectURIs {
			if normalizeRedirectURIForComparison(registeredURI) == normalizedCandidate {
				return true
			}
		}
	}

	return false
}

func normalizeRedirectURIForComparison(redirectURI string) string {
	return strings.TrimSuffix(util.ToLowerASCII(redirectURI), "/")
}

func normalizePublicClientRedirectURI(redirectURI string) (string, bool) {
	parsedURI, err := url.Parse(redirectURI)
	if err != nil || parsedURI.Scheme != "http" || parsedURI.Port() == "" {
		return "", false
	}
	if ip := net.ParseIP(parsedURI.Hostname()); ip == nil || !ip.IsLoopback() {
		return "", false
	}
	parsedURI.Host = parsedURI.Hostname()
	return parsedURI.String(), true
}

// Base32 characters, but lowercased.
const lowerBase32Chars = "abcdefghijklmnopqrstuvwxyz234567"

// base32 encoder that uses lowered characters without padding.
var base32Lower = base32.NewEncoding(lowerBase32Chars).WithPadding(base32.NoPadding)

// GenerateClientSecret will generate the client secret and returns the plaintext and saves the hash at the database
func (app *OAuth2Application) GenerateClientSecret(ctx context.Context) (string, error) {
	rBytes := util.CryptoRandomBytes(32)
	// Add a prefix to the base32, this is in order to make it easier
	// for code scanners to grab sensitive tokens.
	clientSecret := "gto_" + base32Lower.EncodeToString(rBytes)

	hashedSecret, err := bcrypt.GenerateFromPassword([]byte(clientSecret), util.Iif(setting.IsInTesting, bcrypt.MinCost, bcrypt.DefaultCost))
	if err != nil {
		return "", err
	}
	app.ClientSecret = string(hashedSecret)
	if _, err := db.GetEngine(ctx).ID(app.ID).Cols("client_secret").Update(app); err != nil {
		return "", err
	}
	return clientSecret, nil
}

// ValidateClientSecret validates the given secret by the hash saved in database
func (app *OAuth2Application) ValidateClientSecret(secret []byte) bool {
	return bcrypt.CompareHashAndPassword([]byte(app.ClientSecret), secret) == nil
}

// GetGrantByUserID returns the OAuth2Grant of the user for the application's browser flow.
// Grants issued to devices by the device flow are separate and not returned.
func (app *OAuth2Application) GetGrantByUserID(ctx context.Context, userID int64) (grant *OAuth2Grant, err error) {
	grant = new(OAuth2Grant)
	if has, err := db.GetEngine(ctx).Where("user_id = ? AND application_id = ? AND device_authorization_id = 0", userID, app.ID).Get(grant); err != nil {
		return nil, err
	} else if !has {
		return nil, nil //nolint:nilnil // return nil to indicate that the object does not exist
	}
	return grant, nil
}

// CreateGrant generates a grant for a user
func (app *OAuth2Application) CreateGrant(ctx context.Context, userID int64, scope string) (*OAuth2Grant, error) {
	grant := &OAuth2Grant{
		ApplicationID: app.ID,
		UserID:        userID,
		Scope:         scope,
	}
	err := db.Insert(ctx, grant)
	if err != nil {
		return nil, err
	}
	return grant, nil
}

// GetOAuth2ApplicationByClientID returns the oauth2 application with the given client_id. Returns an error if not found.
func GetOAuth2ApplicationByClientID(ctx context.Context, clientID string) (app *OAuth2Application, err error) {
	app = new(OAuth2Application)
	has, err := db.GetEngine(ctx).Where("client_id = ?", clientID).Get(app)
	if !has {
		return nil, ErrOAuthClientIDInvalid{ClientID: clientID}
	}
	return app, err
}

// GetOAuth2ApplicationByID returns the oauth2 application with the given id. Returns an error if not found.
func GetOAuth2ApplicationByID(ctx context.Context, id int64) (app *OAuth2Application, err error) {
	app = new(OAuth2Application)
	has, err := db.GetEngine(ctx).ID(id).Get(app)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, ErrOAuthApplicationNotFound{ID: id}
	}
	return app, nil
}

// CreateOAuth2ApplicationOptions holds options to create an oauth2 application
type CreateOAuth2ApplicationOptions struct {
	Name                       string
	UserID                     int64
	ConfidentialClient         bool
	SkipSecondaryAuthorization bool
	EnableDeviceFlow           bool
	RedirectURIs               []string
}

// CreateOAuth2Application inserts a new oauth2 application
func CreateOAuth2Application(ctx context.Context, opts CreateOAuth2ApplicationOptions) (*OAuth2Application, error) {
	clientID := uuid.New().String()
	app := &OAuth2Application{
		UID:                        opts.UserID,
		Name:                       opts.Name,
		ClientID:                   clientID,
		RedirectURIs:               opts.RedirectURIs,
		ConfidentialClient:         opts.ConfidentialClient,
		SkipSecondaryAuthorization: opts.SkipSecondaryAuthorization,
		EnableDeviceFlow:           opts.EnableDeviceFlow && !opts.ConfidentialClient,
	}
	if err := db.Insert(ctx, app); err != nil {
		return nil, err
	}
	return app, nil
}

// UpdateOAuth2ApplicationOptions holds options to update an oauth2 application
type UpdateOAuth2ApplicationOptions struct {
	ID                         int64
	Name                       string
	UserID                     int64
	ConfidentialClient         bool
	SkipSecondaryAuthorization bool
	EnableDeviceFlow           bool
	RedirectURIs               []string
}

// UpdateOAuth2Application updates an oauth2 application
func UpdateOAuth2Application(ctx context.Context, opts UpdateOAuth2ApplicationOptions) (*OAuth2Application, error) {
	return db.WithTx2(ctx, func(ctx context.Context) (*OAuth2Application, error) {
		app, err := GetOAuth2ApplicationByID(ctx, opts.ID)
		if err != nil {
			return nil, err
		}
		if app.UID != opts.UserID {
			return nil, errors.New("UID mismatch")
		}
		builtinApps := BuiltinApplications()
		if _, builtin := builtinApps[app.ClientID]; builtin {
			return nil, fmt.Errorf("failed to edit OAuth2 application: application is locked: %s", app.ClientID)
		}

		app.Name = opts.Name
		app.RedirectURIs = opts.RedirectURIs
		app.ConfidentialClient = opts.ConfidentialClient
		app.SkipSecondaryAuthorization = opts.SkipSecondaryAuthorization
		app.EnableDeviceFlow = opts.EnableDeviceFlow && !opts.ConfidentialClient

		if err = updateOAuth2Application(ctx, app); err != nil {
			return nil, err
		}
		app.ClientSecret = ""

		return app, nil
	})
}

func updateOAuth2Application(ctx context.Context, app *OAuth2Application) error {
	if _, err := db.GetEngine(ctx).ID(app.ID).UseBool("confidential_client", "skip_secondary_authorization", "enable_device_flow").Update(app); err != nil {
		return err
	}
	return nil
}

func deleteOAuth2Application(ctx context.Context, id, userid int64) error {
	sess := db.GetEngine(ctx)
	// the userid could be 0 if the app is instance-wide
	if deleted, err := sess.Where(builder.Eq{"id": id, "uid": userid}).Delete(&OAuth2Application{}); err != nil {
		return err
	} else if deleted == 0 {
		return ErrOAuthApplicationNotFound{ID: id}
	}
	codes := make([]*OAuth2AuthorizationCode, 0)
	// delete correlating auth codes
	if err := sess.Join("INNER", "oauth2_grant",
		"oauth2_authorization_code.grant_id = oauth2_grant.id AND oauth2_grant.application_id = ?", id).Find(&codes); err != nil {
		return err
	}
	codeIDs := make([]int64, 0, len(codes))
	for _, grant := range codes {
		codeIDs = append(codeIDs, grant.ID)
	}

	if _, err := sess.In("id", codeIDs).Delete(new(OAuth2AuthorizationCode)); err != nil {
		return err
	}

	if _, err := sess.Where("application_id = ?", id).Delete(new(OAuth2DeviceAuthorization)); err != nil {
		return err
	}

	if _, err := sess.Where("application_id = ?", id).Delete(new(OAuth2Grant)); err != nil {
		return err
	}
	return nil
}

// DeleteOAuth2Application deletes the application with the given id and the grants and auth codes related to it. It checks if the userid was the creator of the app.
func DeleteOAuth2Application(ctx context.Context, id, userid int64) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		app, err := GetOAuth2ApplicationByID(ctx, id)
		if err != nil {
			return err
		}
		builtinApps := BuiltinApplications()
		if _, builtin := builtinApps[app.ClientID]; builtin {
			return fmt.Errorf("failed to delete OAuth2 application: application is locked: %s", app.ClientID)
		}
		return deleteOAuth2Application(ctx, id, userid)
	})
}

//////////////////////////////////////////////////////

// OAuth2AuthorizationCode is a code to obtain an access token in combination with the client secret once. It has a limited lifetime.
type OAuth2AuthorizationCode struct {
	ID                  int64        `xorm:"pk autoincr"`
	Grant               *OAuth2Grant `xorm:"-"`
	GrantID             int64
	Code                string `xorm:"INDEX unique"`
	CodeChallenge       string
	CodeChallengeMethod string
	RedirectURI         string
	ValidUntil          timeutil.TimeStamp `xorm:"index"`
}

// TableName sets the table name to `oauth2_authorization_code`
func (code *OAuth2AuthorizationCode) TableName() string {
	return "oauth2_authorization_code"
}

// IsExpired reports whether the authorization code is expired.
func (code *OAuth2AuthorizationCode) IsExpired() bool {
	if code.ValidUntil.IsZero() {
		return true
	}
	return code.ValidUntil <= timeutil.TimeStampNow()
}

// GenerateRedirectURI generates a redirect URI for a successful authorization request. State will be used if not empty.
func (code *OAuth2AuthorizationCode) GenerateRedirectURI(state string) (*url.URL, error) {
	redirect, err := url.Parse(code.RedirectURI)
	if err != nil {
		return nil, err
	}
	q := redirect.Query()
	if state != "" {
		q.Set("state", state)
	}
	q.Set("code", code.Code)
	redirect.RawQuery = q.Encode()
	return redirect, err
}

// Invalidate deletes the auth code from the database to invalidate this code
func (code *OAuth2AuthorizationCode) Invalidate(ctx context.Context) error {
	affected, err := db.GetEngine(ctx).ID(code.ID).NoAutoCondition().Delete(code)
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrOAuth2AuthorizationCodeInvalidated
	}
	return nil
}

func (code *OAuth2AuthorizationCode) requiresCodeVerifier() bool {
	return code.CodeChallengeMethod != "" || code.CodeChallenge != ""
}

func deriveCodeChallenge(method, verifier string) (string, bool) {
	switch method {
	case "S256":
		return oauth2.S256ChallengeFromVerifier(verifier), true
	case "plain":
		return verifier, true
	default:
		return "", false
	}
}

// ValidateCodeChallenge validates the given verifier against the saved code challenge. This is part of the PKCE implementation.
func (code *OAuth2AuthorizationCode) ValidateCodeChallenge(verifier string) bool {
	if !code.requiresCodeVerifier() {
		return true
	}
	if verifier == "" || code.CodeChallengeMethod == "" {
		return false
	}
	expectedChallenge, ok := deriveCodeChallenge(code.CodeChallengeMethod, verifier)
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expectedChallenge), []byte(code.CodeChallenge)) == 1
}

// GetOAuth2AuthorizationByCode returns an authorization by its code
func GetOAuth2AuthorizationByCode(ctx context.Context, code string) (auth *OAuth2AuthorizationCode, err error) {
	auth = new(OAuth2AuthorizationCode)
	if has, err := db.GetEngine(ctx).Where("code = ?", code).Get(auth); err != nil {
		return nil, err
	} else if !has {
		return nil, nil //nolint:nilnil // return nil to indicate that the object does not exist
	}
	auth.Grant = new(OAuth2Grant)
	if has, err := db.GetEngine(ctx).ID(auth.GrantID).Get(auth.Grant); err != nil {
		return nil, err
	} else if !has {
		return nil, nil //nolint:nilnil // return nil to indicate that the object does not exist
	}
	return auth, nil
}

//////////////////////////////////////////////////////

// OAuth2Grant represents the permission of a user for a specific application to access resources
type OAuth2Grant struct {
	ID            int64              `xorm:"pk autoincr"`
	UserID        int64              `xorm:"INDEX unique(user_application_device)"`
	Application   *OAuth2Application `xorm:"-"`
	ApplicationID int64              `xorm:"INDEX unique(user_application_device)"`
	// DeviceAuthorizationID is set on a grant issued by the device flow, so that each device has
	// its own grant and can be revoked alone. It is 0 for the browser flow's grant.
	DeviceAuthorizationID int64                      `xorm:"unique(user_application_device) NOT NULL DEFAULT 0"`
	DeviceAuthorization   *OAuth2DeviceAuthorization `xorm:"-"`
	Counter               int64                      `xorm:"NOT NULL DEFAULT 1"`
	Scope                 string                     `xorm:"TEXT"`
	Nonce                 string                     `xorm:"TEXT"`
	CreatedUnix           timeutil.TimeStamp         `xorm:"created"`
	UpdatedUnix           timeutil.TimeStamp         `xorm:"updated"`
}

// TableName sets the table name to `oauth2_grant`
func (grant *OAuth2Grant) TableName() string {
	return "oauth2_grant"
}

// GenerateNewAuthorizationCode generates a new authorization code for a grant and saves it to the database
func (grant *OAuth2Grant) GenerateNewAuthorizationCode(ctx context.Context, redirectURI, codeChallenge, codeChallengeMethod string) (code *OAuth2AuthorizationCode, err error) {
	rBytes := util.CryptoRandomBytes(32)
	// Add a prefix to the base32, this is in order to make it easier
	// for code scanners to grab sensitive tokens.
	codeSecret := "gta_" + base32Lower.EncodeToString(rBytes)

	validUntil := time.Now().Add(oauth2AuthorizationCodeValidity)
	code = &OAuth2AuthorizationCode{
		Grant:               grant,
		GrantID:             grant.ID,
		RedirectURI:         redirectURI,
		Code:                codeSecret,
		CodeChallenge:       codeChallenge,
		CodeChallengeMethod: codeChallengeMethod,
		ValidUntil:          timeutil.TimeStamp(validUntil.Unix()),
	}
	if err := db.Insert(ctx, code); err != nil {
		return nil, err
	}
	return code, nil
}

// IncreaseCounter increases the counter and updates the grant
func (grant *OAuth2Grant) IncreaseCounter(ctx context.Context) error {
	affected, err := db.GetEngine(ctx).
		Where("id = ?", grant.ID).
		And("counter = ?", grant.Counter).
		Incr("counter").
		Update(new(OAuth2Grant))
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrOAuth2GrantStaleCounter
	}
	grant.Counter++
	return nil
}

// ScopeContains returns true if the grant scope contains the specified scope
func (grant *OAuth2Grant) ScopeContains(scope string) bool {
	return slices.Contains(strings.Split(grant.Scope, " "), scope)
}

// SetNonce updates the current nonce value of a grant
func (grant *OAuth2Grant) SetNonce(ctx context.Context, nonce string) error {
	grant.Nonce = nonce
	_, err := db.GetEngine(ctx).ID(grant.ID).Cols("nonce").Update(grant)
	if err != nil {
		return err
	}
	return nil
}

func UpdateGrantScope(ctx context.Context, grant *OAuth2Grant, newScope string) error {
	grant.Scope = newScope
	_, err := db.GetEngine(ctx).ID(grant.ID).Cols("scope").Update(grant)
	return err
}

// GetOAuth2GrantByID returns the grant with the given ID
func GetOAuth2GrantByID(ctx context.Context, id int64) (grant *OAuth2Grant, err error) {
	grant = new(OAuth2Grant)
	if has, err := db.GetEngine(ctx).ID(id).Get(grant); err != nil {
		return nil, err
	} else if !has {
		return nil, nil //nolint:nilnil // return nil to indicate that the object does not exist
	}
	return grant, err
}

// GetOAuth2GrantsByUserID lists all grants of a certain user
func GetOAuth2GrantsByUserID(ctx context.Context, uid int64) ([]*OAuth2Grant, error) {
	type joinedOAuth2Grant struct {
		Grant       *OAuth2Grant       `xorm:"extends"`
		Application *OAuth2Application `xorm:"extends"`
	}
	var joinedOAuth2Grants []*joinedOAuth2Grant
	err := db.GetEngine(ctx).
		Table("oauth2_grant").
		Where("user_id = ?", uid).
		Join("INNER", "oauth2_application", "application_id = oauth2_application.id").
		OrderBy("oauth2_grant.application_id, oauth2_grant.id").
		Find(&joinedOAuth2Grants)
	if err != nil {
		return nil, err
	}
	grants := make([]*OAuth2Grant, 0)
	deviceAuthorizationIDs := make([]int64, 0)
	for _, joinedGrant := range joinedOAuth2Grants {
		joinedGrant.Grant.Application = joinedGrant.Application
		grants = append(grants, joinedGrant.Grant)
		if joinedGrant.Grant.DeviceAuthorizationID != 0 {
			deviceAuthorizationIDs = append(deviceAuthorizationIDs, joinedGrant.Grant.DeviceAuthorizationID)
		}
	}
	if len(deviceAuthorizationIDs) > 0 {
		deviceAuthorizations := make(map[int64]*OAuth2DeviceAuthorization, len(deviceAuthorizationIDs))
		if err := db.GetEngine(ctx).In("id", deviceAuthorizationIDs).Find(&deviceAuthorizations); err != nil {
			return nil, err
		}
		for _, grant := range grants {
			grant.DeviceAuthorization = deviceAuthorizations[grant.DeviceAuthorizationID]
		}
	}
	return grants, nil
}

// RevokeOAuth2Grant deletes the grant with grantID and userID
func RevokeOAuth2Grant(ctx context.Context, grantID, userID int64) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		deleted, err := db.GetEngine(ctx).Where(builder.Eq{"id": grantID, "user_id": userID}).Delete(&OAuth2Grant{})
		if err != nil || deleted == 0 {
			return err
		}
		_, err = db.GetEngine(ctx).Where(builder.Eq{"grant_id": grantID}).Delete(&OAuth2DeviceAuthorization{})
		return err
	})
}

// ErrOAuthClientIDInvalid will be thrown if client id cannot be found
type ErrOAuthClientIDInvalid struct {
	ClientID string
}

// IsErrOauthClientIDInvalid checks if an error is a ErrOAuthClientIDInvalid.
func IsErrOauthClientIDInvalid(err error) bool {
	_, ok := err.(ErrOAuthClientIDInvalid)
	return ok
}

// Error returns the error message
func (err ErrOAuthClientIDInvalid) Error() string {
	return fmt.Sprintf("Client ID invalid [Client ID: %s]", err.ClientID)
}

// Unwrap unwraps this as a ErrNotExist err
func (err ErrOAuthClientIDInvalid) Unwrap() error {
	return util.ErrNotExist
}

// ErrOAuthApplicationNotFound will be thrown if id cannot be found
type ErrOAuthApplicationNotFound struct {
	ID int64
}

// IsErrOAuthApplicationNotFound checks if an error is a ErrReviewNotExist.
func IsErrOAuthApplicationNotFound(err error) bool {
	_, ok := err.(ErrOAuthApplicationNotFound)
	return ok
}

// Error returns the error message
func (err ErrOAuthApplicationNotFound) Error() string {
	return fmt.Sprintf("OAuth application not found [ID: %d]", err.ID)
}

// Unwrap unwraps this as a ErrNotExist err
func (err ErrOAuthApplicationNotFound) Unwrap() error {
	return util.ErrNotExist
}

// GetActiveOAuth2SourceByAuthName returns a OAuth2 AuthSource based on the given name
func GetActiveOAuth2SourceByAuthName(ctx context.Context, name string) (*Source, error) {
	authSource := new(Source)
	has, err := db.GetEngine(ctx).Where("name = ? and type = ? and is_active = ?", name, OAuth2, true).Get(authSource)
	if err != nil {
		return nil, err
	}

	if !has {
		return nil, util.NewNotExistErrorf("oauth2 source not found, name: %q", name)
	}

	return authSource, nil
}

func DeleteOAuth2RelictsByUserID(ctx context.Context, userID int64) error {
	deleteCond := builder.Select("id").From("oauth2_grant").Where(builder.Eq{"oauth2_grant.user_id": userID})

	if _, err := db.GetEngine(ctx).In("grant_id", deleteCond).
		Delete(&OAuth2AuthorizationCode{}); err != nil {
		return err
	}

	if _, err := db.GetEngine(ctx).Where(builder.Eq{"user_id": userID}).Delete(&OAuth2DeviceAuthorization{}); err != nil {
		return err
	}
	if _, err := db.GetEngine(ctx).In("application_id", builder.Select("id").From("oauth2_application").Where(builder.Eq{"uid": userID})).
		Delete(&OAuth2DeviceAuthorization{}); err != nil {
		return err
	}

	if err := db.DeleteBeans(ctx,
		&OAuth2Application{UID: userID},
		&OAuth2Grant{UserID: userID},
	); err != nil {
		return fmt.Errorf("DeleteBeans: %w", err)
	}

	return nil
}
