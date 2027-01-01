// Copyright 2026 The Gitea Authors.
// SPDX-License-Identifier: MIT

package admin

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	badge_model "gitea.dev/models/badge"
	"gitea.dev/models/db"
	org_model "gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
)

const (
	tplBadges     templates.TplName = "admin/badge/list"
	tplBadgeNew   templates.TplName = "admin/badge/new"
	tplBadgeView  templates.TplName = "admin/badge/view"
	tplBadgeEdit  templates.TplName = "admin/badge/edit"
	tplBadgeUsers templates.TplName = "admin/badge/users"
	tplBadgeRepos templates.TplName = "admin/badge/repos"
	tplBadgeOrgs  templates.TplName = "admin/badge/orgs"
)

// BadgeSearchDefaultAdminSort is the default sort type for admin view
const BadgeSearchDefaultAdminSort = "oldest"

// Badges show all the badges
func Badges(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("admin.badges")
	ctx.Data["PageIsAdminBadges"] = true

	RenderBadgeSearch(ctx, &badge_model.SearchBadgeOptions{
		ListOptions: db.ListOptions{
			Page:     max(ctx.FormInt("page"), 1),
			PageSize: setting.UI.Admin.UserPagingNum,
		},
	}, tplBadges)
}

// NewBadge render adding a new badge
func NewBadge(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("admin.badges.new_badge")
	ctx.Data["PageIsAdminBadges"] = true

	ctx.HTML(http.StatusOK, tplBadgeNew)
}

