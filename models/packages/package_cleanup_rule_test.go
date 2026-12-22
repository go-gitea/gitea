// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package packages_test

import (
	"testing"

	packages_model "gitea.dev/models/packages"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPackageCleanupRuleCompiledPattern(t *testing.T) {
	pcr := &packages_model.PackageCleanupRule{KeepPattern: `v.+|release`, RemovePattern: `v.+|release`}
	require.NoError(t, pcr.CompiledPattern())

	assert.Regexp(t, pcr.RemovePatternMatcher, "v1.0")
	assert.Regexp(t, pcr.RemovePatternMatcher, "Release")
	assert.NotRegexp(t, pcr.RemovePatternMatcher, "prerelease")
	assert.NotRegexp(t, pcr.RemovePatternMatcher, "release-1")
	assert.Regexp(t, pcr.KeepPatternMatcher, "prerelease")
}
