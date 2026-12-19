// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	"gitea.dev/models/unittest"
	pages_content "gitea.dev/modules/pages"
	pages_service "gitea.dev/services/pages"

	"github.com/stretchr/testify/require"
)

func TestCleanupPagesVersions(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	store := pages_content.NewContentStore()
	createVersion := func(repoID int64, index byte, keepForever bool) *pages_model.Version {
		t.Helper()
		content := []byte{index}
		digest := sha256.Sum256(content)
		version := &pages_model.Version{
			RepoID: repoID, TarGzSHA256: hex.EncodeToString(digest[:]),
			OriginType: pages_model.VersionOriginUpload, KeepForever: keepForever,
		}
		require.NoError(t, pages_model.InsertVersion(t.Context(), version))
		require.NoError(t, store.Save(repoID, version.TarGzSHA256, bytes.NewReader(content), int64(len(content))))
		return version
	}
	versions := []*pages_model.Version{
		createVersion(1, 1, false), createVersion(1, 2, true), createVersion(1, 3, false),
		createVersion(1, 4, false), createVersion(1, 5, true),
	}
	require.NoError(t, pages_model.InsertSite(t.Context(), &pages_model.Site{
		RepoID: 1, Enabled: true, SourceType: pages_model.PublishSourceArtifact,
		CurrentVersionID: versions[0].ID, VersionRetentionCount: 2, PagesUpdatedUnixNano: 42,
	}))

	require.NoError(t, pages_service.CleanupVersions(t.Context()))
	retained, total, err := pages_model.FindVersions(t.Context(), &pages_model.FindVersionOptions{
		ListOptions: db.ListOptionsAll, RepoID: 1,
	})
	require.NoError(t, err)
	require.EqualValues(t, 4, total)
	require.Equal(t, []*pages_model.Version{versions[4], versions[3], versions[1], versions[0]}, retained)
	for _, version := range retained {
		_, err := store.Stat(1, version.TarGzSHA256)
		require.NoError(t, err)
	}
	_, err = store.Stat(1, versions[2].TarGzSHA256)
	require.ErrorIs(t, err, os.ErrNotExist)
	site, has, err := pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, has)
	require.Equal(t, int64(42), site.PagesUpdatedUnixNano)

	old := createVersion(2, 1, false)
	latest := createVersion(2, 2, false)
	require.NoError(t, pages_model.InsertSite(t.Context(), &pages_model.Site{
		RepoID: 2, SourceType: pages_model.PublishSourceArtifact,
		CurrentVersionID: latest.ID, VersionRetentionCount: 1, PagesUpdatedUnixNano: 43,
	}))
	_, err = db.Exec(t.Context(), "UPDATE pages_site SET version_retention_count = 0 WHERE repo_id = ?", 1)
	require.NoError(t, err)
	require.NoError(t, pages_service.CleanupVersions(t.Context()))
	_, has, err = db.GetByID[pages_model.Version](t.Context(), old.ID)
	require.NoError(t, err)
	require.False(t, has, "one invalid repository must not block cleanup for later repositories")
	_, err = store.Stat(1, old.TarGzSHA256)
	require.NoError(t, err, "the same digest in another repository is independent")
}
