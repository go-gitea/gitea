// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migration

import (
	"context"
	"time"
)

var _ Downloader = &RetryDownloader{}

// RetryDownloader retry the downloads
type RetryDownloader struct {
	Downloader
	RetryTimes int // the total execute times
	RetryDelay int // time to delay seconds
}

// NewRetryDownloader creates a retry downloader
func NewRetryDownloader(downloader Downloader, retryTimes, retryDelay int) *RetryDownloader {
	return &RetryDownloader{
		Downloader: downloader,
		RetryTimes: retryTimes,
		RetryDelay: retryDelay,
	}
}

func (d *RetryDownloader) retry(ctx context.Context, work func(context.Context) error) error {
	var (
		times = d.RetryTimes
		err   error
	)
	for ; times > 0; times-- {
		if err = work(ctx); err == nil {
			return nil
		}
		if IsErrNotSupported(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second * time.Duration(d.RetryDelay)):
		}
	}
	return err
}

func retry1[T any](ctx context.Context, d *RetryDownloader, fn func(context.Context) (T, error)) (T, error) {
	var res T
	err := d.retry(ctx, func(ctx context.Context) error {
		var err error
		res, err = fn(ctx)
		return err
	})
	return res, err
}

func retry2[T, U any](ctx context.Context, d *RetryDownloader, fn func(context.Context) (T, U, error)) (T, U, error) {
	var res1 T
	var res2 U
	err := d.retry(ctx, func(ctx context.Context) error {
		var err error
		res1, res2, err = fn(ctx)
		return err
	})
	return res1, res2, err
}

// GetRepoInfo returns a repository information with retry
func (d *RetryDownloader) GetRepoInfo(ctx context.Context) (*Repository, error) {
	return retry1(ctx, d, d.Downloader.GetRepoInfo)
}

// GetTopics returns a repository's topics with retry
func (d *RetryDownloader) GetTopics(ctx context.Context) ([]string, error) {
	return retry1(ctx, d, d.Downloader.GetTopics)
}

// GetMilestones returns a repository's milestones with retry
func (d *RetryDownloader) GetMilestones(ctx context.Context) ([]*Milestone, error) {
	return retry1(ctx, d, d.Downloader.GetMilestones)
}

// GetReleases returns a repository's releases with retry
func (d *RetryDownloader) GetReleases(ctx context.Context) ([]*Release, error) {
	return retry1(ctx, d, d.Downloader.GetReleases)
}

// GetLabels returns a repository's labels with retry
func (d *RetryDownloader) GetLabels(ctx context.Context) ([]*Label, error) {
	return retry1(ctx, d, d.Downloader.GetLabels)
}

// GetIssues returns a repository's issues with retry
func (d *RetryDownloader) GetIssues(ctx context.Context, page, perPage int) ([]*Issue, bool, error) {
	return retry2(ctx, d, func(ctx context.Context) ([]*Issue, bool, error) {
		return d.Downloader.GetIssues(ctx, page, perPage)
	})
}

// GetComments returns a repository's comments with retry
func (d *RetryDownloader) GetComments(ctx context.Context, commentable Commentable) ([]*Comment, bool, error) {
	return retry2(ctx, d, func(ctx context.Context) ([]*Comment, bool, error) {
		return d.Downloader.GetComments(ctx, commentable)
	})
}

func (d *RetryDownloader) GetAllComments(ctx context.Context, page, perPage int) ([]*Comment, bool, error) {
	return retry2(ctx, d, func(ctx context.Context) ([]*Comment, bool, error) {
		return d.Downloader.GetAllComments(ctx, page, perPage)
	})
}

// GetPullRequests returns a repository's pull requests with retry
func (d *RetryDownloader) GetPullRequests(ctx context.Context, page, perPage int) ([]*PullRequest, bool, error) {
	return retry2(ctx, d, func(ctx context.Context) ([]*PullRequest, bool, error) {
		return d.Downloader.GetPullRequests(ctx, page, perPage)
	})
}

// GetReviews returns pull requests reviews
func (d *RetryDownloader) GetReviews(ctx context.Context, reviewable Reviewable) ([]*Review, error) {
	return retry1(ctx, d, func(ctx context.Context) ([]*Review, error) {
		return d.Downloader.GetReviews(ctx, reviewable)
	})
}
