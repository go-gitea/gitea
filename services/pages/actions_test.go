// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"archive/zip"
	"bytes"
	"io"
	"net/url"
	"strconv"
	"testing"
	"time"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	pages_content "gitea.dev/modules/pages"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	actions_service "gitea.dev/services/actions"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestActionsRefMatchesSite(t *testing.T) {
	site := &pages_model.Site{SourceBranch: "main"}
	assert.True(t, isActionsRefAllowed(site, &actionsOIDCClaims{Ref: "refs/heads/main", RefType: "branch"}))
	assert.False(t, isActionsRefAllowed(site, &actionsOIDCClaims{Ref: "refs/tags/main", RefType: "tag"}))
	assert.False(t, isActionsRefAllowed(site, &actionsOIDCClaims{Ref: "refs/heads/other", RefType: "branch"}))
	site.SourceBranch = ""
	assert.True(t, isActionsRefAllowed(site, &actionsOIDCClaims{Ref: "refs/tags/main", RefType: "tag"}))
}

func TestWriteActionsArchiveChecksZIPMembers(t *testing.T) {
	backend, err := storage.NewLocalStorage(t.Context(), &setting.Storage{Path: t.TempDir()})
	require.NoError(t, err)
	defer test.MockVariableValue(&storage.ActionsArtifacts, backend)()

	limits := pages_content.ConfiguredLimits()
	extra := test.WriteZipArchive(map[string]string{"artifact.tar": "data", "extra.txt": "data"})
	_, err = backend.Save("extra.zip", extra, int64(extra.Len()))
	require.NoError(t, err)
	require.ErrorIs(t, writeActionsArchive(io.Discard, "extra.zip", limits), ErrActionsArtifact)

	for _, tt := range []struct {
		name string
		size uint64
		want error
	}{
		{"oversized.zip", uint64(limits.MaxTarBytes + 1), pages_content.ErrArchiveTooLarge},
		{"bad-checksum.zip", 4, ErrActionsArtifact},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var payload bytes.Buffer
			zw := zip.NewWriter(&payload)
			w, err := zw.CreateRaw(&zip.FileHeader{
				Name: "artifact.tar", Method: zip.Store, CRC32: 1,
				CompressedSize64: 4, UncompressedSize64: tt.size,
			})
			require.NoError(t, err)
			_, err = io.WriteString(w, "data")
			require.NoError(t, err)
			require.NoError(t, zw.Close())
			_, err = backend.Save(tt.name, &payload, int64(payload.Len()))
			require.NoError(t, err)
			require.ErrorIs(t, writeActionsArchive(io.Discard, tt.name, limits), tt.want)
		})
	}
}

