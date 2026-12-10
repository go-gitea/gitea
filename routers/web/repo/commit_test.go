// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"testing"

	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGraphBranchRefs(t *testing.T) {
	branchRefs, err := graphBranchRefs([]string{"main", "refs/pull/1/head"})
	require.NoError(t, err)
	assert.Equal(t, []string{"refs/heads/main", "refs/pull/1/head"}, branchRefs)
	_, err = graphBranchRefs([]string{"main", "main^{/a{1,255}}"})
	assert.ErrorIs(t, err, util.ErrInvalidArgument)
}
