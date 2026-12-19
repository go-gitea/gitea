// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"archive/zip"
	"compress/flate"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	repo_model "gitea.dev/models/repo"
	pages_content "gitea.dev/modules/pages"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	actions_service "gitea.dev/services/actions"

	"github.com/golang-jwt/jwt/v5"
)

var (
	ErrActionsDeploymentRequest = errors.New("invalid Pages Actions deployment request")
	ErrActionsDeploymentAuth    = errors.New("Pages Actions deployment is not authorized")
	ErrActionsArtifact          = errors.New("Pages Actions artifact is unavailable")
	ErrActionsPreview           = errors.New("Pages preview deployments are not supported")
)

type ActionsDeploymentResult struct {
	Digest  string
	PageURL string
}

type ActionsDeploymentStatus string

const (
	ActionsDeploymentStatusInProgress ActionsDeploymentStatus = "in_progress"
	ActionsDeploymentStatusSuccess    ActionsDeploymentStatus = "success"
	ActionsDeploymentStatusFailure    ActionsDeploymentStatus = "failure"
	ActionsDeploymentStatusCancelled  ActionsDeploymentStatus = "cancelled"
)

type actionsOIDCClaims struct {
	jwt.RegisteredClaims
	RepositoryID      string `json:"repository_id"`
	RepositoryOwnerID string `json:"repository_owner_id"`
	RunID             string `json:"run_id"`
	RunAttempt        string `json:"run_attempt"`
	Ref               string `json:"ref"`
	RefType           string `json:"ref_type"`
	SHA               string `json:"sha"`
}