func TestCommitActionsArtifactPublishesValidatedContent(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	actionsBackend, err := storage.NewLocalStorage(t.Context(), &setting.Storage{Path: t.TempDir()})
	require.NoError(t, err)
	pagesBackend, err := storage.NewLocalStorage(t.Context(), &setting.Storage{Path: t.TempDir()})
	require.NoError(t, err)
	defer test.MockVariableValue(&storage.ActionsArtifacts, actionsBackend)()
	defer test.MockVariableValue(&storage.Pages, pagesBackend)()

	task, err := actions_model.GetTaskByID(t.Context(), 47)
	require.NoError(t, err)
	require.NoError(t, task.LoadJob(t.Context()))
	require.NoError(t, task.Job.LoadAttributes(t.Context()))
	permissions := repo_model.MakeWriteAllActionsTokenPermissions()
	task.Job.TokenPermissions = &permissions
	attempt := &actions_model.ActionRunAttempt{
		RepoID: task.RepoID, RunID: task.Job.RunID, Attempt: 1, TriggerUserID: task.Job.Run.TriggerUserID, Status: actions_model.StatusRunning,
	}
	require.NoError(t, db.Insert(t.Context(), attempt))
	task.Job.RunAttemptID = attempt.ID
	task.Job.Attempt = attempt.Attempt

	artifact := &actions_model.ActionArtifact{StoragePath: "pages.zip"}
	artifact.RunID = task.Job.RunID
	artifact.RunAttemptID = attempt.ID
	artifact.RunnerID = task.RunnerID
	artifact.RepoID = task.RepoID
	artifact.OwnerID = task.OwnerID
	artifact.CommitSHA = task.Job.CommitSHA
	artifact.ContentEncodingOrType = actions_model.ContentTypeZip
	artifact.ArtifactName = "github-pages"
	artifact.ArtifactPath = "artifact.tar"
	artifact.Status = actions_model.ArtifactStatusUploadConfirmed
	require.NoError(t, db.Insert(t.Context(), artifact))

	_, err = SaveSiteSettings(t.Context(), task.RepoID, SiteSettings{Enabled: true, SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	repo, err := repo_model.GetRepositoryByID(t.Context(), task.RepoID)
	require.NoError(t, err)
	require.NoError(t, repo.LoadOwner(t.Context()))
	request := api.PagesDeploymentOption{
		ArtifactID: artifact.ID, PagesBuildVersion: "wrong-commit-sha", OIDCToken: signPagesOIDCToken(t, repo, task, attempt.Attempt),
	}
	_, err = CommitActionsArtifact(t.Context(), task.RepoID, task, request)
	require.ErrorIs(t, err, ErrActionsDeploymentRequest)

	request.PagesBuildVersion = task.Job.CommitSHA
	storeArtifact := func(name string) {
		t.Helper()
		site := test.WriteTarArchive(map[string]string{name: "published"})
		payload := test.WriteZipArchive(map[string]string{"artifact.tar": site.String()})
		_, err := actionsBackend.Save(artifact.StoragePath, payload, int64(payload.Len()))
		require.NoError(t, err)
	}
	storeArtifact("../index.html")
	_, err = CommitActionsArtifact(t.Context(), task.RepoID, task, request)
	require.ErrorIs(t, err, pages_content.ErrArchivePath)
	storeArtifact("index.html")
	result, err := CommitActionsArtifact(t.Context(), task.RepoID, task, request)
	require.NoError(t, err)
	require.NotEmpty(t, result.Digest)

	site, has, err := pages_model.GetSiteByRepoID(t.Context(), task.RepoID)
	require.NoError(t, err)
	require.True(t, has)
	version, has, err := pages_model.GetCurrentVersion(t.Context(), site)
	require.NoError(t, err)
	require.True(t, has)
	assert.Equal(t, result.Digest, version.TarGzSHA256)
	assert.Equal(t, pages_model.PublishSourceArtifact, site.SourceType)
	assert.Equal(t, pages_model.VersionOriginActions, version.OriginType)
	assert.Equal(t, task.Job.RunID, version.OriginActionRunID)

	// Reusing the same content in another run keeps the first run as its origin.
	repeated, err := commitContent(t.Context(), task.RepoID, contentCommitOptions{
		WriteArchive: func(dst io.Writer, limits pages_content.Limits) error {
			return writeActionsArchive(dst, artifact.StoragePath, limits)
		},
		Origin: pages_model.VersionOriginActions, RequiredSource: pages_model.PublishSourceArtifact,
		ActionRunID: task.Job.RunID + 1,
	})
	require.NoError(t, err)
	assert.Equal(t, version.ID, repeated.Version.ID)
	assert.Equal(t, task.Job.RunID, repeated.Version.OriginActionRunID)

	_, err = SaveSiteSettings(t.Context(), task.RepoID, SiteSettings{SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	_, err = CommitActionsArtifact(t.Context(), task.RepoID, task, request)
	require.ErrorIs(t, err, ErrSourceChanged)
}

func signPagesOIDCToken(t *testing.T, repo *repo_model.Repository, task *actions_model.ActionTask, attempt int64) string {
	t.Helper()
	now := time.Now()
	claims := &actionsOIDCClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: actions_service.OIDCIssuer(), Audience: jwt.ClaimStrings{setting.AppURL + url.PathEscape(repo.OwnerName)},
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)), NotBefore: jwt.NewNumericDate(now.Add(-time.Minute)), IssuedAt: jwt.NewNumericDate(now),
		},
		RepositoryID: strconv.FormatInt(repo.ID, 10), RepositoryOwnerID: strconv.FormatInt(repo.OwnerID, 10),
		RunID: strconv.FormatInt(task.Job.RunID, 10), RunAttempt: strconv.FormatInt(attempt, 10),
		Ref: task.Job.Run.Ref, RefType: "branch", SHA: task.Job.CommitSHA,
	}
	key, err := actions_service.OIDCSigningKey()
	require.NoError(t, err)
	token := jwt.NewWithClaims(key.SigningMethod(), claims)
	key.PreProcessToken(token)
	raw, err := token.SignedString(key.SignKey())
	require.NoError(t, err)
	return raw
}
