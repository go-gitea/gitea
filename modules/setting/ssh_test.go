// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"testing"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadSSHAuthorizedKeysOptions(t *testing.T) {
	defer test.MockVariableValue(&SSH)()

	cfg, err := NewConfigProviderFromData(``)
	require.NoError(t, err)
	loadSSHFrom(cfg)
	assert.Equal(t, "no-port-forwarding,no-X11-forwarding,no-agent-forwarding,no-pty,no-user-rc,restrict", SSH.AuthorizedKeysOptions)

	cfg, err = NewConfigProviderFromData(`
[server]
SSH_AUTHORIZED_KEYS_OPTIONS = no-port-forwarding, no-X11-forwarding,,no-agent-forwarding , no-pty
`)
	require.NoError(t, err)
	loadSSHFrom(cfg)
	assert.Equal(t, "no-port-forwarding,no-X11-forwarding,no-agent-forwarding,no-pty", SSH.AuthorizedKeysOptions)
}

func TestParseAuthorizedKeysOptions(t *testing.T) {
	opts, err := parseAuthorizedKeysOptions(" restrict , no-pty ,")
	require.NoError(t, err)
	assert.Equal(t, "restrict,no-pty", opts)

	_, err = parseAuthorizedKeysOptions("restrict,no pty")
	assert.Error(t, err)

	_, err = parseAuthorizedKeysOptions("restrict,no-pty\tssh-ed25519")
	assert.Error(t, err)
}
