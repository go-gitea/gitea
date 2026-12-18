// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package panicx

import (
	"fmt"
	"slices"

	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
)

// GuardRecovered takes a recovered panic and logs it, returning an error if the panic was not nil.
// It should only be used as `defer func() { err = panicx.GuardRecovered(recover(), "some message") }()`
func GuardRecovered(r any, msg string, args ...any) error {
	if r == nil {
		return nil
	}
	if !setting.IsProd || setting.IsInTesting {
		panic(fmt.Sprintf("Unexpected panic: "+msg, args...))
	}
	errMsg, errArgs := "Recovered panic: "+msg+": %v", append(slices.Clone(args), r)
	logMsg, logArgs := "Recovered panic: "+msg+": %v\nStacktrace: %s", append(slices.Clone(args), r, log.Stack(2))
	log.Error(logMsg, logArgs...)
	return fmt.Errorf(errMsg, errArgs...)
}

// Guard is a panic guard that will recover from panics and log them.
// It should only be used as `defer panicx.Guard("some message")`
func Guard(msg string, args ...any) {
	if !setting.IsProd || setting.IsInTesting {
		return // not handled, if any panic happens, let it crash the process in dev or testing mode
	}
	if r := recover(); r != nil {
		logMsg, logArgs := "Recovered panic: "+msg+": %v\nStacktrace: %s", append(slices.Clone(args), r, log.Stack(2))
		log.Error(logMsg, logArgs...)
	}
}
