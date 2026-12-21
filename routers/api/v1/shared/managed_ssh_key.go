// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package shared

import (
	"net/http"

	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	"gitea.dev/services/context"
	repo_service "gitea.dev/services/repository"
)

func GetManagedSSHKey(ctx *context.APIContext) {
	// swagger:operation GET /user/managed-ssh-key user userGetManagedSSHKey
	// ---
	// summary: Get the managed SSH key that authenticates the user's SSH migrations and mirrors
	// produces:
	// - application/json
	// responses:
	//   "200":
	//     "$ref": "#/responses/ManagedSSHKey"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation GET /orgs/{org}/managed-ssh-key organization orgGetManagedSSHKey
	// ---
	// summary: Get the managed SSH key that authenticates the organization's SSH migrations and mirrors
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/ManagedSSHKey"
	//   default:
	//     "$ref": "#/responses/error"

	keypair, err := user_model.GetSSHKeypairByOwner(ctx, ctx.ContextUser.ID)
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	ctx.JSON(http.StatusOK, &api.ManagedSSHKey{PublicKey: keypair.PublicKey, Fingerprint: keypair.Fingerprint})
}

func RegenerateManagedSSHKey(ctx *context.APIContext) {
	// swagger:operation POST /user/managed-ssh-key/regenerate user userRegenerateManagedSSHKey
	// ---
	// summary: Generate a new managed SSH key for the user, replacing the current one
	// produces:
	// - application/json
	// responses:
	//   "200":
	//     "$ref": "#/responses/ManagedSSHKey"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation POST /orgs/{org}/managed-ssh-key/regenerate organization orgRegenerateManagedSSHKey
	// ---
	// summary: Generate a new managed SSH key for the organization, replacing the current one
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/ManagedSSHKey"
	//   default:
	//     "$ref": "#/responses/error"

	keypair, err := repo_service.RegenerateManagedSSHKey(ctx, ctx.ContextUser)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.JSON(http.StatusOK, &api.ManagedSSHKey{PublicKey: keypair.PublicKey, Fingerprint: keypair.Fingerprint})
}
