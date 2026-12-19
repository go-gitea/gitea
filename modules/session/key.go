// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package session

const (
	KeyUID = "uid"

	KeyImpersonatorData = "impersonatorData"

	KeyUserHasTwoFactorAuth = "userHasTwoFactorAuth"

	// KeyAuthSourceTwoFactorSkip records whether the source that authenticated the session skips local 2FA.
	KeyAuthSourceTwoFactorSkip = "authSourceTwoFactorSkip"

	// KeySignInMethod records how the current session was authenticated so logout
	// can decide whether RP-initiated OIDC logout is appropriate.
	KeySignInMethod = "signInMethod"

	SignInMethodOAuth2 = "oauth2"
)
