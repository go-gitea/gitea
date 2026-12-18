// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"errors"
	"html/template"
	"net/http"
	"path"
	"strings"

	"gitea.dev/models/renderhelper"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/modules/charset"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web/middleware"
	"gitea.dev/routers/common"
	"gitea.dev/services/context"
	git_service "gitea.dev/services/git"
	notify_service "gitea.dev/services/notify"
	wiki_service "gitea.dev/services/wiki"
)

const (
	tplWikiStart    templates.TplName = "repo/wiki/start"
	tplWikiView     templates.TplName = "repo/wiki/view"
	tplWikiRevision templates.TplName = "repo/wiki/revision"
	tplWikiNew      templates.TplName = "repo/wiki/new"
	tplWikiPages    templates.TplName = "repo/wiki/pages"
)

// MustEnableWiki check if wiki is enabled, if external then redirect
func MustEnableWiki(ctx *context.Context) {
	if !ctx.Repo.Permission.CanRead(unit.TypeWiki) && !ctx.Repo.Permission.CanRead(unit.TypeExternalWiki) {
		ctx.NotFound()
		return
	}

	repoUnit, err := ctx.Repo.Repository.GetUnit(ctx, unit.TypeExternalWiki)
	if err == nil {
		ctx.Redirect(repoUnit.ExternalWikiConfig().ExternalWikiURL)
		return
	}
}

func WikiGeneral(ctx *context.Context) {
	canWrite := ctx.Repo.Permission.CanWrite(unit.TypeWiki) && ctx.Repo.Repository.CanContentChange()
	ctx.Data["CanWriteWiki"] = canWrite

	ctxWiki := wiki_service.NewWikiContext(ctx, ctx.Repo.Repository, ctx.Locale)
	action := ctx.FormString("action")
	if action == "_edit" || action == "_new" {
		if !canWrite {
			ctx.NotFound()
		} else {
			WikiEdit(ctx, ctxWiki)
		}
		return
	}

	_, _, err := ctxWiki.HeadCommit()
	if errors.Is(err, util.ErrNotExist) {
		ctx.Data["Title"] = ctx.Tr("repo.wiki")
		ctx.HTML(http.StatusOK, tplWikiStart)
		return
	} else if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	switch action {
	case "_pages":
		WikiPages(ctx, ctxWiki)
	case "_revision":
		WikiRevision(ctx, ctxWiki)
	default:
		WikiView(ctx, ctxWiki)
	}
}

func WikiGeneralPost(ctx *context.Context) {
	ctxWiki := wiki_service.NewWikiContext(ctx, ctx.Repo.Repository, ctx.Locale)
	switch ctx.FormString("action") {
	case "_delete":
		WikiDeletePost(ctx, ctxWiki)
	default:
		WikiEditPost(ctx, ctxWiki)
	}
}

func wikiEntryContent(ctx *wiki_service.WikiContext, gitPath string) (string, error) {
	gitRepo, commit, err := ctx.HeadCommit()
	if err != nil {
		return "", err
	}
	entry, err := commit.GetTreeEntryByPath(ctx, gitRepo, gitPath)
	if err != nil {
		return "", err
	}
	return entry.Blob(gitRepo).GetBlobContent(ctx, setting.UI.MaxDisplayFileSize)
}

func wikiRenderPage(ctx *wiki_service.WikiContext, rctx *markup.RenderContext, gitPath string) (*charset.EscapeStatus, template.HTML, error) {
	content, err := wikiEntryContent(ctx, gitPath)
	if err != nil {
		return nil, "", err
	}

	rctx.WithMarkupType("").WithRelativePath(gitPath)
	var output strings.Builder
	if err := markup.Render(rctx, strings.NewReader(content), &output); err != nil {
		return nil, "", err
	}
	status, html := charset.EscapeControlHTML(template.HTML(output.String()), ctx.Locale, charset.EscapeOptionsForView())
	return status, html, nil
}

