// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"time"

	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/services/context"
)

func ParseDeadlineDateToEndOfDay(date string) (timeutil.TimeStamp, error) {
	if date == "" {
		return 0, nil
	}
	deadline, err := time.ParseInLocation("2006-01-02", date, setting.DefaultUILocation)
	if err != nil {
		return 0, err
	}
	deadline = time.Date(deadline.Year(), deadline.Month(), deadline.Day(), 23, 59, 59, 0, deadline.Location())
	return timeutil.TimeStamp(deadline.Unix()), nil
}

// ParseExpiresDate parses the date submitted by the "shared/expires_field" template, 0 means that it never expires.
// It responds with an error if the date is invalid or has passed.
func ParseExpiresDate(ctx *context.Context, date string) (expiresUnix timeutil.TimeStamp, ok bool) {
	expiresUnix, err := ParseDeadlineDateToEndOfDay(date)
	if err != nil || (expiresUnix != 0 && expiresUnix <= timeutil.TimeStampNow()) {
		ctx.JSONErrorWithField(ctx.Tr("settings.expires_invalid"), "expires")
		return 0, false
	}
	return expiresUnix, true
}

func ApplyAPIDeadlineTimestamp(field *timeutil.TimeStamp, input optional.Option[*string], remove *bool) (changed bool, err error) {
	old := *field
	if remove != nil && *remove || input.Has() && (input.Value() == nil || *input.Value() == "") {
		*field = 0
		return old != *field, nil
	}

	if !input.Has() {
		return false, nil
	}
	inputValue := *input.Value()

	formats := []string{
		"2006-01-02",
		"2006-01-02 15:04:05",
		time.RFC3339,
	}
	for _, format := range formats {
		t, err := time.ParseInLocation(format, inputValue, setting.DefaultUILocation)
		if err == nil {
			ts := time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, setting.DefaultUILocation).Unix()
			if ts < 86400*2 {
				ts = 0 // tolerate timezone difference between server and client
			}
			*field = timeutil.TimeStamp(ts)
			return old != *field, nil
		}
	}
	return false, util.NewInvalidArgumentErrorf("invalid date format: %s", inputValue)
}
