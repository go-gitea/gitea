// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	base "gitea.dev/modules/migration"
	"gitea.dev/modules/util"
)

// RepositoryRestorer implements a Downloader from the local directory
type RepositoryRestorer struct {
	base.NullDownloader
	readFile  func(name string) ([]byte, error)
	baseDir   string
	repoOwner string
	repoName  string
	decoder   *base.FileDecoder
}

// NewRepositoryRestorer creates a repository restorer which could restore repository from a dumped folder
func NewRepositoryRestorer(_ context.Context, baseDir, owner, repoName string, validation bool) (*RepositoryRestorer, error) {
	baseDir, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	return &RepositoryRestorer{
		baseDir:   baseDir,
		readFile:  readDumpDir(baseDir),
		repoOwner: owner,
		repoName:  repoName,
		decoder:   base.NewFileDecoder(validation),
	}, nil
}

func readDumpDir(dir string) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		return os.ReadFile(filepath.Join(dir, name))
	}
}

func (r *RepositoryRestorer) getRepoOptions() (map[string]string, error) {
	bs, err := r.readFile("repo.yml")
	if err != nil {
		return nil, err
	}
	var opts map[string]string
	if err := r.decoder.DecodeYAML(bs, &opts); err != nil {
		return nil, fmt.Errorf("repo.yml: %w", err)
	}
	return opts, nil
}

// GetRepoInfo returns a repository information
func (r *RepositoryRestorer) GetRepoInfo(_ context.Context) (*base.Repository, error) {
	opts, err := r.getRepoOptions()
	if err != nil {
		return nil, err
	}

	isPrivate, _ := strconv.ParseBool(opts["is_private"])

	return &base.Repository{
		Owner:         r.repoOwner,
		Name:          r.repoName,
		IsPrivate:     isPrivate,
		Description:   opts["description"],
		Website:       opts["website"],
		OriginalURL:   opts["original_url"],
		CloneURL:      filepath.Join(r.baseDir, "git"),
		DefaultBranch: opts["default_branch"],
	}, nil
}

// The dump omits files for empty or disabled units.
func loadOptionalDumpFile[T any](ctx context.Context, r *RepositoryRestorer, name string) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	bs, err := r.readFile(name)
	if os.IsNotExist(err) {
		return zero, nil
	} else if err != nil {
		return zero, err
	}
	var data T
	if err := r.decoder.DecodeYAML(bs, &data); err != nil {
		return zero, fmt.Errorf("%s: %w", name, err)
	}
	return data, nil
}

func (r *RepositoryRestorer) GetTopics(ctx context.Context) ([]string, error) {
	topics, err := loadOptionalDumpFile[base.Topics](ctx, r, "topic.yml")
	return topics.Topics, err
}

func (r *RepositoryRestorer) GetMilestones(ctx context.Context) ([]*base.Milestone, error) {
	return loadOptionalDumpFile[[]*base.Milestone](ctx, r, "milestone.yml")
}

func (r *RepositoryRestorer) GetReleases(ctx context.Context) ([]*base.Release, error) {
	releases, err := loadOptionalDumpFile[[]*base.Release](ctx, r, "release.yml")
	if err != nil {
		return nil, err
	}
	for _, rel := range releases {
		for _, asset := range rel.Assets {
			if asset.DownloadURL != nil {
				*asset.DownloadURL = util.FilePathToURL(util.FilePathJoinAbs(r.baseDir, *asset.DownloadURL)).String()
			}
		}
	}
	return releases, nil
}

func (r *RepositoryRestorer) GetLabels(ctx context.Context) ([]*base.Label, error) {
	return loadOptionalDumpFile[[]*base.Label](ctx, r, "label.yml")
}

func (r *RepositoryRestorer) GetIssues(ctx context.Context, _, _ int) ([]*base.Issue, bool, error) {
	issues, err := loadOptionalDumpFile[[]*base.Issue](ctx, r, "issue.yml")
	return issues, err == nil, err
}

// GetComments uses the local number because RepositoryDumper groups comments and reviews by IssueIndex.
func (r *RepositoryRestorer) GetComments(ctx context.Context, item base.Commentable) ([]*base.Comment, bool, error) {
	comments, err := loadOptionalDumpFile[[]*base.Comment](ctx, r, fmt.Sprintf("comments/%d.yml", item.GetLocalIndex()))
	return comments, false, err
}

