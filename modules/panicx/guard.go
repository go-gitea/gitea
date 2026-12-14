// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package panicx

import (
	"fmt"

	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
)

func GuardRecovered(r any, msg string, args ...any) error {
	if r == nil {
		return nil
	}
	if !setting.IsProd || setting.IsInTesting {
		panic(fmt.Sprintf("Unexpected panic: "+msg, args...))
	}
	logMsg, logArgs := "Recovered panic: "+msg+": %v\nStacktrace: %s", append(args, r, log.Stack(2))
	log.Error(logMsg, logArgs...)
	errMsg, errArgs := "Recovered panic: "+msg+": %v", append(args, r)
	return fmt.Errorf(errMsg, errArgs...)
}

func Guard(msg string, args ...any) {
	if !setting.IsProd || setting.IsInTesting {
		return // not handled, if any panic happens, let it crash the process in dev or testing mode
	}
	if r := recover(); r != nil {
		logMsg, logArgs := "Recovered panic: "+msg+": %v\nStacktrace: %s", append(args, r, log.Stack(2))
		log.Error(logMsg, logArgs...)
	}
}
