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
	chart := "apiVersion: v2\nname: gitea\nversion: 1.0.1\ndescription: &d " + strings.Repeat("a", 64*1024)

	metadata, err := ParseChartFile(strings.NewReader(chart + "\nkeywords: [*d, *d]\n"))
	assert.NoError(t, err)
	assert.Len(t, metadata.Keywords, 2)

	_, err = ParseChartFile(strings.NewReader(chart + "\nkeywords: [" + strings.Repeat("*d,", 20) + "]\n"))
	assert.ErrorIs(t, err, util.ErrInvalidArgument)

	_, err = ParseChartFile(strings.NewReader(""))
	assert.ErrorIs(t, err, ErrInvalidChart)
}
