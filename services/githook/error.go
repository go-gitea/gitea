// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package githook

import (
	"fmt"
	"net/http"
)

// Error is returned when a hook rejects a push or fails to check it.
// A rejection has a UserMsg for the pusher, an internal failure has none.
type Error struct {
	Status  int
	UserMsg string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.UserMsg
}

func (e *Error) Unwrap() error {
	return e.Err
}

func forbiddenErrorf(format string, args ...any) error {
	return &Error{Status: http.StatusForbidden, UserMsg: fmt.Sprintf(format, args...)}
}

func internalErrorf(format string, args ...any) error {
	return &Error{Status: http.StatusInternalServerError, Err: fmt.Errorf(format, args...)}
}
