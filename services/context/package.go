// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package context

import (
	"cmp"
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
}

type packageAssignmentCtx struct {
	*Base
	Doer        *user_model.User
	ContextUser *user_model.User
}

// PackageAssignment returns a middleware to handle Context.Package assignment
func PackageAssignment() func(ctx *Context) {
	return PackageAssignmentForType("")
}

// PackageAssignmentForType supplies the authorization type for native registry routes.
func PackageAssignmentForType(packageType packages_model.Type) func(ctx *Context) {
	return func(ctx *Context) {
		paCtx := &packageAssignmentCtx{Base: ctx.Base, Doer: ctx.Doer, ContextUser: ctx.ContextUser}
		ctx.Package = packageAssignment(paCtx, packageType, func(err error) {
			if ctx.HandleRequestContextError() {
				return
			}
			ctx.ServerErrorAuto(err)
		})
	}
}

// PackageAssignmentAPI returns a middleware to handle Context.Package assignment
func PackageAssignmentAPI() func(ctx *APIContext) {
	return func(ctx *APIContext) {
		paCtx := &packageAssignmentCtx{Base: ctx.Base, Doer: ctx.Doer, ContextUser: ctx.ContextUser}
		ctx.Package = packageAssignment(paCtx, "", func(err error) {
			if ctx.HandleRequestContextError() {
				return
			}
			ctx.APIErrorAuto(err)
		})
	}
}

func packageAssignment(ctx *packageAssignmentCtx, packageType packages_model.Type, errCb func(error)) *Package {
	accessMode, visibilityOnly, err := determineAccessMode(ctx.Base, ctx.ContextUser, ctx.Doer)
	if err != nil {
		errCb(err)
		return nil
	}

	pkg := &Package{Owner: ctx.ContextUser}
	if accessMode < perm.AccessModeRead {
		return pkg
	}
	routeType := packages_model.Type(ctx.PathParam("type"))
	packageType = cmp.Or(packageType, routeType)
	var descriptor *packages_model.PackageDescriptor
	if name := ctx.PathParam("name"); routeType != "" && name != "" {
		descriptor, err = loadPackageDescriptor(ctx, routeType, name)
		if err != nil {
			errCb(err)
			return pkg
		}
		packageType = descriptor.Package.Type // the "all" route type matches any type
	}
	// terraform state can contain credentials, owner visibility or a public-only token must not grant access to it
	if packageType == packages_model.TypeTerraformState && (visibilityOnly || user_model.IsPublicOnlyDoer(ctx.Doer)) {
		return pkg
	}
	pkg.AccessMode, pkg.Descriptor = accessMode, descriptor
	return pkg
}

func loadPackageDescriptor(ctx *packageAssignmentCtx, packageType packages_model.Type, name string) (*packages_model.PackageDescriptor, error) {
	if version := ctx.PathParam("version"); version != "" {
		pv, err := packages_model.GetVersionByNameAndVersion(ctx, ctx.ContextUser.ID, packageType, name, version)
		if err != nil {
			return nil, err
		}
		return packages_model.GetPackageDescriptor(ctx, pv)
	}
	p, err := packages_model.GetPackageByName(ctx, ctx.ContextUser.ID, packageType, name)
	if err != nil {
		return nil, err
	}
	return &packages_model.PackageDescriptor{Package: p, Owner: ctx.ContextUser}, nil
}

func determineAccessMode(ctx *Base, pkgOwner, doer *user_model.User) (accessMode perm.AccessMode, visibilityOnly bool, err error) {
	if pkgOwner.ID <= 0 || !user_model.DoerTokenAllowsOwner(doer, pkgOwner) { // System users own no packages.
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
			return perm.AccessModeOwner, false, nil
		}
		if pkgOwner.Visibility.IsPublic() || (signedIn && pkgOwner.Visibility.IsLimited() && !doer.IsRestricted) {
			return perm.AccessModeRead, true, nil
		}
		return perm.AccessModeNone, false, nil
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
				teamAccessMode, _, err := team.UnitAccessModeWithError(ctx, unit.TypePackages)
				if err != nil {
					return accessMode, false, err
				}
				accessMode = max(accessMode, teamAccessMode)
			}
		}
	}
	if accessMode == perm.AccessModeNone && organization.HasOrgOrUserVisible(ctx, pkgOwner, doer) {
		return perm.AccessModeRead, true, nil
	}
	if ctx.Req != nil && ctx.Req.Context().Err() != nil {
		return accessMode, false, ctx.Req.Context().Err()
	}

	return accessMode, false, nil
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
