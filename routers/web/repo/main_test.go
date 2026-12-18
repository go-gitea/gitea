// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"testing"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/markup"

	_ "gitea.dev/modules/markup/orgmode"
)

func TestMain(m *testing.M) {
	markup.RefreshFileNamePatterns()
	unittest.MainTest(m)
}
