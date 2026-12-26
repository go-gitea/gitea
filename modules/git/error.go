// Copyright 2015 The Gogs Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"fmt"
	"strings"

	"gitea.dev/modules/util"
)

// ErrNotExist commit not exist error
type ErrNotExist struct {
	ID      string
	RelPath string
}

// IsErrNotExist if some error is ErrNotExist
func IsErrNotExist(err error) bool {
	_, ok := err.(ErrNotExist)
	return ok
}

func (err ErrNotExist) Error() string {
	return fmt.Sprintf("object does not exist [id: %s, rel_path: %s]", err.ID, err.RelPath)
}

func (err ErrNotExist) Unwrap() error {
	return util.ErrNotExist
}

// ErrBranchNotExist represents a "BranchNotExist" kind of error.
type ErrBranchNotExist struct {
	Name string
}

// IsErrBranchNotExist checks if an error is a ErrBranchNotExist.
func IsErrBranchNotExist(err error) bool {
	_, ok := err.(ErrBranchNotExist)
	return ok
}

func (err ErrBranchNotExist) Error() string {
	return fmt.Sprintf("branch does not exist [name: %s]", err.Name)
}

func (err ErrBranchNotExist) Unwrap() error {
	return util.ErrNotExist
}

// ErrPushOutOfDate represents an error if merging fails due to the base branch being updated
type ErrPushOutOfDate struct {
	StdOut string
	StdErr string
	Err    error
}

// IsErrPushOutOfDate checks if an error is a ErrPushOutOfDate.
func IsErrPushOutOfDate(err error) bool {
	_, ok := err.(*ErrPushOutOfDate)
	return ok
}

func (err *ErrPushOutOfDate) Error() string {
	return fmt.Sprintf("PushOutOfDate Error: %v: %s\n%s", err.Err, err.StdErr, err.StdOut)
}

// Unwrap unwraps the underlying error
func (err *ErrPushOutOfDate) Unwrap() error {
	return fmt.Errorf("%w - %s", err.Err, err.StdErr)
}

// ErrPushRejected represents an error if merging fails due to rejection from a hook
type ErrPushRejected struct {
	hookDeclined bool
	Message      string
	StdOut       string
	StdErr       string
	Err          error
}

func (err *ErrPushRejected) HookDeclined() bool {
	return err.hookDeclined || strings.Contains(err.StdErr, "hook declined")
}

// IsErrPushRejected checks if an error is a ErrPushRejected.
func IsErrPushRejected(err error) bool {
	_, ok := err.(*ErrPushRejected)
	return ok
}

func (err *ErrPushRejected) Error() string {
	return fmt.Sprintf("PushRejected Error: %v: %s\n%s", err.Err, err.StdErr, err.StdOut)
}

// Unwrap unwraps the underlying error
func (err *ErrPushRejected) Unwrap() error {
	return fmt.Errorf("%w - %s", err.Err, err.StdErr)
}

// GenerateMessage generates the remote message from the stderr
func (err *ErrPushRejected) GenerateMessage() {
	// The stderr is like this:
	//
	// > remote: error: push is rejected .....
	// > To /work/gitea/tests/integration/gitea-integration-sqlite/gitea-repositories/user2/repo1.git
	// >  ! [remote rejected] 44e67c77559211d21b630b902cdcc6ab9d4a4f51 -> develop (pre-receive hook declined)
	// > error: failed to push some refs to '/work/gitea/tests/integration/gitea-integration-sqlite/gitea-repositories/user2/repo1.git'
	//
	// The local message contains sensitive information, so we only need the remote message
	const prefixRemote = "remote: "
	if !strings.Contains(err.StdErr, prefixRemote) {
		err.Message = "push is rejected"
		return
	}
	var remoteLines []string
	for line := range strings.SplitSeq(err.StdErr, "\n") {
		if line, ok := strings.CutPrefix(line, prefixRemote); ok {
			remoteLines = append(remoteLines, line)
		}
	}
	err.Message = hookOutputMessage(remoteLines)
}

// newErrPushRejectedByHook returns the error of a server hook rejecting a ref update, with the message a pusher would see
func newErrPushRejectedByHook(output string, err error) *ErrPushRejected {
	message := hookOutputMessage(strings.Split(output, "\n"))
	if message == "" {
		message = "push is rejected"
	}
	return &ErrPushRejected{hookDeclined: true, Message: message, StdErr: output, Err: err}
}

func hookOutputMessage(lines []string) string {
	const prefixError = "error: "
	messageBuilder := &strings.Builder{}
	for _, line := range lines {
		line = strings.TrimPrefix(line, prefixError)
		messageBuilder.WriteString(strings.TrimSpace(line) + "\n")
	}
	return strings.TrimSpace(messageBuilder.String())
}
