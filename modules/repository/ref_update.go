// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"errors"

	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
)

// RefUpdate is a ref changed from OldCommitID to NewCommitID
type RefUpdate struct {
	RefName     git.RefName
	OldCommitID string
	NewCommitID string
}

// UpdateRefOptions describes refs updated by Gitea itself, for example when merging a pull request
type UpdateRefOptions struct {
	Repo          *repo_model.Repository
	Doer          *user_model.User
	PullRequestID int64
	Env           []string // for the custom git hooks, see FullPushingEnvironment
	Updates       []RefUpdate
}

var refUpdater func(ctx context.Context, opts *UpdateRefOptions) error

// RegisterRefUpdater sets the implementation of UpdateRefWithHooks, it lives in a service that depends on this package
func RegisterRefUpdater(fn func(ctx context.Context, opts *UpdateRefOptions) error) {
	refUpdater = fn
}

// UpdateRefWithHooks updates the refs with the same checks and processing as a push
func UpdateRefWithHooks(ctx context.Context, opts *UpdateRefOptions) error {
	if refUpdater == nil {
		return errors.New("no ref updater is registered")
	}
	return refUpdater(ctx, opts)
}
