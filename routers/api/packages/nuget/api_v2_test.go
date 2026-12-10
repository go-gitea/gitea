// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package nuget

import (
	"slices"
	"testing"

	nuget_module "gitea.dev/modules/packages/nuget"

	"github.com/stretchr/testify/assert"
)

func TestBuildDependencyString(t *testing.T) {
	const framework = ".NETPortable,Version=v0.0,Profile=net45+win8+wp8+wpa81+monotouch+monoandroid"
	const outputLimit = 2 * nuget_module.MaxNuspecFileSize
	const entrySize = len(framework) + len("Lib.00000:1.0.0:|")
	dependencies := slices.Repeat([]nuget_module.Dependency{{ID: "Lib.00000", Version: "1.0.0"}}, outputLimit/entrySize+3)
	output := buildDependencyString(&nuget_module.Metadata{Dependencies: map[string][]nuget_module.Dependency{framework: dependencies}})
	assert.Greater(t, len(output), outputLimit)
	assert.LessOrEqual(t, len(output), outputLimit+entrySize)
}
