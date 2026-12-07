// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenameCranRVersionProperty(t *testing.T) {
	type PackageProperty struct {
		ID      int64  `xorm:"pk autoincr"`
		RefType int64  `xorm:"NOT NULL"`
		RefID   int64  `xorm:"INDEX(ref_id_name) NOT NULL"`
		Name    string `xorm:"INDEX(ref_id_name) NOT NULL"`
		Value   string `xorm:"LONGTEXT NOT NULL"`
	}

	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(PackageProperty))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert(
		&PackageProperty{RefType: 1, RefID: 1, Name: "cran.rvserion", Value: "4.2"},
		&PackageProperty{RefType: 1, RefID: 1, Name: "cran.platform", Value: "windows"},
		&PackageProperty{RefType: 1, RefID: 2, Name: "cran.rversion", Value: "4.3"},
	)
	require.NoError(t, err)

	require.NoError(t, RenameCranRVersionProperty(t.Context(), x))

	var props []PackageProperty
	require.NoError(t, x.OrderBy("id").Find(&props))
	require.Len(t, props, 3)
	assert.Equal(t, "cran.rversion", props[0].Name)
	assert.Equal(t, "4.2", props[0].Value)
	assert.Equal(t, "cran.platform", props[1].Name)
	assert.Equal(t, "cran.rversion", props[2].Name)
}
