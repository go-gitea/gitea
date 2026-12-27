// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package utils

import (
	"net/http"
	"time"

	"gitea.dev/modules/timeutil"
	"gitea.dev/services/context"
)

// ParseExpiresAt returns 0 for no expiry and responds with an error if it is out of range
func ParseExpiresAt(ctx *context.APIContext, expiresAt *time.Time) (expiresUnix timeutil.TimeStamp, ok bool) {
	if expiresAt == nil {
		return 0, true
	}
	expiresUnix = timeutil.TimeStamp(expiresAt.Unix())
	if expiresUnix <= timeutil.TimeStampNow() || expiresUnix.Year() > 9999 { // RFC 3339 only allows 4-digit years
		ctx.APIError(http.StatusUnprocessableEntity, "expires_at has passed or is too far in the future")
		return 0, false
	}
	return expiresUnix, true
}
