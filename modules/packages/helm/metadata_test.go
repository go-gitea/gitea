// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package helm

import (
	"strings"
	"testing"

	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
)

func TestParseChartFile(t *testing.T) {
	for _, alias := range []string{"*name", "&items [*items]"} {
		_, err := ParseChartFile(strings.NewReader("apiVersion: v2\nname: &name chart\nversion: 1.0.0\nignored: " + alias))
		assert.ErrorIs(t, err, util.ErrInvalidArgument, alias)
	}

	_, err := ParseChartFile(strings.NewReader("~"))
	assert.ErrorIs(t, err, ErrInvalidChart)
}
