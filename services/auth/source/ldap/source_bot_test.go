// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package ldap

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsDNBelow(t *testing.T) {
	base := "ou=Service Accounts,dc=example,dc=com"
	assert.True(t, isDNBelow("cn=ci,ou=Service Accounts,dc=example,dc=com", base))
	assert.True(t, isDNBelow("CN=ci,OU=ci,OU=service accounts,DC=Example,DC=com", base))
	assert.False(t, isDNBelow(base, base))
	assert.False(t, isDNBelow("cn=ci,ou=People,dc=example,dc=com", base))
	assert.False(t, isDNBelow(`cn=a\,ou=Service Accounts,dc=example,dc=com`, base))
}

func TestValidateBotSettings(t *testing.T) {
	assert.NoError(t, (&Source{}).ValidateBotSettings())
	assert.NoError(t, (&Source{BotFilter: "(memberOf=cn=bots,dc=example,dc=com)", BotSearchBase: "ou=bots,dc=example,dc=com"}).ValidateBotSettings())
	assert.Error(t, (&Source{BotFilter: "(memberOf=cn=bots"}).ValidateBotSettings())
	assert.Error(t, (&Source{BotSearchBase: "bots"}).ValidateBotSettings())
}
