// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package nuget

import (
	"strings"
	"testing"

	nuget_module "gitea.dev/modules/packages/nuget"

	"github.com/stretchr/testify/assert"
)

func TestBuildDependencyString(t *testing.T) {
	const outputLimit = 2 * nuget_module.MaxNuspecFileSize
	const prefix = "Roots:1:|"
	const entry = "Lib:1:"
	framework := strings.Repeat("a", (outputLimit-len(prefix)-1)/2-len(entry))
	dependency := nuget_module.Dependency{ID: "Lib", Version: "1"}
	output := buildDependencyString(&nuget_module.Metadata{Dependencies: map[string][]nuget_module.Dependency{
		"":        {{ID: "Roots", Version: "1"}},
		framework: {dependency, dependency, dependency},
	}})
	assert.True(t, strings.HasPrefix(output, prefix+entry))
	assert.Len(t, output, outputLimit)

	output = buildDependencyString(&nuget_module.Metadata{Dependencies: map[string][]nuget_module.Dependency{
		".NETStandard2.0": {dependency},
		"net8.0":          {},
	}})
	assert.Equal(t, "Lib:1:.NETStandard2.0|::net8.0", output)
}