// NewBadgePost response for adding a new badge
func NewBadgePost(ctx *context.Context) {
	form := web.GetForm[*forms.AdminCreateBadgeForm](ctx)

	if ctx.HasError() {
		ctx.JSONError(ctx.GetErrMsg())
		return
	}

	b := &badge_model.Badge{
		Slug:        form.Slug,
		Description: form.Description,
		ImageURL:    form.ImageURL,
	}

	if err := badge_model.CreateBadge(ctx, b); err != nil {
		if errors.Is(err, util.ErrAlreadyExist) {
			ctx.JSONError(ctx.Tr("admin.badges.slug_been_taken"))
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}

	log.Trace("Badge created by admin (%s): %s", ctx.Doer.Name, b.Slug)

	ctx.Flash.Success(ctx.Tr("admin.badges.new_success", b.Slug))
	ctx.JSONRedirect(setting.AppSubURL + "/-/admin/badges/slug/" + url.PathEscape(b.Slug))
}

func prepareBadgeInfo(ctx *context.Context) *badge_model.Badge {
	b, err := badge_model.GetBadge(ctx, ctx.PathParam("badge_slug"))
	if err != nil {
		if errors.Is(err, util.ErrNotExist) {
			ctx.Redirect(setting.AppSubURL + "/-/admin/badges")
		} else {
			ctx.ServerErrorAuto(err)
		}
		return nil
	}
	ctx.Data["Badge"] = b
	return b
}

func ViewBadge(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("admin.badges.details")
	ctx.Data["PageIsAdminBadges"] = true

	badge := prepareBadgeInfo(ctx)
	if ctx.Written() {
		return
	}

	users, count, err := user_model.GetBadgeUsers(ctx, &user_model.GetBadgeUsersOptions{
		ListOptions: db.ListOptions{Page: 1, PageSize: setting.UI.Admin.UserPagingNum},
		BadgeSlug:   badge.Slug,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Users"] = users
	ctx.Data["UsersTotal"] = int(count)

	repoCount, err := repo_model.CountBadgeRepos(ctx, badge.Slug)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["ReposTotal"] = int(repoCount)

	orgCount, err := org_model.CountBadgeOrgs(ctx, badge.Slug)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["OrgsTotal"] = int(orgCount)

	ctx.HTML(http.StatusOK, tplBadgeView)
}

// EditBadge show editing badge page
func EditBadge(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("admin.badges.edit_badge")
	ctx.Data["PageIsAdminBadges"] = true
	prepareBadgeInfo(ctx)
	if ctx.Written() {
		return
	}

	ctx.HTML(http.StatusOK, tplBadgeEdit)
}

// EditBadgePost response for editing badge
func EditBadgePost(ctx *context.Context) {
	b := prepareBadgeInfo(ctx)
	if ctx.Written() {
		return
	}

	form := web.GetForm[*forms.AdminEditBadgeForm](ctx)
	if ctx.HasError() {
		ctx.JSONError(ctx.GetErrMsg())
		return
	}

	b.ImageURL = form.ImageURL
	b.Description = form.Description

	if err := badge_model.UpdateBadge(ctx, b); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	log.Trace("Badge updated by admin (%s): %s", ctx.Doer.Name, b.Slug)

	ctx.Flash.Success(ctx.Tr("admin.badges.update_success"))
	ctx.JSONRedirect(setting.AppSubURL + "/-/admin/badges/slug/" + url.PathEscape(ctx.PathParam("badge_slug")))
}

// DeleteBadge response for deleting a badge
func DeleteBadge(ctx *context.Context) {
	b, err := badge_model.GetBadge(ctx, ctx.PathParam("badge_slug"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if err = badge_model.DeleteBadge(ctx, b); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	log.Trace("Badge deleted by admin (%s): %s", ctx.Doer.Name, b.Slug)

	ctx.Flash.Success(ctx.Tr("admin.badges.deletion_success"))
	ctx.Redirect(setting.AppSubURL + "/-/admin/badges")
}

func BadgeUsers(ctx *context.Context) {
	page := max(ctx.FormInt("page"), 1)
	badgeSlug := ctx.PathParam("badge_slug")
	users, count, err := user_model.GetBadgeUsers(ctx, &user_model.GetBadgeUsersOptions{
		ListOptions: db.ListOptions{Page: page, PageSize: setting.UI.Admin.UserPagingNum},
		BadgeSlug:   badgeSlug,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	renderBadgeAssigneesPage(ctx, "admin.badges.users_with_badge", tplBadgeUsers, "Users", count, users)
}

// BadgeUsersPost response for actions for user badges
func BadgeUsersPost(ctx *context.Context) {
	name := strings.ToLower(ctx.FormString("user"))

	u, err := user_model.GetUserByName(ctx, name)
	if err != nil {
		if user_model.IsErrUserNotExist(err) {
			ctx.Flash.Error(ctx.Tr("form.user_not_exist"))
			ctx.Redirect(setting.AppSubURL + ctx.Req.URL.EscapedPath())
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}

	if redirectIfAddBadgeFailed(ctx, user_model.AddUserBadge(ctx, u, &badge_model.Badge{Slug: ctx.PathParam("badge_slug")}), "admin.badges.user_already_has") {
		return
	}

	ctx.Flash.Success(ctx.Tr("admin.badges.user_add_success"))
	ctx.Redirect(setting.AppSubURL + ctx.Req.URL.EscapedPath())
}

// DeleteBadgeUser delete a badge from a user
func DeleteBadgeUser(ctx *context.Context) {
	badgeUsersURL := setting.AppSubURL + "/-/admin/badges/slug/" + url.PathEscape(ctx.PathParam("badge_slug")) + "/users"

	user, err := user_model.GetUserByID(ctx, ctx.FormInt64("id"))
	if err != nil {
		if user_model.IsErrUserNotExist(err) {
			ctx.Flash.Error(ctx.Tr("form.user_not_exist"))
			ctx.JSONRedirect(badgeUsersURL)
			return
		} else {
			ctx.ServerErrorAuto(err)
			return
		}
	}
	if err := user_model.RemoveUserBadge(ctx, user, &badge_model.Badge{Slug: ctx.PathParam("badge_slug")}); err == nil {
		ctx.Flash.Success(ctx.Tr("admin.badges.user_remove_success"))
	} else {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.JSONRedirect(badgeUsersURL)
}

func BadgeRepos(ctx *context.Context) {
	page := max(ctx.FormInt("page"), 1)
	badgeSlug := ctx.PathParam("badge_slug")
	opts := &repo_model.GetBadgeReposOptions{
		ListOptions: db.ListOptions{
			Page:     page,
			PageSize: setting.UI.Admin.UserPagingNum,
		},
		BadgeSlug: badgeSlug,
	}
	repos, count, err := repo_model.GetBadgeRepos(ctx, opts)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if err := repo_model.RepositoryList(repos).LoadOwners(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	renderBadgeAssigneesPage(ctx, "admin.badges.repos_with_badge", tplBadgeRepos, "Repos", count, repos)
}

func BadgeReposPost(ctx *context.Context) {
	repoFullName := strings.ToLower(ctx.FormString("repo"))
	parts := strings.Split(repoFullName, "/")
	if len(parts) != 2 {
		ctx.Flash.Error(ctx.Tr("form.repo_not_exist"))
		ctx.Redirect(setting.AppSubURL + ctx.Req.URL.EscapedPath())
		return
	}
	ownerName := parts[0]
	repoName := parts[1]

	repo, err := repo_model.GetRepositoryByOwnerAndName(ctx, ownerName, repoName)
	if err != nil {
		if repo_model.IsErrRepoNotExist(err) {
			ctx.Flash.Error(ctx.Tr("form.repo_not_exist"))
			ctx.Redirect(setting.AppSubURL + ctx.Req.URL.EscapedPath())
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}

	if redirectIfAddBadgeFailed(ctx, repo_model.AddRepoBadge(ctx, repo, &badge_model.Badge{Slug: ctx.PathParam("badge_slug")}), "admin.badges.repo_already_has") {
		return
	}

	ctx.Flash.Success(ctx.Tr("admin.badges.repo_add_success"))
	ctx.Redirect(setting.AppSubURL + ctx.Req.URL.EscapedPath())
}

func DeleteBadgeRepo(ctx *context.Context) {
	badgeReposURL := setting.AppSubURL + "/-/admin/badges/slug/" + url.PathEscape(ctx.PathParam("badge_slug")) + "/repos"

	repo, err := repo_model.GetRepositoryByID(ctx, ctx.FormInt64("id"))
	if err != nil {
		if repo_model.IsErrRepoNotExist(err) {
			ctx.Flash.Error(ctx.Tr("form.repo_not_exist"))
			ctx.JSONRedirect(badgeReposURL)
			return
		} else {
			ctx.ServerErrorAuto(err)
			return
		}
	}
	if err := repo_model.RemoveRepoBadge(ctx, repo, &badge_model.Badge{Slug: ctx.PathParam("badge_slug")}); err == nil {
		ctx.Flash.Success(ctx.Tr("admin.badges.repo_remove_success"))
	} else {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.JSONRedirect(badgeReposURL)
}

func BadgeOrgs(ctx *context.Context) {
	page := max(ctx.FormInt("page"), 1)
	badgeSlug := ctx.PathParam("badge_slug")
	orgs, count, err := org_model.GetBadgeOrgs(ctx, &org_model.GetBadgeOrgsOptions{
		ListOptions: db.ListOptions{Page: page, PageSize: setting.UI.Admin.UserPagingNum},
		BadgeSlug:   badgeSlug,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	renderBadgeAssigneesPage(ctx, "admin.badges.orgs_with_badge", tplBadgeOrgs, "Orgs", count, orgs)
}

func BadgeOrgsPost(ctx *context.Context) {
	name := strings.ToLower(ctx.FormString("org"))

	org, err := org_model.GetOrgByName(ctx, name)
	if err != nil {
		if org_model.IsErrOrgNotExist(err) {
			ctx.Flash.Error(ctx.Tr("form.org_not_exist"))
			ctx.Redirect(setting.AppSubURL + ctx.Req.URL.EscapedPath())
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}

	if redirectIfAddBadgeFailed(ctx, org_model.AddOrgBadge(ctx, org, &badge_model.Badge{Slug: ctx.PathParam("badge_slug")}), "admin.badges.org_already_has") {
		return
	}

	ctx.Flash.Success(ctx.Tr("admin.badges.org_add_success"))
	ctx.Redirect(setting.AppSubURL + ctx.Req.URL.EscapedPath())
}

func DeleteBadgeOrg(ctx *context.Context) {
	badgeOrgsURL := setting.AppSubURL + "/-/admin/badges/slug/" + url.PathEscape(ctx.PathParam("badge_slug")) + "/orgs"

	org, err := org_model.GetOrgByID(ctx, ctx.FormInt64("id"))
	if err != nil {
		if org_model.IsErrOrgNotExist(err) {
			ctx.Flash.Error(ctx.Tr("form.org_not_exist"))
			ctx.JSONRedirect(badgeOrgsURL)
			return
		} else {
			ctx.ServerErrorAuto(err)
			return
		}
	}
	if err := org_model.RemoveOrgBadge(ctx, org, &badge_model.Badge{Slug: ctx.PathParam("badge_slug")}); err == nil {
		ctx.Flash.Success(ctx.Tr("admin.badges.org_remove_success"))
	} else {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.JSONRedirect(badgeOrgsURL)
}

func RenderBadgeSearch(ctx *context.Context, opts *badge_model.SearchBadgeOptions, tplName templates.TplName) {
	var (
		badgesList []*badge_model.Badge
		count      int64
		err        error
		orderBy    db.SearchOrderBy
	)

	sortOrder := ctx.FormString("sort")
	if sortOrder == "" {
		sortOrder = BadgeSearchDefaultAdminSort
	}
	ctx.Data["SortType"] = sortOrder

	switch sortOrder {
	case "newest":
		orderBy = "`badge`.id DESC"
	case "oldest":
		orderBy = "`badge`.id ASC"
	case "reversealphabetically":
		orderBy = "`badge`.slug DESC"
	case "alphabetically":
		orderBy = "`badge`.slug ASC"
	default:
		// In case the sort type is invalid, keep admin default sorting.
		ctx.Data["SortType"] = "oldest"
		orderBy = "`badge`.id ASC"
	}

	opts.Keyword = ctx.FormTrim("q")
	opts.OrderBy = orderBy
	if len(opts.Keyword) == 0 || isKeywordValid(opts.Keyword) {
		badgesList, count, err = badge_model.SearchBadges(ctx, opts)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	ctx.Data["Keyword"] = opts.Keyword
	ctx.Data["Total"] = count
	ctx.Data["Badges"] = badgesList

	pager := context.NewPagerBuilder(ctx).TotalCount(count).PerPageLimit(opts.PageSize).CurPage(opts.Page).Build()
	ctx.Data["Page"] = pager

	ctx.HTML(http.StatusOK, tplName)
}

func renderBadgeAssigneesPage(ctx *context.Context, titleKey string, tpl templates.TplName, dataKey string, count int64, assignees any) {
	ctx.Data["Title"] = ctx.Tr(titleKey, ctx.PathParam("badge_slug"))
	ctx.Data["PageIsAdminBadges"] = true
	ctx.Data[dataKey] = assignees
	ctx.Data["Total"] = count
	page := max(ctx.FormInt("page"), 1)
	ctx.Data["Page"] = context.NewPagerBuilder(ctx).TotalCount(count).PerPageLimit(setting.UI.Admin.UserPagingNum).CurPage(page).Build()
	ctx.HTML(http.StatusOK, tpl)
}

func redirectIfAddBadgeFailed(ctx *context.Context, err error, alreadyHasTr string) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, util.ErrNotExist) {
		ctx.Flash.Error(ctx.Tr("admin.badges.not_found"))
		ctx.Redirect(setting.AppSubURL + ctx.Req.URL.EscapedPath())
		return true
	}
	if errors.Is(err, util.ErrAlreadyExist) {
		ctx.Flash.Error(ctx.Tr(alreadyHasTr))
		ctx.Redirect(setting.AppSubURL + ctx.Req.URL.EscapedPath())
		return true
	}
	ctx.ServerErrorAuto(err)
	return true
}
