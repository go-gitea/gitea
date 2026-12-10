// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package context

import (
	"net/http"

	"gitea.dev/models/organization"
	packages_model "gitea.dev/models/packages"
	"gitea.dev/models/perm"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
)

// Package contains owner, access mode and optional the package descriptor
type Package struct {
	Owner      *user_model.User
	AccessMode perm.AccessMode
	Descriptor *packages_model.PackageDescriptor

	accessByVisibility bool
}

type packageAssignmentCtx struct {
	*Base
	Doer        *user_model.User
	ContextUser *user_model.User
}

// PackageAssignment returns a middleware to handle Context.Package assignment
func PackageAssignment() func(ctx *Context) {
	return func(ctx *Context) {
		paCtx := &packageAssignmentCtx{Base: ctx.Base, Doer: ctx.Doer, ContextUser: ctx.ContextUser}
		ctx.Package = packageAssignment(paCtx, ctx.ServerErrorAuto)
	}
}

// PackageAssignmentAPI returns a middleware to handle Context.Package assignment
func PackageAssignmentAPI() func(ctx *APIContext) {
	return func(ctx *APIContext) {
		paCtx := &packageAssignmentCtx{Base: ctx.Base, Doer: ctx.Doer, ContextUser: ctx.ContextUser}
		ctx.Package = packageAssignment(paCtx, ctx.APIErrorAuto)
	}
}

func packageAssignment(ctx *packageAssignmentCtx, errCb func(error)) *Package {
	pkgOwner := ctx.ContextUser
	accessMode, accessByVisibility, err := determineAccessMode(ctx.Base, pkgOwner, ctx.Doer)
	if err != nil {
		errCb(err)
		return nil
	}

	pkg := &Package{
		Owner:              pkgOwner,
		AccessMode:         accessMode,
		accessByVisibility: accessByVisibility,
	}
	packageType := ctx.PathParam("type")
	name := ctx.PathParam("name")
	if packageType == "" || name == "" || accessMode < perm.AccessModeRead { // without read access a lookup would reveal whether the package exists
		return pkg
	}

	version := ctx.PathParam("version")
	if version != "" {
		pv, err := packages_model.GetVersionByNameAndVersion(ctx, pkg.Owner.ID, packages_model.Type(packageType), name, version)
		if err != nil {
			errCb(err)
			return pkg
		}

		pkg.Descriptor, err = packages_model.GetPackageDescriptor(ctx, pv)
		if err != nil {
			errCb(err)
			return pkg
		}
	} else {
		p, err := packages_model.GetPackageByName(ctx, pkg.Owner.ID, packages_model.Type(packageType), name)
		if err != nil {
			errCb(err)
			return pkg
		}

		pkg.Descriptor = &packages_model.PackageDescriptor{
			Package: p,
			Owner:   pkg.Owner,
		}
	}
	if pkg.Descriptor.Package.Type == packages_model.TypeTerraformState { // the generic package routes serve state files too
		pkg.RestrictTerraformState()
	}

	return pkg
}

// RestrictTerraformState revokes access granted by owner visibility or to a public-only token, because state can contain credentials
func (p *Package) RestrictTerraformState() {
	if p.accessByVisibility {
		p.AccessMode = perm.AccessModeNone
	}
}

func determineAccessMode(ctx *Base, pkgOwner, doer *user_model.User) (accessMode perm.AccessMode, accessByVisibility bool, err error) {
	if pkgOwner.ID <= 0 || !user_model.DoerTokenAllowsOwner(doer, pkgOwner) { // fake users own no packages, userAssignment resolves the Actions user to a job token's doer
		return perm.AccessModeNone, false, nil
	}
	if user_model.DoerIsSiteAdminFullAccess(doer) {
		return perm.AccessModeOwner, false, nil
	}

	signedIn := doer != nil && !doer.IsGhost()
	if setting.Service.RequireSignInViewStrict && !signedIn {
		return perm.AccessModeNone, false, nil
	}

	if signedIn && (!doer.IsActive || doer.ProhibitLogin) {
		return perm.AccessModeNone, false, nil
	}

	// TODO: ActionUser permission check
	if !pkgOwner.IsOrganization() {
		if signedIn && doer.ID == pkgOwner.ID {
			return perm.AccessModeOwner, user_model.IsPublicOnlyDoer(doer), nil
		}
		if pkgOwner.Visibility.IsPublic() || (signedIn && pkgOwner.Visibility.IsLimited() && !doer.IsRestricted) {
			return perm.AccessModeRead, true, nil
		}
		return perm.AccessModeNone, user_model.IsPublicOnlyDoer(doer), nil
	}

	if signedIn {
		accessMode, err = organization.OrgFromUser(pkgOwner).GetOrgUserMaxAuthorizeLevel(ctx, doer.ID)
		if err != nil {
			return accessMode, false, err
		}
		if accessMode < perm.AccessModeWrite {
			teams, err := organization.GetUserOrgTeams(ctx, pkgOwner.ID, doer.ID)
			if err != nil {
				return accessMode, false, err
			}
			for _, team := range teams {
				accessMode = max(accessMode, team.UnitAccessMode(ctx, unit.TypePackages))
			}
		}
	}
	if accessMode == perm.AccessModeNone && organization.HasOrgOrUserVisible(ctx, pkgOwner, doer) {
		return perm.AccessModeRead, true, nil
	}

	return accessMode, user_model.IsPublicOnlyDoer(doer), nil // public-only tokens only reach public owners
}

// PackageContexter initializes a package context for a request.
func PackageContexter() func(next http.Handler) http.Handler {
	renderer := templates.PageRenderer()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
			base := NewBaseContext(resp, req)
			// FIXME: web Context is still needed when rendering 500 page in a package handler
			// It should be refactored to use new error handling mechanisms
			ctx := NewWebContext(base, renderer, nil)
			next.ServeHTTP(ctx.Resp, ctx.Req)
		})
	}
}
