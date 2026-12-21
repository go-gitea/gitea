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

	for version, matches := range map[string]bool{
		"v1.0":       true,
		"Release":    true,
		"prerelease": false,
		"release-1":  false,
		"1.0-v2":     false,
	} {
		assert.Equal(t, matches, pcr.KeepPatternMatcher.MatchString(version), "keep %s", version)
		assert.Equal(t, matches, pcr.RemovePatternMatcher.MatchString(version), "remove %s", version)
	}
}