func wikiPrepareSubPages(ctx *context.Context, ctxWiki *wiki_service.WikiContext, curPage *wiki_service.EntryMeta) bool {
	if curPage.WebTitle == "_Sidebar" || curPage.WebTitle == "_Footer" {
		return true
	}
	subEntries, err := wiki_service.ListDirectory(ctxWiki, path.Dir(curPage.GitPath), wiki_service.ListDirectoryOptions{IncludePage: true})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return false
	}
	renderSubPage := func(subPageName string) (*charset.EscapeStatus, template.HTML, error) {
		for _, entry := range subEntries {
			if entry.WebTitle == subPageName {
				rctx := renderhelper.NewRenderContextRepoWiki(ctx, ctx.Repo.Repository)
				return wikiRenderPage(ctxWiki, rctx, entry.GitPath)
			}
		}
		return nil, "", nil
	}
	ctx.Data["WikiSidebarEscapeStatus"], ctx.Data["WikiSidebarHTML"], err = renderSubPage("_Sidebar")
	if err != nil {
		ctx.ServerErrorAuto(err)
		return false
	}
	ctx.Data["WikiFooterEscapeStatus"], ctx.Data["WikiFooterHTML"], err = renderSubPage("_Footer")
	if err != nil {
		ctx.ServerErrorAuto(err)
		return false
	}
	return true
}

