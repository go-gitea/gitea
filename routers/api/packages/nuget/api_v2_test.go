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
	framework := strings.Repeat("a", 2*nuget_module.MaxNuspecFileSize)
	assert.Less(t, len(buildDependencyString(&nuget_module.Metadata{Dependencies: map[string][]nuget_module.Dependency{framework: {{}, {}}}})), 2*len(framework))
}
