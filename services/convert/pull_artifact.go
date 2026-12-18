// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"context"

	pull_model "gitea.dev/models/pull"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
)

// PullArtifactConverter caches the users shared by the artifacts and versions it converts
type PullArtifactConverter struct {
	doer  *user_model.User
	users map[int64]*api.User
}

func NewPullArtifactConverter(doer *user_model.User) *PullArtifactConverter {
	return &PullArtifactConverter{doer: doer, users: map[int64]*api.User{}}
}

func (c *PullArtifactConverter) user(ctx context.Context, id int64) (*api.User, error) {
	if u, ok := c.users[id]; ok {
		return u, nil
	}
	_, u, err := user_model.GetPossibleUserByID(ctx, id)
	if err != nil {
		return nil, err
	}
	c.users[id] = ToUser(ctx, u, c.doer)
	return c.users[id], nil
}

func commitOIDOrNull(oid string) *string {
	if oid == "" {
		return nil
	}
	return &oid
}

// Artifact converts the artifact as shown with the given version
func (c *PullArtifactConverter) Artifact(ctx context.Context, art *pull_model.Artifact, ver *pull_model.ArtifactVersion) (*api.PullArtifact, error) {
	creator, err := c.user(ctx, art.CreatorID)
	if err != nil {
		return nil, err
	}
	updater, err := c.user(ctx, ver.ActorID) // the shown version can be older than the newest one
	if err != nil {
		return nil, err
	}
	return &api.PullArtifact{
		ID:             art.ID,
		Number:         art.Number,
		Name:           art.Name,
		Type:           api.PullArtifactType(art.Type),
		Body:           ver.Body,
		Creator:        creator,
		UpdatedByActor: updater,
		CommitOID:      commitOIDOrNull(ver.CommitOID),
		Created:        art.CreatedUnix.AsTime(),
		Updated:        ver.CreatedUnix.AsTime(),
	}, nil
}

func (c *PullArtifactConverter) Version(ctx context.Context, art *pull_model.Artifact, ver *pull_model.ArtifactVersion) (*api.PullArtifactVersion, error) {
	actor, err := c.user(ctx, ver.ActorID)
	if err != nil {
		return nil, err
	}
	return &api.PullArtifactVersion{
		Version:   ver.Version,
		Name:      art.Name,
		Body:      ver.Body,
		CommitOID: commitOIDOrNull(ver.CommitOID),
		Actor:     actor,
		Created:   ver.CreatedUnix.AsTime(),
	}, nil
}
