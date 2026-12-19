// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/log"
	pages_content "gitea.dev/modules/pages"
	"gitea.dev/modules/timeutil"
)

// UpdateDueBranchSources processes a bounded group of repository directory sources.
func UpdateDueBranchSources(ctx context.Context, limit int) error {
	if limit < 1 || limit > 500 {
		return errors.New("UpdateDueBranchSources: invalid batch size")
	}
	due := make([]*pages_model.Site, 0, limit)
	if err := db.GetEngine(ctx).
		Where("source_type = ? AND deleted = ? AND enabled = ? AND source_next_check_unix <= ?", pages_model.PublishSourceBranch, false, true, timeutil.TimeStampNow()).
		Asc("source_next_check_unix", "repo_id").Limit(limit).Find(&due); err != nil {
		return fmt.Errorf("UpdateDueBranchSources: query: %w", err)
	}
	for _, site := range due {
		if err := updateBranchSource(ctx, site); err != nil {
			log.Warn("Pages branch source for repo %d: %v", site.RepoID, err)
		}
	}
	return nil
}

func updateBranchSource(ctx context.Context, initial *pages_model.Site) error {
	repo, err := repo_model.GetRepositoryByID(ctx, initial.RepoID)
	if repo_model.IsErrRepoNotExist(err) {
		return setBranchCheckResult(ctx, initial, initial.SourceCommitID, pages_model.SourceErrorRepositoryMissing, 5*time.Minute)
	}
	if err != nil {
		return fmt.Errorf("updateBranchSource: repository: %w", err)
	}
	if repo.IsArchived {
		return setBranchCheckResult(ctx, initial, initial.SourceCommitID, "", time.Minute)
	}
	gitRepo, err := git.OpenRepository(ctx, repo)
	if err != nil {
		return setBranchCheckResult(ctx, initial, initial.SourceCommitID, pages_model.SourceErrorGitUnavailable, 5*time.Minute)
	}
	defer gitRepo.Close()
	commitID, err := gitRepo.GetBranchCommitID(ctx, initial.SourceBranch)
	if err != nil {
		return setBranchCheckResult(ctx, initial, initial.SourceCommitID, pages_model.SourceErrorBranchMissing, 5*time.Minute)
	}
	if commitID == initial.SourceCommitID {
		version, has, err := pages_model.GetCurrentVersion(ctx, initial)
		if err != nil {
			return fmt.Errorf("updateBranchSource: current version: %w", err)
		}
		if has {
			_, err = pages_content.NewContentStore().Stat(initial.RepoID, version.TarGzSHA256)
			if err == nil {
				return setBranchCheckResult(ctx, initial, commitID, "", time.Minute)
			}
		}
	}

	_, err = commitContent(ctx, initial.RepoID, contentCommitOptions{
		Origin:         pages_model.VersionOriginBranch,
		RequiredSource: pages_model.PublishSourceBranch,
		WriteArchive: func(dst io.Writer, limits pages_content.Limits) error {
			command := gitcmd.NewCommand("archive", "--format=tar").WithRepo(gitRepo).AddDynamicArguments(commitID)
			if initial.SourcePath != "" && initial.SourcePath != "." {
				command.AddDashesAndLiteralPaths(initial.SourcePath)
			}
			stdout, closeStdout := command.MakeStdoutPipe()
			defer closeStdout()
			command.WithPipelineFunc(func(ctx gitcmd.Context) error {
				if err := pages_content.WriteGitArchive(ctx, dst, stdout, initial.SourcePath, limits); err != nil {
					return ctx.CancelPipeline(err)
				}
				return nil
			})
			return command.RunWithStderr(ctx)
		},
		ValidateSource: func(ctx context.Context, site *pages_model.Site) error {
			if site.SourceBranch != initial.SourceBranch || site.SourcePath != initial.SourcePath {
				return ErrSourceChanged
			}
			current, err := gitRepo.GetBranchCommitID(ctx, site.SourceBranch)
			if err != nil || current != commitID {
				return ErrSourceChanged
			}
			return nil
		},
	})
	if err != nil {
		if errors.Is(err, ErrSourceChanged) {
			return err
		}
		code := pages_model.SourceErrorCommitFailed
		if pages_content.IsArchiveValidationError(err) {
			code = pages_model.SourceErrorArchiveInvalid
		} else if _, ok := errors.AsType[gitcmd.RunStdError](err); ok {
			code = pages_model.SourceErrorArchiveFailed
		}
		return errors.Join(err, setBranchCheckResult(ctx, initial, initial.SourceCommitID, code, 5*time.Minute))
	}
	return setBranchCheckResult(ctx, initial, commitID, "", time.Minute)
}

func setBranchCheckResult(ctx context.Context, initial *pages_model.Site, commitID string, errorCode pages_model.SourceErrorCode, retry time.Duration) error {
	release, err := lockSiteState(ctx, initial.RepoID)
	if err != nil {
		return fmt.Errorf("setBranchCheckResult: lock site: %w", err)
	}
	defer release()
	_, err = db.GetEngine(ctx).
		Where("repo_id = ? AND deleted = ? AND source_type = ? AND source_branch = ? AND source_path = ?", initial.RepoID, false, pages_model.PublishSourceBranch, initial.SourceBranch, initial.SourcePath).
		Cols("source_commit_id", "source_error_code", "source_next_check_unix").
		Update(&pages_model.Site{
			SourceCommitID:      commitID,
			SourceErrorCode:     errorCode,
			SourceNextCheckUnix: int64(timeutil.TimeStampNow().AddDuration(retry)),
		})
	if err != nil {
		return fmt.Errorf("setBranchCheckResult: %w", err)
	}
	return nil
}
