// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/http"
	"strings"

	audit_model "gitea.dev/models/audit"
	git_model "gitea.dev/models/git"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/base"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/services/audit"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
)

const (
	tplTags templates.TplName = "repo/settings/tags"
)

// Tags render the page to protect tags
func ProtectedTags(ctx *context.Context) {
	if setTagsContext(ctx) != nil {
		return
	}

	ctx.HTML(http.StatusOK, tplTags)
}

// NewProtectedTagPost handles creation of a protect tag
func NewProtectedTagPost(ctx *context.Context) {
	if setTagsContext(ctx) != nil {
		return
	}

	if ctx.HasError() {
		ctx.HTML(http.StatusOK, tplTags)
		return
	}

	repo := ctx.Repo.Repository
	form := web.GetForm[*forms.ProtectTagForm](ctx)

	pt := &git_model.ProtectedTag{
		RepoID:      repo.ID,
		NamePattern: strings.TrimSpace(form.NamePattern),
	}

	applyProtectTagForm(pt, form)

	if err := git_model.InsertProtectedTag(ctx, pt); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	audit.Record(ctx, audit_model.RepositoryTagProtectionAdd, ctx.Repo.Repository, "pattern", pt.NamePattern)

	ctx.Flash.Success(ctx.Tr("repo.settings.update_settings_success"))
	ctx.Redirect(setting.AppSubURL + ctx.Req.URL.EscapedPath())
}

// EditProtectedTag render the page to edit a protect tag
func EditProtectedTag(ctx *context.Context) {
	if setTagsContext(ctx) != nil {
		return
	}

	ctx.Data["PageIsEditProtectedTag"] = true

	pt := selectProtectedTagByContext(ctx)
	if pt == nil {
		return
	}

	ctx.Data["name_pattern"] = pt.NamePattern
	ctx.Data["allowlist_users"] = strings.Join(base.Int64sToStrings(pt.AllowlistUserIDs), ",")
	ctx.Data["allowlist_teams"] = strings.Join(base.Int64sToStrings(pt.AllowlistTeamIDs), ",")
	ctx.Data["allow_create_writers"] = pt.AllowCreateWriters
	del := pt.EffectiveDelete()
	ctx.Data["delete_allowlist_users"] = strings.Join(base.Int64sToStrings(del.AllowlistUserIDs), ",")
	ctx.Data["delete_allowlist_teams"] = strings.Join(base.Int64sToStrings(del.AllowlistTeamIDs), ",")
	ctx.Data["allow_delete_writers"] = del.AllowWriters

	ctx.HTML(http.StatusOK, tplTags)
}

// EditProtectedTagPost handles creation of a protect tag
func EditProtectedTagPost(ctx *context.Context) {
	if setTagsContext(ctx) != nil {
		return
	}

	ctx.Data["PageIsEditProtectedTag"] = true

	if ctx.HasError() {
		ctx.HTML(http.StatusOK, tplTags)
		return
	}

	pt := selectProtectedTagByContext(ctx)
	if pt == nil {
		return
	}

	form := web.GetForm[*forms.ProtectTagForm](ctx)

	applyProtectTagForm(pt, form)

	if err := git_model.UpdateProtectedTag(ctx, pt); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	audit.Record(ctx, audit_model.RepositoryTagProtectionUpdate, ctx.Repo.Repository, "pattern", pt.NamePattern)

	ctx.Flash.Success(ctx.Tr("repo.settings.update_settings_success"))
	ctx.Redirect(ctx.Repo.Repository.Link() + "/settings/tags")
}

// DeleteProtectedTagPost handles deletion of a protected tag
func DeleteProtectedTagPost(ctx *context.Context) {
	pt := selectProtectedTagByContext(ctx)
	if pt == nil {
		return
	}

	if err := git_model.DeleteProtectedTag(ctx, pt); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	audit.Record(ctx, audit_model.RepositoryTagProtectionRemove, ctx.Repo.Repository, "pattern", pt.NamePattern)

	ctx.Flash.Success(ctx.Tr("repo.settings.update_settings_success"))
	ctx.Redirect(ctx.Repo.Repository.Link() + "/settings/tags")
}

func applyProtectTagForm(pt *git_model.ProtectedTag, form *forms.ProtectTagForm) {
	parseIDs := func(s string) []int64 {
		ids, _ := base.StringsToInt64s(strings.Split(s, ","))
		return util.Iif(len(ids) == 0, nil, ids)
	}
	pt.NamePattern = strings.TrimSpace(form.NamePattern)
	pt.AllowlistUserIDs = parseIDs(form.AllowlistUsers)
	pt.AllowlistTeamIDs = parseIDs(form.AllowlistTeams)
	pt.AllowCreateWriters = form.AllowCreateWriters
	pt.Delete = &git_model.ProtectedTagDeleteConfig{
		AllowlistUserIDs: parseIDs(form.DeleteAllowlistUsers),
		AllowlistTeamIDs: parseIDs(form.DeleteAllowlistTeams),
		AllowWriters:     form.AllowDeleteWriters,
	}
}

func setTagsContext(ctx *context.Context) error {
	ctx.Data["Title"] = ctx.Tr("repo.settings.tags")
	ctx.Data["PageIsSettingsTags"] = true

	protectedTags, err := git_model.GetProtectedTags(ctx, ctx.Repo.Repository.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return err
	}
	ctx.Data["ProtectedTags"] = protectedTags

	repoUsers, err := access_model.GetUsersWithAnyUnitAccess(ctx, ctx.Repo.Repository, perm.AccessModeRead, unit.TypeCode, unit.TypePullRequests)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return err
	}
	users := []*user_model.User{user_model.NewActionsUser(), user_model.NewDeployKeyUser()}
	ctx.Data["PushUsers"] = append(users, repoUsers...)

	if ctx.Repo.Owner.IsOrganization() {
		teams, err := organization.GetTeamsWithAccessToAnyRepoUnit(ctx, ctx.Repo.Owner.ID, ctx.Repo.Repository.ID, perm.AccessModeRead, unit.TypeCode, unit.TypePullRequests)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return err
		}
		ctx.Data["PushTeams"] = teams
	}

	return nil
}

func selectProtectedTagByContext(ctx *context.Context) *git_model.ProtectedTag {
	id := ctx.FormInt64("id")
	if id == 0 {
		id = ctx.PathParamInt64("id")
	}

	tag, err := git_model.GetProtectedTagByID(ctx, id)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}

	if tag != nil && tag.RepoID == ctx.Repo.Repository.ID {
		return tag
	}

	ctx.NotFound()

	return nil
}
