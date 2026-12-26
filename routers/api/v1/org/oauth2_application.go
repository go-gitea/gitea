// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"gitea.dev/routers/api/v1/shared"
	"gitea.dev/services/context"
)

// ListOAuth2Applications lists an organization's OAuth2 applications
func ListOAuth2Applications(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/applications/oauth2 organization orgListOAuth2Applications
	// ---
	// summary: List an organization's OAuth2 applications
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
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

	shared.ListOAuth2Applications(ctx, ctx.Org.Organization.AsUser())
}

// CreateOAuth2Application creates an organization's OAuth2 application
func CreateOAuth2Application(ctx *context.APIContext) {
	// swagger:operation POST /orgs/{org}/applications/oauth2 organization orgCreateOAuth2Application
	// ---
	// summary: Create an organization's OAuth2 application
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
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

	shared.CreateOAuth2Application(ctx, ctx.Org.Organization.AsUser())
}

// GetOAuth2Application gets an organization's OAuth2 application
func GetOAuth2Application(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/applications/oauth2/{id} organization orgGetOAuth2Application
	// ---
	// summary: Get an organization's OAuth2 application
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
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

	shared.GetOAuth2Application(ctx, ctx.Org.Organization.AsUser())
}

// UpdateOAuth2Application updates an organization's OAuth2 application
func UpdateOAuth2Application(ctx *context.APIContext) {
	// swagger:operation PATCH /orgs/{org}/applications/oauth2/{id} organization orgUpdateOAuth2Application
	// ---
	// summary: Update an organization's OAuth2 application, this includes regenerating the client secret
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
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

	shared.UpdateOAuth2Application(ctx, ctx.Org.Organization.AsUser())
}

// DeleteOAuth2Application deletes an organization's OAuth2 application
func DeleteOAuth2Application(ctx *context.APIContext) {
	// swagger:operation DELETE /orgs/{org}/applications/oauth2/{id} organization orgDeleteOAuth2Application
	// ---
	// summary: Delete an organization's OAuth2 application
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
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

	shared.DeleteOAuth2Application(ctx, ctx.Org.Organization.AsUser())
}
