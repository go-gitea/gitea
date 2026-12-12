// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/http"

	pages_model "gitea.dev/models/pages"
	setting_module "gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/services/context"
	pages_service "gitea.dev/services/pages"
)

const tplPages templates.TplName = "repo/settings/pages"

// Pages shows the Pages settings for a repository.
func Pages(ctx *context.Context) {
	repoID := ctx.Repo.Repository.ID
	site, hasSite, err := pages_model.GetSiteByRepoID(ctx, repoID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if !hasSite {
		site = &pages_model.Site{RepoID: repoID, VersionRetentionCount: pages_model.DefaultVersionRetentionCount}
	}
	domains, err := pages_model.ListDomainsByRepoID(ctx, repoID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	var activeDomain, pendingDomain *pages_model.Domain
	var releasingDomains []*pages_model.Domain
	for _, domain := range domains {
		switch domain.State {
		case pages_model.DomainStateActive:
			activeDomain = domain
		case pages_model.DomainStatePending:
			pendingDomain = domain
		case pages_model.DomainStateReleasing:
			releasingDomains = append(releasingDomains, domain)
		}
	}

	ctx.Data["Title"] = ctx.Tr("repo.settings.pages.menu.settings")
	ctx.Data["PageIsSettingsPages"] = true
	ctx.Data["PageIsSettingsPagesSettings"] = true
	ctx.Data["PagesHasSite"] = hasSite
	ctx.Data["PagesSite"] = site
	ctx.Data["PagesMinVersionRetentionCount"] = pages_model.MinVersionRetentionCount
	ctx.Data["PagesMaxVersionRetentionCount"] = pages_model.MaxVersionRetentionCount
	ctx.Data["PagesActiveDomain"] = activeDomain
	ctx.Data["PagesPendingDomain"] = pendingDomain
	ctx.Data["PagesReleasingDomains"] = releasingDomains
	ctx.Data["PagesRequireGiteaTXTRecord"] = setting_module.Pages.RequireGiteaTXTRecord
	if site.SourceErrorCode != "" {
		ctx.Data["PagesSourceError"] = ctx.Locale.TrString("repo.settings.pages.error." + string(site.SourceErrorCode))
	}
	ctx.HTML(http.StatusOK, tplPages)
}

// PagesPost updates the repository's Pages source or custom-domain bindings.
func PagesPost(ctx *context.Context) {
	repoID := ctx.Repo.Repository.ID
	switch ctx.FormString("action") {
	case "save":
		versionRetentionCount := ctx.FormInt("version_retention_count")
		_, err := pages_service.SaveSiteSettings(ctx, repoID, pages_service.SiteSettings{
			Enabled:               ctx.FormBool("enabled"),
			SourceType:            pages_model.PublishSource(ctx.FormTrim("source_type")),
			SourceBranch:          ctx.FormTrim("source_branch"),
			SourcePath:            ctx.FormTrim("source_path"),
			VersionRetentionCount: &versionRetentionCount,
		})
		if err != nil {
			ctx.Flash.Error(ctx.Tr("repo.settings.pages.save_error"))
		} else {
			ctx.Flash.Success(ctx.Tr("repo.settings.pages.save_success"))
		}
	case "add-domain":
		if _, err := pages_service.AddDomain(ctx, repoID, ctx.FormTrim("host")); err != nil {
			ctx.Flash.Error(ctx.Tr("repo.settings.pages.domain_add_error"))
		} else {
			ctx.Flash.Success(ctx.Tr("repo.settings.pages.domain_add_success"))
		}
	case "remove-domain":
		if err := pages_service.RemoveDomain(ctx, repoID, ctx.FormInt64("domain_id")); err != nil {
			ctx.Flash.Error(ctx.Tr("repo.settings.pages.domain_remove_error"))
		} else {
			ctx.Flash.Success(ctx.Tr("repo.settings.pages.domain_remove_success"))
		}
	default:
		ctx.Flash.Error(ctx.Tr("repo.settings.pages.invalid_action"))
	}
	ctx.Redirect(ctx.Repo.RepoLink + "/settings/pages")
}
