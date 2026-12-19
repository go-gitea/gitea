// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"context"
	"errors"
	"fmt"
	"io"

	pages_model "gitea.dev/models/pages"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/log"
	pages_content "gitea.dev/modules/pages"
	"gitea.dev/modules/setting"
)

var ErrSourceChanged = errors.New("Pages source changed while publishing")

// ContentCommitResult identifies the retained version and synchronization time
// produced by a content operation.
type ContentCommitResult struct {
	Version              *pages_model.Version
	PagesUpdatedUnixNano int64
}

type contentCommitOptions struct {
	Origin         pages_model.VersionOrigin
	RequiredSource pages_model.PublishSource
	ActionRunID    int64
	WriteArchive   func(io.Writer, pages_content.Limits) error
	ValidateSource func(context.Context, *pages_model.Site) error
}

// loadPublishableSite checks the repository facts shared by every content
// source. Callers run it before storing content and again in the transaction
// that selects the current version.
func loadPublishableSite(ctx context.Context, repoID int64, opts contentCommitOptions) (*pages_model.Site, bool, error) {
	site, has, err := pages_model.GetSiteByRepoID(ctx, repoID)
	if err != nil {
		return nil, false, err
	}
	if !has {
		if opts.Origin != pages_model.VersionOriginUpload {
			return nil, false, ErrSourceChanged
		}
		site = &pages_model.Site{
			RepoID: repoID, SourceType: pages_model.PublishSourceArtifact,
			VersionRetentionCount: pages_model.DefaultVersionRetentionCount,
		}
	} else if site.Deleted || opts.RequiredSource != "" && (!site.Enabled || site.SourceType != opts.RequiredSource) {
		return nil, false, ErrSourceChanged
	}
	repo, err := repo_model.GetRepositoryByID(ctx, repoID)
	if err != nil {
		if repo_model.IsErrRepoNotExist(err) {
			return nil, false, ErrSourceChanged
		}
		return nil, false, err
	}
	if repo.IsArchived {
		return nil, false, ErrSourceChanged
	}
	return site, has, nil
}

// Limit the temporary file while the source is producing it, including gzip output.
type archiveWriter struct {
	ctx       context.Context
	dst       io.Writer
	remaining int64
}

func (w *archiveWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > w.remaining {
		return 0, pages_content.ErrArchiveTooLarge
	}
	n, err := w.dst.Write(p)
	w.remaining -= int64(n)
	return n, err
}

// commitContent validates and records a TAR.GZ as the repository's current
// Pages version. Source-specific facts are rechecked while the repository
// publish lock is held.
func commitContent(ctx context.Context, repoID int64, opts contentCommitOptions) (*ContentCommitResult, error) {
	if repoID <= 0 || opts.WriteArchive == nil || opts.Origin == "" {
		return nil, errors.New("commitContent: invalid input")
	}
	candidate, cleanup, err := setting.AppDataTempDir("pages").CreateTempFileRandom("candidate-*.tar.gz")
	if err != nil {
		return nil, fmt.Errorf("commitContent: candidate: %w", err)
	}
	defer cleanup()
	limits := pages_content.ConfiguredLimits()
	output := &archiveWriter{ctx: ctx, dst: candidate, remaining: limits.MaxCompressedBytes}
	if err := opts.WriteArchive(output, limits); err != nil {
		return nil, fmt.Errorf("commitContent: prepare archive: %w", err)
	}
	size := limits.MaxCompressedBytes - output.remaining
	digest, err := pages_content.ValidateArchive(ctx, io.NewSectionReader(candidate, 0, size), limits)
	if err != nil {
		return nil, fmt.Errorf("commitContent: validate: %w", err)
	}

	release, err := lockSiteState(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("commitContent: lock site: %w", err)
	}
	defer release()
	site, _, err := loadPublishableSite(ctx, repoID, opts)
	if err != nil {
		return nil, fmt.Errorf("commitContent: target: %w", err)
	}
	if opts.ValidateSource != nil {
		if err := opts.ValidateSource(ctx, site); err != nil {
			return nil, fmt.Errorf("commitContent: source check: %w", err)
		}
	}
	store := pages_content.NewContentStore()
	if err := store.Save(repoID, digest, io.NewSectionReader(candidate, 0, size), size); err != nil {
		return nil, fmt.Errorf("commitContent: storage save: %w", err)
	}
	var version *pages_model.Version
	err = withStateChange(ctx, func(ctx context.Context, updated int64) error {
		current, hasSite, err := loadPublishableSite(ctx, repoID, opts)
		if err != nil {
			return err
		}
		var hasVersion bool
		version, hasVersion, err = pages_model.GetVersionByRepoIDAndDigest(ctx, repoID, digest)
		if err != nil {
			return err
		}
		if !hasVersion {
			version = &pages_model.Version{
				RepoID: repoID, TarGzSHA256: digest,
				OriginType: opts.Origin, OriginActionRunID: opts.ActionRunID,
			}
			if err := pages_model.InsertVersion(ctx, version); err != nil {
				return err
			}
		}
		site = current
		if site.CurrentVersionID == version.ID {
			return nil
		}
		site.CurrentVersionID = version.ID
		site.PagesUpdatedUnixNano = updated
		if hasSite {
			return pages_model.UpdateSite(ctx, site)
		}
		return pages_model.InsertSite(ctx, site)
	})
	if err != nil {
		// A failed transaction may have been reusing a retained version.
		_, has, cleanupErr := pages_model.GetVersionByRepoIDAndDigest(ctx, repoID, digest)
		if cleanupErr == nil && !has {
			cleanupErr = store.Delete(repoID, digest)
		}
		if cleanupErr != nil {
			log.Warn("Unable to clean unpublished Pages object for repo %d: %v", repoID, cleanupErr)
		}
		return nil, fmt.Errorf("commitContent: record version: %w", err)
	}
	return &ContentCommitResult{Version: version, PagesUpdatedUnixNano: site.PagesUpdatedUnixNano}, nil
}

// CommitUploadContent accepts a direct upload as the current retained version.
// The first upload initializes a closed artifact-backed site. Existing sites
// retain their automatic publish source and its progress cursor.
func CommitUploadContent(ctx context.Context, repoID int64, input io.Reader) (*ContentCommitResult, error) {
	if input == nil {
		return nil, errors.New("CommitUploadContent: missing archive")
	}
	return commitContent(ctx, repoID, contentCommitOptions{
		Origin: pages_model.VersionOriginUpload,
		WriteArchive: func(dst io.Writer, _ pages_content.Limits) error {
			_, err := io.Copy(dst, input)
			return err
		},
	})
}
