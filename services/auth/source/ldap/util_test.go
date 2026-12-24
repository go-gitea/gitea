// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package ldap

import (
	"testing"

	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeUsername(t *testing.T) {
	assert.Equal(t, "john.doe", normalizeUsername("john.doe"))
	assert.Equal(t, "Foo-Baz", normalizeUsername("Foo.-Baz"))
	assert.Equal(t, "foo-baz", normalizeUsername("_foo__baz."))

	assert.Equal(t, "foo.-baz", directoryUsername(&user_model.User{Name: "Foo-Baz", LoginName: "Foo.-Baz"}))
	assert.Equal(t, "john", directoryUsername(&user_model.User{Name: "john", LowerName: "john", LoginName: "john@example.com"}))
}
