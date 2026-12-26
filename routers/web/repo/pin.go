// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	repo_model "gitea.dev/models/repo"
	"gitea.dev/services/context"
)

// ActionPin pins or unpins the repository on the profile of the doer, or of the organization owning it
func ActionPin(ctx *context.Context) {
	profileOwner := ctx.Doer
	if ctx.FormBool("org") {
		if !ctx.Repo.Owner.IsOrganization() || !ctx.Repo.Permission.IsOwner() {
			ctx.JSONErrorNotFound()
			return
		}
		profileOwner = ctx.Repo.Owner
	}

	var err error
	if ctx.PathParam("action") == "pin" {
		err = repo_model.PinRepo(ctx, profileOwner, ctx.Repo.Repository.ID)
	} else {
		err = repo_model.UnpinRepo(ctx, profileOwner.ID, ctx.Repo.Repository.ID)
	}
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	ctx.JSONOK()
}