// CommitActionsArtifact validates the authenticated Actions task and converts
// its single artifact.tar ZIP member to the common Pages TAR.GZ object.
func CommitActionsArtifact(ctx context.Context, repoID int64, task *actions_model.ActionTask, req api.PagesDeploymentOption) (*ActionsDeploymentResult, error) {
	if repoID <= 0 || task == nil || task.ID <= 0 || req.ArtifactID <= 0 || req.PagesBuildVersion == "" || req.OIDCToken == "" {
		return nil, ErrActionsDeploymentRequest
	}
	if req.Preview {
		return nil, ErrActionsPreview
	}
	repo, claims, err := authorizeActionsDeployment(ctx, repoID, task, req)
	if err != nil {
		return nil, err
	}
	artifact, err := getPagesArtifactForTask(ctx, task, req.ArtifactID)
	if err != nil {
		return nil, err
	}
	if artifact.CommitSHA != req.PagesBuildVersion {
		return nil, ErrActionsArtifact
	}
	result, err := commitContent(ctx, repoID, contentCommitOptions{
		Origin: pages_model.VersionOriginActions, RequiredSource: pages_model.PublishSourceArtifact,
		ActionRunID: task.Job.RunID,
		WriteArchive: func(dst io.Writer, limits pages_content.Limits) error {
			return writeActionsArchive(dst, artifact.StoragePath, limits)
		},
		ValidateSource: func(_ context.Context, site *pages_model.Site) error {
			if !isActionsRefAllowed(site, claims) {
				return ErrActionsDeploymentAuth
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	return &ActionsDeploymentResult{
		Digest: result.Version.TarGzSHA256, PageURL: FirstDefaultSiteURL(ctx, repo),
	}, nil
}

func authorizeActionsDeployment(ctx context.Context, repoID int64, task *actions_model.ActionTask, req api.PagesDeploymentOption) (*repo_model.Repository, *actionsOIDCClaims, error) {
	if task.RepoID != repoID || task.Status != actions_model.StatusRunning {
		return nil, nil, ErrActionsDeploymentAuth
	}
	if err := task.LoadJob(ctx); err != nil {
		return nil, nil, fmt.Errorf("authorizeActionsDeployment: load job: %w", err)
	}
	if task.Job == nil || task.Job.RepoID != repoID {
		return nil, nil, ErrActionsDeploymentAuth
	}
	if err := task.Job.LoadAttributes(ctx); err != nil {
		return nil, nil, fmt.Errorf("authorizeActionsDeployment: load job attributes: %w", err)
	}
	repo, err := repo_model.GetRepositoryByID(ctx, repoID)
	if err != nil {
		if errors.Is(err, util.ErrNotExist) {
			return nil, nil, ErrActionsDeploymentAuth
		}
		return nil, nil, fmt.Errorf("authorizeActionsDeployment: load repository: %w", err)
	}
	if repo.IsArchived || repo.IsEmpty {
		return nil, nil, ErrActionsDeploymentAuth
	}
	if err := repo.LoadOwner(ctx); err != nil {
		return nil, nil, fmt.Errorf("authorizeActionsDeployment: load repository owner: %w", err)
	}
	perms, err := actions_model.ComputeTaskTokenPermissions(ctx, task, repo)
	if err != nil {
		return nil, nil, fmt.Errorf("authorizeActionsDeployment: compute task permissions: %w", err)
	}
	if !perms.Pages || !perms.IDToken {
		return nil, nil, ErrActionsDeploymentAuth
	}
	claims, err := verifyActionsOIDC(ctx, req.OIDCToken, repo, task)
	if err != nil {
		return nil, nil, fmt.Errorf("authorizeActionsDeployment: %w: %v", ErrActionsDeploymentAuth, err)
	}
	if req.PagesBuildVersion != task.Job.CommitSHA {
		return nil, nil, ErrActionsDeploymentRequest
	}
	site, has, err := pages_model.GetSiteByRepoID(ctx, repoID)
	if err != nil {
		return nil, nil, fmt.Errorf("authorizeActionsDeployment: load Pages site: %w", err)
	}
	if !has || site.Deleted || !site.Enabled || site.SourceType != pages_model.PublishSourceArtifact {
		return nil, nil, ErrSourceChanged
	}
	if !isActionsRefAllowed(site, claims) {
		return nil, nil, ErrActionsDeploymentAuth
	}
	return repo, claims, nil
}

func isActionsRefAllowed(site *pages_model.Site, claims *actionsOIDCClaims) bool {
	return site.SourceBranch == "" || (claims.RefType == "branch" && claims.Ref == "refs/heads/"+site.SourceBranch)
}

func getPagesArtifactForTask(ctx context.Context, task *actions_model.ActionTask, artifactID int64) (*actions_model.ActionArtifact, error) {
	if task == nil || task.Job == nil {
		return nil, ErrActionsArtifact
	}
	attempts, err := actions_model.GetArtifactAttemptIDs(ctx, task.Job)
	if err != nil {
		return nil, err
	}
	artifact, has, err := db.GetByID[actions_model.ActionArtifact](ctx, artifactID)
	if err != nil {
		return nil, fmt.Errorf("getPagesArtifactForTask: load artifact: %w", err)
	}
	if !has {
		return nil, ErrActionsArtifact
	}
	if artifact.RepoID != task.RepoID || artifact.RunID != task.Job.RunID ||
		!slices.Contains(attempts, artifact.RunAttemptID) || artifact.Status != actions_model.ArtifactStatusUploadConfirmed {
		return nil, ErrActionsArtifact
	}
	if artifact.ExpiredUnix != 0 && artifact.ExpiredUnix <= timeutil.TimeStampNow() {
		return nil, ErrActionsArtifact
	}
	if artifact.StoragePath == "" || artifact.ContentEncodingOrType != actions_model.ContentTypeZip {
		return nil, ErrActionsArtifact
	}
	return artifact, nil
}

func artifactZIPError(err error) error {
	_, corrupt := errors.AsType[flate.CorruptInputError](err)
	if corrupt || errors.Is(err, zip.ErrFormat) || errors.Is(err, zip.ErrAlgorithm) || errors.Is(err, zip.ErrChecksum) ||
		errors.Is(err, zip.ErrInsecurePath) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrActionsArtifact
	}
	return err
}

func writeActionsArchive(dst io.Writer, storagePath string, limits pages_content.Limits) error {
	maxZipSize := limits.MaxCompressedBytes + 1024*1024
	object, err := storage.ActionsArtifacts.Open(storagePath)
	if err != nil {
		return fmt.Errorf("writeActionsArchive: open artifact: %w", err)
	}
	defer object.Close()
	info, err := object.Stat()
	if err != nil {
		return fmt.Errorf("writeActionsArchive: stat artifact: %w", err)
	}
	if info.Size() > maxZipSize {
		return pages_content.ErrArchiveTooLarge
	}

	// ZIP needs random access, which remote storage objects need not provide.
	file, cleanup, err := setting.AppDataTempDir("pages").CreateTempFileRandom("artifact-*.zip")
	if err != nil {
		return err
	}
	defer cleanup()
	size, err := io.Copy(file, io.LimitReader(object, maxZipSize+1))
	if err != nil {
		return err
	}
	if size > maxZipSize {
		return pages_content.ErrArchiveTooLarge
	}
	archive, err := zip.NewReader(file, size)
	if err != nil {
		return artifactZIPError(err)
	}
	if len(archive.File) != 1 || archive.File[0].Name != "artifact.tar" || !archive.File[0].Mode().IsRegular() {
		return ErrActionsArtifact
	}
	entry := archive.File[0]
	if entry.UncompressedSize64 > uint64(limits.MaxTarBytes) {
		return pages_content.ErrArchiveTooLarge
	}
	in, err := entry.Open()
	if err != nil {
		return artifactZIPError(err)
	}
	defer in.Close()
	gz := gzip.NewWriter(dst)
	_, err = io.Copy(gz, in)
	return errors.Join(artifactZIPError(err), gz.Close())
}

func verifyActionsOIDC(ctx context.Context, raw string, repo *repo_model.Repository, task *actions_model.ActionTask) (*actionsOIDCClaims, error) {
	key, err := actions_service.OIDCSigningKey()
	if err != nil {
		return nil, err
	}
	claims := new(actionsOIDCClaims)
	token, err := jwt.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
		if token.Method.Alg() != actions_service.OIDCSigningAlgorithm {
			return nil, errors.New("unexpected OIDC signing algorithm")
		}
		return key.VerifyKey(), nil
	})
	if err != nil || !token.Valid {
		return nil, errors.New("invalid OIDC token")
	}
	if claims.Issuer != actions_service.OIDCIssuer() || !slices.Contains(claims.Audience, setting.AppURL+url.PathEscape(repo.OwnerName)) {
		return nil, errors.New("OIDC issuer or audience mismatch")
	}
	if claims.RepositoryID != strconv.FormatInt(repo.ID, 10) || claims.RepositoryOwnerID != strconv.FormatInt(repo.OwnerID, 10) ||
		claims.RunID != strconv.FormatInt(task.Job.RunID, 10) || claims.SHA != task.Job.CommitSHA || claims.Ref != task.Job.Run.Ref {
		return nil, errors.New("OIDC repository or run mismatch")
	}
	attempt, err := actions_model.GetRunAttemptByRepoAndID(ctx, repo.ID, task.Job.RunAttemptID)
	if err != nil || claims.RunAttempt != strconv.FormatInt(attempt.Attempt, 10) {
		return nil, errors.New("OIDC run attempt mismatch")
	}
	return claims, nil
}

// GetActionsDeploymentStatus reports the current content status polled by
// actions/deploy-pages.
func GetActionsDeploymentStatus(ctx context.Context, repoID int64, digest string) (ActionsDeploymentStatus, error) {
	if repoID <= 0 || !pages_content.IsValidDigest(digest) {
		return "", ErrActionsDeploymentRequest
	}
	site, has, err := pages_model.GetSiteByRepoID(ctx, repoID)
	if err != nil {
		return "", err
	}
	if !has || site.Deleted {
		return "", util.ErrNotExist
	}
	version, has, err := pages_model.GetCurrentVersion(ctx, site)
	if err != nil {
		return "", err
	}
	if !site.Enabled || !has || version.TarGzSHA256 != digest {
		return ActionsDeploymentStatusCancelled, nil
	}
	instances, err := pages_model.ListInstanceDeployments(ctx, site)
	if err != nil {
		return "", err
	}
	var status DeploymentStatus
	for _, instance := range instances {
		status = status.merge(resolveInstanceStatus(instance, digest, false).Status)
	}
	switch status {
	case DeploymentStatusPublished:
		return ActionsDeploymentStatusSuccess, nil
	case DeploymentStatusFailed:
		return ActionsDeploymentStatusFailure, nil
	default:
		return ActionsDeploymentStatusInProgress, nil
	}
}
