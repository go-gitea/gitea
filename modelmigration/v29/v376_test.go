// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddSecurityReportTables(t *testing.T) {
	x, deferrable := migrationtest.PrepareTestEnv(t, 0)
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	require.NoError(t, AddSecurityReportTables(t.Context(), x))
	for _, table := range []string{"security_report", "security_report_index", "security_report_activity", "security_report_guest", "security_report_label"} {
		exist, err := x.IsTableExist(table)
		require.NoError(t, err)
		assert.True(t, exist, table)
	}
	_, err := x.Insert(&securityReport376{UUID: "a", RepoID: 1, Index: 1, Title: "t", State: 1})
	require.NoError(t, err)
	_, err = x.Insert(&securityReport376{UUID: "b", RepoID: 1, Index: 1, Title: "t", State: 1})
	assert.Error(t, err, "the index is unique per repository")
}
