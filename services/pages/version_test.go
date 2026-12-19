// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages_test

import (
	"os"
	"strings"
	"testing"

	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	pages_content "gitea.dev/modules/pages"
	"gitea.dev/modules/util"
	pages_service "gitea.dev/services/pages"

	"github.com/stretchr/testify/require"
)

func TestPagesVersionMetadata(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	created := uploadPagesVersion(t, "version metadata")
	site, has, err := pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, has)
	previousUpdate := site.PagesUpdatedUnixNano

	comment := "  production candidate  "
	keepForever := true
	updated, err := pages_service.UpdateVersionMetadata(t.Context(), 1, created.Version.ID, pages_service.VersionMetadataUpdate{
		Comment: &comment, KeepForever: &keepForever,
	})
	require.NoError(t, err)
	require.Equal(t, "production candidate", updated.Comment)
	require.True(t, updated.KeepForever)
	site, _, err = pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.Equal(t, previousUpdate, site.PagesUpdatedUnixNano)

	reused := uploadPagesVersion(t, "version metadata")
	require.Equal(t, created.Version.ID, reused.Version.ID)
	require.Equal(t, updated.Comment, reused.Version.Comment)
	require.True(t, reused.Version.KeepForever)
	require.Equal(t, previousUpdate, reused.PagesUpdatedUnixNano)

	newline := "first\nsecond"
	_, err = pages_service.UpdateVersionMetadata(t.Context(), 1, created.Version.ID, pages_service.VersionMetadataUpdate{Comment: &newline})
	require.ErrorIs(t, err, util.ErrInvalidArgument)
	tooLong := strings.Repeat("a", pages_model.MaxVersionCommentLength+1)
	_, err = pages_service.UpdateVersionMetadata(t.Context(), 1, created.Version.ID, pages_service.VersionMetadataUpdate{Comment: &tooLong})
	require.ErrorIs(t, err, util.ErrInvalidArgument)
	unicodeComment := strings.Repeat("页", pages_model.MaxVersionCommentLength)
	updated, err = pages_service.UpdateVersionMetadata(t.Context(), 1, created.Version.ID, pages_service.VersionMetadataUpdate{Comment: &unicodeComment})
	require.NoError(t, err)
	require.Equal(t, unicodeComment, updated.Comment)
	_, err = pages_service.UpdateVersionMetadata(t.Context(), 1, created.Version.ID, pages_service.VersionMetadataUpdate{})
	require.ErrorIs(t, err, util.ErrInvalidArgument)
	_, err = pages_service.UpdateVersionMetadata(t.Context(), 2, created.Version.ID, pages_service.VersionMetadataUpdate{KeepForever: &keepForever})
	require.ErrorIs(t, err, util.ErrNotExist)
}

func TestDeletePagesVersion(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	first := uploadPagesVersion(t, "first")
	current := uploadPagesVersion(t, "current")
	site, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{
		Enabled: true, SourceType: pages_model.PublishSourceArtifact,
	})
	require.NoError(t, err)
	previousUpdate := site.PagesUpdatedUnixNano

	require.NoError(t, pages_service.DeleteVersion(t.Context(), 1, current.Version.ID))
	_, has, err := db.GetByID[pages_model.Version](t.Context(), current.Version.ID)
	require.NoError(t, err)
	require.False(t, has)
	_, err = pages_content.NewContentStore().Stat(1, current.Version.TarGzSHA256)
	require.ErrorIs(t, err, os.ErrNotExist)
	site, has, err = pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, has)
	require.False(t, site.Enabled)
	require.Zero(t, site.CurrentVersionID)
	require.Greater(t, site.PagesUpdatedUnixNano, previousUpdate)
	status, err := pages_service.GetActionsDeploymentStatus(t.Context(), 1, current.Version.TarGzSHA256)
	require.NoError(t, err)
	require.Equal(t, pages_service.ActionsDeploymentStatusCancelled, status)

	keepForever := true
	_, err = pages_service.UpdateVersionMetadata(t.Context(), 1, first.Version.ID, pages_service.VersionMetadataUpdate{KeepForever: &keepForever})
	require.NoError(t, err)
	require.NoError(t, pages_service.DeleteVersion(t.Context(), 1, first.Version.ID))
	_, has, err = db.GetByID[pages_model.Version](t.Context(), first.Version.ID)
	require.NoError(t, err)
	require.False(t, has)
	_, err = pages_content.NewContentStore().Stat(1, first.Version.TarGzSHA256)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.ErrorIs(t, pages_service.DeleteVersion(t.Context(), 1, first.Version.ID), util.ErrNotExist)
}

func TestPagesVersionReuseAndRestore(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	first := uploadPagesVersion(t, "first")
	firstTime := first.PagesUpdatedUnixNano
	repeated := uploadPagesVersion(t, "first")
	require.Equal(t, first.Version.ID, repeated.Version.ID)
	require.Equal(t, firstTime, repeated.PagesUpdatedUnixNano)
	second := uploadPagesVersion(t, "second")
	third := uploadPagesVersion(t, "third")
	require.NotEqual(t, second.Version.ID, third.Version.ID)

	versions, total, err := pages_model.FindVersions(t.Context(), &pages_model.FindVersionOptions{ListOptions: db.ListOptionsAll, RepoID: 1})
	require.NoError(t, err)
	require.EqualValues(t, 3, total)
	require.Len(t, versions, 3)
	_, err = pages_content.NewContentStore().Stat(1, first.Version.TarGzSHA256)
	require.NoError(t, err)

	_, err = pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{Enabled: false, SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	restored, err := pages_service.RestoreVersion(t.Context(), 1, second.Version.ID)
	require.NoError(t, err)
	require.Equal(t, second.Version.ID, restored.Version.ID)
	site, has, err := pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, has)
	require.False(t, site.Enabled)
	require.Equal(t, pages_model.PublishSourceArtifact, site.SourceType)
	require.Equal(t, second.Version.ID, site.CurrentVersionID)

	restoredAgain, err := pages_service.RestoreVersion(t.Context(), 1, second.Version.ID)
	require.NoError(t, err)
	require.Equal(t, restored.PagesUpdatedUnixNano, restoredAgain.PagesUpdatedUnixNano)
	other := &pages_model.Version{RepoID: 2, TarGzSHA256: strings.Repeat("f", 64), OriginType: pages_model.VersionOriginUpload}
	require.NoError(t, pages_model.InsertVersion(t.Context(), other))
	_, err = pages_service.RestoreVersion(t.Context(), 1, other.ID)
	require.ErrorIs(t, err, util.ErrNotExist)
	require.ErrorIs(t, pages_service.DeleteVersion(t.Context(), 1, other.ID), util.ErrNotExist)
	unittest.AssertExistsAndLoadBean(t, other)
	require.NoError(t, pages_content.NewContentStore().Delete(1, third.Version.TarGzSHA256))
	_, err = pages_service.RestoreVersion(t.Context(), 1, third.Version.ID)
	require.Error(t, err)
	_, err = db.GetEngine(t.Context()).ID(1).Cols("is_archived").Update(&repo_model.Repository{IsArchived: true})
	require.NoError(t, err)
	_, err = pages_service.RestoreVersion(t.Context(), 1, second.Version.ID)
	require.ErrorContains(t, err, "archived")
}
