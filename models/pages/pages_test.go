// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages_test

import (
	"strings"
	"testing"

	pages_model "gitea.dev/models/pages"
	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func TestVersionDigestIsUniquePerRepository(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	digest := strings.Repeat("a", 64)
	for _, repoID := range []int64{1, 2} {
		require.NoError(t, pages_model.InsertVersion(t.Context(), &pages_model.Version{
			RepoID: repoID, TarGzSHA256: digest, OriginType: pages_model.VersionOriginUpload,
		}))
	}
	require.Error(t, pages_model.InsertVersion(t.Context(), &pages_model.Version{
		RepoID: 1, TarGzSHA256: digest, OriginType: pages_model.VersionOriginBranch,
	}))
}

func TestInstanceResultClearsPreviousSuccess(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	result := &pages_model.InstanceResult{
		InstanceID: 1, RepoID: 1, AppliedPagesUpdatedUnixNano: 11, AppliedRootUpdatedUnixNano: 20,
		ConfigApplied: true, DefaultPublished: true, ActualTarGzSHA256: strings.Repeat("a", 64),
	}
	require.NoError(t, pages_model.InsertInstanceResult(t.Context(), result))
	result.ConfigApplied, result.DefaultPublished = false, false
	result.ActualTarGzSHA256 = ""
	result.ErrorCode = pages_model.InstanceErrorContentInstallFailed
	require.NoError(t, pages_model.UpdateInstanceResult(t.Context(), result))
	stored, has, err := pages_model.GetInstanceResult(t.Context(), result.InstanceID, result.RepoID)
	require.NoError(t, err)
	require.True(t, has)
	require.Equal(t, result, stored)
}
