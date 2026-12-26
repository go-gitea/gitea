// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/timeutil"
	"gitea.dev/services/context"
)

// ParseExpiresField reads the "shared/expires_field" input and responds with an error if it is out of range
func ParseExpiresField(ctx *context.Context) (expiresUnix timeutil.TimeStamp, ok bool) {
	expiresUnix = timeutil.TimeStamp(ctx.FormInt64("expires"))
	if expiresUnix.IsExpired() || expiresUnix.Year() > 9999 { // RFC 3339 only allows 4-digit years
		ctx.JSONErrorWithField(ctx.Tr("settings.expires_invalid"), "expires")
		return 0, false
	}
	return expiresUnix, true
}

func FlashNewToken(ctx *context.Context, token string) {
	ctx.Flash.Success(htmlutil.HTMLFormat("%s <code>%s</code>", ctx.Tr("settings.generate_token_success"), token))
}