func WikiView(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	entries, _, err := wiki_service.MatchGitPaths(ctxWiki, "", ctx.PathParamRaw("*"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if len(entries) == 0 {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
		return
	}

	curPage := entries[0]
	if curPage.IsDir {
		// FIXME: try "Home" page in this directory, if no Home, then list the directory
		WikiPages(ctx, ctxWiki)
		return
	}

	if !curPage.IsPage {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/raw/" + wiki_service.GitPathToWebPath(curPage.GitPath))
	}

	ctx.Data["WikiPages"], err = wiki_service.ListDirectory(ctxWiki, path.Dir(curPage.GitPath), wiki_service.ListDirectoryOptions{
		IncludePage:   true,
		ExcludeTitles: container.SetOf("_Sidebar", "_Footer"),
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["CurrentWikiPage"] = curPage

	rctx := renderhelper.NewRenderContextRepoWiki(ctx, ctx.Repo.Repository)
	ctx.Data["EscapeStatus"], ctx.Data["WikiContentHTML"], err = wikiRenderPage(ctxWiki, rctx, curPage.GitPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if rctx.TocShowInSection == markup.TocShowInSidebar && len(rctx.TocHeadingItems) > 0 {
		sb := strings.Builder{}
		markup.RenderTocHeadingItems(rctx, map[string]string{"open": ""}, &sb)
		ctx.Data["WikiSidebarTocHTML"] = template.HTML(sb.String())
	}

	if !wikiPrepareSubPages(ctx, ctxWiki, curPage) {
		return
	}

	// get commit count - wiki revisions
	commitsCount, _ := git.FileCommitsCount(ctx, ctx.Repo.Repository.WikiStorageRepo(), ctx.Repo.Repository.DefaultWikiBranch, curPage.GitPath)
	ctx.Data["CommitCount"] = commitsCount

	// Get last change information.
	wikiGitRepo, _ := ctxWiki.GitRepo()
	lastCommit, err := wikiGitRepo.GetCommitByPath(ctx, curPage.GitPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Committer"] = lastCommit.Committer

	ctx.HTML(http.StatusOK, tplWikiView)
}

func WikiRevision(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	entries, _, err := wiki_service.MatchGitPaths(ctxWiki, "", ctx.PathParamRaw("*"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if len(entries) == 0 {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
		return
	}

	curPage := entries[0]
	if curPage.IsDir {
		// FIXME: try "Home" page in this directory, if no Home, then list the directory
		WikiPages(ctx, ctxWiki)
		return
	}

	// get commit count - wiki revisions
	commitsCount, _ := git.FileCommitsCount(ctx, ctx.Repo.Repository.WikiStorageRepo(), ctx.Repo.Repository.DefaultWikiBranch, curPage.GitPath)
	ctx.Data["CommitCount"] = commitsCount

	// get page
	page := max(ctx.FormInt("page"), 1)

	// get Commit Count
	wikiGitRepo, _ := ctxWiki.GitRepo()
	commitsHistory, _, err := wikiGitRepo.CommitsByFileAndRange(ctx,
		git.CommitsByFileAndRangeOptions{
			Revision: ctx.Repo.Repository.DefaultWikiBranch,
			File:     curPage.GitPath,
			Page:     page,
		})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Commits"], err = git_service.ConvertFromGitCommit(ctx, commitsHistory, ctx.Repo.Repository, "") // no current ref sub path for wiki commit list
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	pager := context.NewPagerBuilder(ctx).TotalCount(commitsCount).PerPageLimit(setting.Git.CommitsRangeSize).CurPage(page).Build()
	ctx.Data["Page"] = pager

	// Get last change information.
	lastCommit, err := wikiGitRepo.GetCommitByPath(ctx, curPage.GitPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Committer"] = lastCommit.Committer

	ctx.HTML(http.StatusOK, tplWikiRevision)
}

// WikiPages render wiki pages list page
func WikiPages(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	ctx.Data["Title"] = ctx.Tr("repo.wiki.pages")
	entries, _, err := wiki_service.MatchGitPaths(ctxWiki, "", ctx.PathParamRaw("*"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if len(entries) == 0 {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
		return
	}

	curPage := entries[0]
	if !curPage.IsDir {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
		return
	}

	ctx.Data["WikiPages"], err = wiki_service.ListDirectory(ctxWiki, path.Dir(curPage.GitPath), wiki_service.ListDirectoryOptions{
		IncludePage:    true,
		IncludeDir:     true,
		IncludeMisc:    true,
		FillLastCommit: true,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// FIXME: entries.CustomSort(base.NaturalSortCompare)

	ctx.HTML(http.StatusOK, tplWikiPages)
}

// WikiRaw outputs raw blob requested by user (image for example)
func WikiRaw(ctx *context.Context) {
	ctxWiki := wiki_service.NewWikiContext(ctx, ctx.Repo.Repository, ctx.Locale)
	entries, _, err := wiki_service.MatchGitPaths(ctxWiki, "", ctx.PathParamRaw("*"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if len(entries) == 0 {
		ctx.NotFound()
		return
	}

	curPage := entries[0]
	if curPage.IsDir {
		ctx.NotFound()
		return
	}

	wikiGitRepo, commit, _ := ctxWiki.HeadCommit()
	gitEntry, err := commit.GetTreeEntryByPath(ctx, wikiGitRepo, curPage.GitPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if err = common.ServeBlob(ctx.Base, ctx.Repo.Repository, gitEntry.Name(), gitEntry.Blob(wikiGitRepo), nil); err != nil {
		ctx.ServerErrorAuto(err)
	}
}

// WikiEdit render wiki modify page
func WikiEdit(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	ctx.Data["PageIsWikiEdit"] = true
	entries, _, err := wiki_service.MatchGitPaths(ctxWiki, "", ctx.PathParamRaw("*"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if len(entries) == 0 {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
		return
	}

	curPage := entries[0]
	if curPage.IsDir {
		// FIXME: try "Home" page in this directory, if no Home, then list the directory
		WikiPages(ctx, ctxWiki)
		return
	}

	if !curPage.IsPage {
		ctx.HTTPError(http.StatusBadRequest, "")
		return
	}

	ctx.Data["OldFileName"] = curPage.GitPath
	ctx.Data["WikiEditContent"], err = wikiEntryContent(ctxWiki, curPage.GitPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.HTML(http.StatusOK, tplWikiNew)
}

type WikiEditForm struct {
	middleware.FormDefaultValidator
	OldGitPath string
	NewGitDir  string
	Title      string `binding:"TrimSpace;Required"`
	Content    string
	FileExt    string
	Message    string
}

func WikiEditPost(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	form := context.GetFetchActionForm[*WikiEditForm](ctx)
	if form == nil {
		return
	}

	if form.Message == "" {
		form.Message = ctx.Locale.TrString("repo.editor.update", form.Title)
	}

	_, err := wiki_service.EditWikiPage(ctxWiki, ctx.Doer, wiki_service.EditWikiPageOptions{
		OldGitPath:    form.OldGitPath,
		NewGitDir:     form.NewGitDir,
		WikiTitle:     form.Title,
		WikiContent:   form.Content,
		FileExt:       form.FileExt,
		CommitMessage: form.Message,
	})
	if err != nil {
		if repo_model.IsErrWikiReservedName(err) {
			ctx.JSONErrorWithField(ctx.Tr("repo.wiki.reserved_page", form.Title), "title")
		} else if repo_model.IsErrWikiAlreadyExist(err) {
			ctx.JSONErrorWithField(ctx.Tr("repo.wiki.page_already_exists"), "title")
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}

	newFilename, _ := wiki_service.TitleToGitPath(form.NewGitDir, form.Title, form.FileExt)
	pageURL := wiki_service.GitPathToWebPath(newFilename)
	notify_service.EditWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, pageURL, form.Message)
	ctx.JSONRedirect(ctx.Repo.RepoLink + "/wiki/" + pageURL)
}

// WikiDeletePost delete wiki page
func WikiDeletePost(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	gitPath := ctx.FormString("git_path")
	if err := wiki_service.DeleteWikiEntry(ctxWiki, ctx.Doer, ctx.Repo.Repository, gitPath); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	notify_service.DeleteWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, wiki_service.GitPathToWebPath(gitPath))
	ctx.JSONRedirect(ctx.Repo.RepoLink + "/wiki")
}
