// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package session

const (
	KeyUID = "uid"

	KeyPasswordSalt = "passwordSalt" // changes with the password, so a password change ends the session

	KeyImpersonatorData = "impersonatorData"

	KeyUserHasTwoFactorAuth = "userHasTwoFactorAuth"

	KeyOAuth2SkipTwoFactor = "oauth2SkipTwoFactor"

	KeyDashboardTab = "dashboardTab"

	KeyOAuth2PendingSignIn = "oauth2PendingSignIn"

	KeyOAuth2Remember = "oauth2Remember"

	// KeySignInMethod records how the current session was authenticated so logout
	// can decide whether RP-initiated OIDC logout is appropriate.
	KeySignInMethod = "signInMethod"

	SignInMethodOAuth2 = "oauth2"
)
