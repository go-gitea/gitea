// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGraphBranchRefs(t *testing.T) {
	assert.Equal(t,
		[]string{"refs/heads/main", "refs/pull/1/head"},
		graphBranchRefs([]string{"main", "main^{/a{1,255}}", "refs/pull/1/head"}),
	)
}
