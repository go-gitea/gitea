// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package admin

import (
	"gitea.dev/routers/api/v1/shared"
	"gitea.dev/services/context"
)

// ListOAuth2Applications lists the system-wide OAuth2 applications
func ListOAuth2Applications(ctx *context.APIContext) {
	// swagger:operation GET /admin/applications/oauth2 admin adminListOAuth2Applications
	// ---
	// summary: List the system-wide OAuth2 applications
	// produces:
	// - application/json
	// parameters:
	// - name: page
	//   in: query
	//   description: page number of results to return (1-based)
	//   type: integer
	// - name: limit
	//   in: query
	//   description: page size of results
	//   type: integer
	// responses:
	//   "200":
	//     "$ref": "#/responses/OAuth2ApplicationList"
	//   default:
	//     "$ref": "#/responses/error"

	shared.ListOAuth2Applications(ctx, nil)
}

// CreateOAuth2Application creates a system-wide OAuth2 application
func CreateOAuth2Application(ctx *context.APIContext) {
	// swagger:operation POST /admin/applications/oauth2 admin adminCreateOAuth2Application
	// ---
	// summary: Create a system-wide OAuth2 application
	// produces:
	// - application/json
	// parameters:
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/CreateOAuth2ApplicationOptions"
	// responses:
	//   "201":
	//     "$ref": "#/responses/OAuth2Application"
	//   default:
	//     "$ref": "#/responses/error"

	shared.CreateOAuth2Application(ctx, nil)
}

// GetOAuth2Application gets a system-wide OAuth2 application
func GetOAuth2Application(ctx *context.APIContext) {
	// swagger:operation GET /admin/applications/oauth2/{id} admin adminGetOAuth2Application
	// ---
	// summary: Get a system-wide OAuth2 application
	// produces:
	// - application/json
	// parameters:
	// - name: id
	//   in: path
	//   description: id of the application
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/OAuth2Application"
	//   default:
	//     "$ref": "#/responses/error"

	shared.GetOAuth2Application(ctx, nil)
}

// UpdateOAuth2Application updates a system-wide OAuth2 application
func UpdateOAuth2Application(ctx *context.APIContext) {
	// swagger:operation PATCH /admin/applications/oauth2/{id} admin adminUpdateOAuth2Application
	// ---
	// summary: Update a system-wide OAuth2 application, this includes regenerating the client secret
	// produces:
	// - application/json
	// parameters:
	// - name: id
	//   in: path
	//   description: id of the application
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/CreateOAuth2ApplicationOptions"
	// responses:
	//   "200":
	//     "$ref": "#/responses/OAuth2Application"
	//   default:
	//     "$ref": "#/responses/error"

	shared.UpdateOAuth2Application(ctx, nil)
}

// DeleteOAuth2Application deletes a system-wide OAuth2 application
func DeleteOAuth2Application(ctx *context.APIContext) {
	// swagger:operation DELETE /admin/applications/oauth2/{id} admin adminDeleteOAuth2Application
	// ---
	// summary: Delete a system-wide OAuth2 application
	// produces:
	// - application/json
	// parameters:
	// - name: id
	//   in: path
	//   description: id of the application
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	shared.DeleteOAuth2Application(ctx, nil)
}
