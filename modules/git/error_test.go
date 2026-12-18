// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestErrPushRejectedMessage(t *testing.T) {
	err := &ErrPushRejected{StdErr: "remote: error: Not allowed to push  \nTo /data/repo.git\n ! [remote rejected] abc -> main (pre-receive hook declined)\n"}
	err.GenerateMessage()
	assert.Equal(t, "Not allowed to push", err.Message)

	err = &ErrPushRejected{StdErr: " ! [remote rejected] abc -> main (pre-receive hook declined)\n"}
	err.GenerateMessage()
	assert.Equal(t, "push is rejected", err.Message)

	assert.Equal(t, "refused\nsee the policy", NewErrPushRejectedByHook("refused\nerror: see the policy\n", nil).Message)
	assert.Equal(t, "push is rejected", NewErrPushRejectedByHook("", nil).Message)
}
