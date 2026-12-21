// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"strings"
	"testing"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

func TestLoadSecurityFrom(t *testing.T) {
	defer test.MockVariableValue(&Security)()
	defer test.MockVariableValue(&StartupProblems, nil)()

	assert.Equal(t, "SAMEORIGIN", Security.XFrameOptions)
	assert.Equal(t, "nosniff", Security.XContentTypeOptions)
	assert.Equal(t, "lax", Security.EgressMode)
	assert.Equal(t, "", Security.AllowedHostList)

	cfg, err := NewConfigProviderFromData(`[security]
ONLY_ALLOW_PUSH_IF_GITEA_ENVIRONMENT_SET = false
X_FRAME_OPTIONS = DENY
X_CONTENT_TYPE_OPTIONS = unset
EGRESS_MODE = Strict
ALLOWED_HOST_LIST = foo
CONTENT_SECURITY_POLICY_GENERAL = "script-src *; foo"
`)
	assert.NoError(t, err)
	loadSecurityFrom(cfg)
	assert.Contains(t, strings.Join(StartupProblems, "\n"), "ONLY_ALLOW_PUSH_IF_GITEA_ENVIRONMENT_SET")
	assert.Equal(t, "DENY", Security.XFrameOptions)
	assert.Equal(t, "unset", Security.XContentTypeOptions)
	assert.Equal(t, "strict", Security.EgressMode)
	assert.Equal(t, "foo", Security.AllowedHostList)
	assert.Equal(t, "script-src *; foo", Security.ContentSecurityPolicyGeneral)
}
