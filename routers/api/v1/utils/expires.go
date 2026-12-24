// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package utils

import (
	"net/http"
	"time"

	"gitea.dev/modules/timeutil"
	"gitea.dev/services/context"
)

// ParseExpiresAt converts the optional "expires_at" of a new credential, and responds with an error if it is out of range
func ParseExpiresAt(ctx *context.APIContext, expiresAt *time.Time) (expiresUnix timeutil.TimeStamp, ok bool) {
	if expiresAt == nil {
		return 0, true
	}
	expiresUnix = timeutil.TimeStamp(expiresAt.Unix())
	if expiresUnix <= timeutil.TimeStampNow() || expiresUnix.Year() > 9999 { // JSON can't represent later years
		ctx.APIError(http.StatusUnprocessableEntity, "expires_at must be in the future and not after the year 9999")
		return 0, false
	}
	return expiresUnix, true
}