func (r *RepositoryRestorer) readPullRequests(ctx context.Context) ([]*base.PullRequest, error) {
	return loadOptionalDumpFile[[]*base.PullRequest](ctx, r, "pull_request.yml")
}

func (r *RepositoryRestorer) GetPullRequests(ctx context.Context, _, _ int) ([]*base.PullRequest, bool, error) {
	pulls, err := r.readPullRequests(ctx)
	if err != nil {
		return nil, false, err
	}
	baseURL := util.FilePathToURL(r.baseDir).String()
	for _, pr := range pulls {
		if pr.PatchURL != "" {
			pr.PatchURL = util.FilePathToURL(util.FilePathJoinAbs(r.baseDir, pr.PatchURL)).String()
		}
		CheckAndEnsureSafePR(pr, baseURL, r)
	}
	return pulls, true, nil
}

func (r *RepositoryRestorer) GetReviews(ctx context.Context, item base.Reviewable) ([]*base.Review, error) {
	return loadOptionalDumpFile[[]*base.Review](ctx, r, fmt.Sprintf("reviews/%d.yml", item.GetLocalIndex()))
}

func (r *RepositoryRestorer) validateComments(ctx context.Context, item base.Commentable) error {
	comments, _, err := r.GetComments(ctx, item)
	if err != nil {
		return err
	}
	number := item.GetLocalIndex()
	for i, comment := range comments {
		if comment.IssueIndex != number {
			return fmt.Errorf("comments/%d.yml: comment %d has issue_index %d, expected %d", number, i+1, comment.IssueIndex, number)
		}
	}
	return nil
}

func (r *RepositoryRestorer) validateReviews(ctx context.Context, pr *base.PullRequest) error {
	reviews, err := r.GetReviews(ctx, pr)
	if err != nil {
		return err
	}
	for i, review := range reviews {
		if review.IssueIndex != pr.Number {
			return fmt.Errorf("reviews/%d.yml: review %d has issue_index %d, expected %d", pr.Number, i+1, review.IssueIndex, pr.Number)
		}
	}
	return nil
}

// validateMetadata reads only the files the selected restore will consume.
func (r *RepositoryRestorer) validateMetadata(ctx context.Context, opts base.MigrateOptions) error {
	if _, err := r.GetTopics(ctx); err != nil {
		return err
	}
	if opts.Milestones {
		if _, err := r.GetMilestones(ctx); err != nil {
			return err
		}
	}
	if opts.Labels {
		if _, err := r.GetLabels(ctx); err != nil {
			return err
		}
	}
	if opts.Releases {
		if _, err := r.GetReleases(ctx); err != nil {
			return err
		}
	}
	if opts.Issues {
		issues, _, err := r.GetIssues(ctx, 1, 0)
		if err != nil {
			return err
		}
		if opts.Comments {
			for _, issue := range issues {
				if err := r.validateComments(ctx, issue); err != nil {
					return err
				}
			}
		}
	}
	if opts.PullRequests {
		pulls, err := r.readPullRequests(ctx)
		if err != nil {
			return err
		}
		if opts.Comments {
			for _, pr := range pulls {
				if err := r.validateComments(ctx, pr); err != nil {
					return err
				}
				if err := r.validateReviews(ctx, pr); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// prepareMetadata keeps a private copy of the selected YAML so the import reads exactly what was validated.
func (r *RepositoryRestorer) prepareMetadata(ctx context.Context, opts base.MigrateOptions, dir string) error {
	check := *r
	check.readFile = func(name string) ([]byte, error) {
		bs, err := r.readFile(name)
		if err != nil {
			return nil, err
		}
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, bs, 0o600); err != nil {
			return nil, fmt.Errorf("copy %s: %w", name, err)
		}
		return bs, nil
	}
	if _, err := check.getRepoOptions(); err != nil {
		return err
	}
	if err := check.validateMetadata(ctx, opts); err != nil {
		return err
	}
	r.readFile = readDumpDir(dir)
	r.decoder = base.NewFileDecoder(false)
	return nil
}
