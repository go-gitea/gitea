// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"net/http"
	"testing"

	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
)

func TestGraphInvalidBranch(t *testing.T) {
	ctx, resp := contexttest.MockContext(t, "/?branch=main%5E%7B%2Fa%7B1%2C255%7D%7D")
	Graph(ctx)
	assert.Equal(t, http.StatusBadRequest, resp.Code)
}
