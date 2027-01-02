// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package npm

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsValidTagName(t *testing.T) {
	for _, tag := range []string{"latest", "v4-lts", "2024-release", "7ab3c2f", "1.2.3-beta_1"} {
		assert.True(t, isValidTagName(tag), tag)
	}
	for _, tag := range []string{"", "4", "v1.4", "1.2.3", "v1.2.3-beta.1", "1.2.3+build", "1.2.3.4"} {
		assert.False(t, isValidTagName(tag), tag)
	}
}
