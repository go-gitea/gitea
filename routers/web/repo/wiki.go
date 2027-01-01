// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"errors"
	"html/template"
	"net/http"
	"path"
	"slices"
	"strings"

	"gitea.dev/models/renderhelper"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/modules/base"
	"gitea.dev/modules/charset"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web/middleware"
	"gitea.dev/routers/common"
	"gitea.dev/services/codesearch"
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
	tplWikiSearch   templates.TplName = "repo/wiki/search"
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

func findWikiEntryByWebPath(ctx *context.Context, ctxWiki *wiki_service.WikiContext) (ret struct {
	webPathIsDir   bool
	webPathEntry   *wiki_service.EntryMeta
	targetEntry    *wiki_service.EntryMeta
	matchedEntries []*wiki_service.EntryMeta
	foundPage      bool
},
	ok bool,
) {
	var err error
	ret.matchedEntries, _, err = wiki_service.MatchGitPaths(ctxWiki, "", ctx.PathParamRaw("*"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return ret, false
	}

	if len(ret.matchedEntries) == 0 {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
		return ret, false
	}

	webPathEntry := ret.matchedEntries[0]
	ret.webPathEntry = webPathEntry
	ret.webPathIsDir = webPathEntry.IsDir

	if webPathEntry.IsPage() {
		ret.targetEntry, ret.foundPage = webPathEntry, true
		return ret, true
	}

	subEntries, _, err := wiki_service.MatchGitPaths(ctxWiki, webPathEntry.GitPath, "Home")
	if err != nil {
		ctx.ServerErrorAuto(err)
		return ret, false
	}
	subEntries = slices.DeleteFunc(subEntries, func(entry *wiki_service.EntryMeta) bool {
		return !entry.IsPage() || !entry.GitEntry.IsRegular()
	})
	if len(subEntries) != 0 {
		ret.matchedEntries = slices.DeleteFunc(ret.matchedEntries, func(entry *wiki_service.EntryMeta) bool {
			return entry.GitPath == webPathEntry.GitPath
		})
		ret.matchedEntries = append(ret.matchedEntries, subEntries...)
		ret.targetEntry, ret.foundPage = subEntries[0], true
	} else {
		ret.targetEntry = webPathEntry
	}
	return ret, true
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
			wikiEdit(ctx, ctxWiki)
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
		wikiPages(ctx, ctxWiki)
	case "_revision":
		wikiRevision(ctx, ctxWiki)
	case "_search":
		wikiSearch(ctx, ctxWiki)
	default:
		wikiView(ctx, ctxWiki)
	}
}

func WikiGeneralPost(ctx *context.Context) {
	ctxWiki := wiki_service.NewWikiContext(ctx, ctx.Repo.Repository, ctx.Locale)
	switch ctx.FormString("action") {
	case "_delete":
		WikiDeletePost(ctx, ctxWiki)
	case "_mkdir":
		wikiMkdirPost(ctx, ctxWiki)
	default:
		WikiEditPost(ctx, ctxWiki)
	}
}

type wikiMkdirForm struct {
	middleware.FormDefaultValidator
	Name string `binding:"TrimSpace;Required"`
}

func wikiMkdirPost(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	form := context.GetFetchActionForm[*wikiMkdirForm](ctx)
	if form == nil {
		return
	}
	entries, _, err := wiki_service.MatchGitPaths(ctxWiki, "", ctx.PathParamRaw("*"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if len(entries) == 0 || !entries[0].IsDir {
		ctx.NotFound()
		return
	}
	dir, err := wiki_service.CreateWikiDirectory(ctxWiki, ctx.Doer, entries[0].GitPath, form.Name)
	switch {
	case repo_model.IsErrWikiAlreadyExist(err):
		ctx.JSONErrorWithField(ctx.Tr("repo.wiki.directory_already_exists"), "name")
	case errors.Is(err, util.ErrInvalidArgument):
		ctx.JSONErrorWithField(ctx.Tr("repo.wiki.invalid_directory_name"), "name")
	case err != nil:
		ctx.ServerErrorAuto(err)
	default:
		ctx.JSONRedirect(ctx.Repo.RepoLink + "/wiki/" + util.PathEscapeSegments(dir))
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
	renderSubPage := func(subPageName string) (*wiki_service.EntryMeta, *charset.EscapeStatus, template.HTML, error) {
		for _, entry := range subEntries {
			if entry.WebTitle == subPageName {
				rctx := renderhelper.NewRenderContextRepoWiki(ctx, ctx.Repo.Repository)
				status, html, err := wikiRenderPage(ctxWiki, rctx, entry.GitPath)
				return entry, status, html, err
			}
		}
		return nil, nil, "", nil
	}
	ctx.Data["WikiSidebar"], ctx.Data["WikiSidebarEscapeStatus"], ctx.Data["WikiSidebarHTML"], err = renderSubPage("_Sidebar")
	if err != nil {
		ctx.ServerErrorAuto(err)
		return false
	}
	ctx.Data["WikiFooter"], ctx.Data["WikiFooterEscapeStatus"], ctx.Data["WikiFooterHTML"], err = renderSubPage("_Footer")
	if err != nil {
		ctx.ServerErrorAuto(err)
		return false
	}
	return true
}

func wikiView(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	ret, ok := findWikiEntryByWebPath(ctx, ctxWiki)
	if !ok {
		return
	}
	if !ret.foundPage {
		if ret.targetEntry == nil {
			ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
		} else if ret.webPathIsDir {
			ctx.Redirect(ctx.Repo.RepoLink + "/wiki/" + ret.targetEntry.WebLink + "?action=_pages")
		} else {
			ctx.Redirect(ctx.Repo.RepoLink + "/wiki/raw/" + ret.targetEntry.WebLink)
		}
		return
	}
	curPage := ret.targetEntry
	ctx.Data["Title"] = curPage.WebTitle
	pages, err := wiki_service.ListDirectory(ctxWiki, path.Dir(curPage.GitPath), wiki_service.ListDirectoryOptions{
		IncludePage:   true,
		IncludeDir:    true,
		ExcludeTitles: container.SetOf("_Sidebar", "_Footer"),
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	slices.SortStableFunc(pages, compareWikiEntries)
	ctx.Data["WikiPages"] = pages
	ctx.Data["CurrentWikiPage"] = curPage
	ctx.Data["WikiDirectory"] = ctxWiki.WebDirectoryTitle(curPage.GitDir)
	ctx.Data["WikiMatches"] = slices.DeleteFunc(ret.matchedEntries, func(entry *wiki_service.EntryMeta) bool {
		return !entry.IsPage() || entry.GitPath == curPage.GitPath
	})

	rctx := renderhelper.NewRenderContextRepoWiki(ctx, ctx.Repo.Repository)
	ctx.Data["EscapeStatus"], ctx.Data["WikiContentHTML"], err = wikiRenderPage(ctxWiki, rctx, curPage.GitPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	prepareTocPopup(ctx, rctx)

	if !wikiPrepareSubPages(ctx, ctxWiki, curPage) {
		return
	}

	commitsCount, _ := git.FileCommitsCount(ctx, ctxWiki.MustGitRepo(), ctx.Repo.Repository.DefaultWikiBranch, curPage.GitPath)
	ctx.Data["CommitCount"] = commitsCount
	curPage.LastCommit, err = ctxWiki.MustGitRepo().GetCommitByPath(ctx, curPage.GitPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.HTML(http.StatusOK, tplWikiView)
}

func wikiRevision(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	ret, ok := findWikiEntryByWebPath(ctx, ctxWiki)
	if !ok {
		return
	}

	canShowRevision := ret.targetEntry != nil && !ret.targetEntry.IsDir
	if !canShowRevision {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
		return
	}

	curEntry := ret.targetEntry
	ctx.Data["Title"] = curEntry.WebTitle
	commitsCount, _ := git.FileCommitsCount(ctx, ctxWiki.MustGitRepo(), ctx.Repo.Repository.DefaultWikiBranch, curEntry.GitPath)
	ctx.Data["CommitCount"] = commitsCount

	page := max(ctx.FormInt("page"), 1)
	commitsHistory, _, err := ctxWiki.MustGitRepo().CommitsByFileAndRange(ctx, git.CommitsByFileAndRangeOptions{
		Revision: ctx.Repo.Repository.DefaultWikiBranch,
		File:     curEntry.GitPath,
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

	curEntry.LastCommit, err = ctxWiki.MustGitRepo().GetCommitByPath(ctx, curEntry.GitPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["CurrentWikiPage"] = curEntry
	ctx.HTML(http.StatusOK, tplWikiRevision)
}

func wikiPages(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	ctx.Data["Title"] = ctx.Tr("repo.wiki.pages")
	curWebLink := ctx.PathParamRaw("*")
	entries, _, err := wiki_service.MatchGitPaths(ctxWiki, "", curWebLink)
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

	pages, err := wiki_service.ListDirectory(ctxWiki, curPage.GitPath, wiki_service.ListDirectoryOptions{
		IncludePage:    true,
		IncludeDir:     true,
		IncludeMisc:    true,
		FillLastCommit: true,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	slices.SortStableFunc(pages, compareWikiEntries)
	parentWebLink := path.Dir(curPage.WebLink)
	parentWebLink = util.Iif(parentWebLink == ".", "", parentWebLink)

	ctx.Data["WikiPages"] = pages
	ctx.Data["WikiDirectory"] = ctxWiki.WebDirectoryTitle(curPage.GitPath)
	ctx.Data["WikiDirectoryWebLink"] = curWebLink
	ctx.Data["WikiParentWebLink"] = parentWebLink
	ctx.HTML(http.StatusOK, tplWikiPages)
}

type wikiSearchResult struct {
	*common.CodeSearchResult
	Title   string
	WebLink string
}

func wikiSearch(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	ctx.Data["Title"] = ctx.Tr("repo.wiki.search")
	gitRepo, commit, err := ctxWiki.HeadCommit()
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	common.SearchCode(ctx, &codesearch.Options{
		Engine:  codesearch.GitGrep,
		RepoID:  ctx.Repo.Repository.ID,
		GitRepo: gitRepo,
		Ref:     git.RefNameFromCommit(commit.ID.String()),
		FileFilter: func(filename string, size int64) bool {
			return ctxWiki.IsContentPage(filename) && size <= setting.Indexer.MaxIndexerFileSize
		},
		SearchName: ctxWiki.GitPathToTitle, // file names are escaped
	})
	if ctx.Written() {
		return
	}
	hits, _ := ctx.Data["SearchResults"].([]*common.CodeSearchResult)
	results := make([]*wikiSearchResult, 0, len(hits))
	for _, hit := range hits {
		page, err := wiki_service.GetEntryMeta(ctxWiki, hit.Filename)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		results = append(results, &wikiSearchResult{CodeSearchResult: hit, Title: ctxWiki.GitPathToTitle(hit.Filename), WebLink: page.WebLink})
	}
	ctx.Data["SearchResults"] = results
	ctx.HTML(http.StatusOK, tplWikiSearch)
}

func compareWikiEntries(a, b *wiki_service.EntryMeta) int {
	if a.IsDir != b.IsDir {
		return util.Iif(a.IsDir, -1, 1)
	}
	return base.NaturalSortCompare(a.WebTitle, b.WebTitle)
}

// WikiRaw outputs raw blob requested by user (image for example)
func WikiRaw(ctx *context.Context) {
	ctxWiki := wiki_service.NewWikiContext(ctx, ctx.Repo.Repository, ctx.Locale)
	entries, _, err := wiki_service.MatchGitPaths(ctxWiki, "", ctx.PathParamRaw("*"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if len(entries) == 0 || entries[0].IsDir {
		ctx.NotFound()
		return
	}

	gitEntry := entries[0].GitEntry
	if err := common.ServeBlob(ctx.Base, ctx.Repo.Repository, gitEntry.Name(), gitEntry.Blob(ctxWiki.MustGitRepo()), nil); err != nil {
		ctx.ServerErrorAuto(err)
	}
}

func wikiEdit(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	ret, ok := findWikiEntryByWebPath(ctx, ctxWiki)
	if !ok {
		return
	}

	if ret.webPathEntry == nil {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
		return
	}
	editPageData := struct {
		OldGitPath  string
		NewGitDir   string
		WikiTitle   string
		WikiContent string
		PageExt     string
		WebDirLink  string
	}{}
	editPageData.PageExt = ".md"

	isNew := ctx.FormString("action") == "_new"
	if isNew {
		if !ret.webPathIsDir {
			ctx.NotFound()
			return
		}
		// create new page in current dir
		editPageData.NewGitDir = ret.webPathEntry.GitPath
		editPageData.WebDirLink = ret.webPathEntry.WebLink
		editPageData.WikiTitle = util.Iif(ret.foundPage, "", "Home")
	} else if ret.foundPage {
		// edit exising page
		var err error
		curPage := ret.targetEntry
		ctx.Data["Title"] = curPage.WebTitle
		editPageData.OldGitPath = curPage.GitPath
		editPageData.NewGitDir = path.Dir(curPage.GitPath)
		editPageData.PageExt = curPage.PageExt
		editPageData.WebDirLink = curPage.WebDirLink()
		editPageData.WikiTitle = curPage.WebTitle
		editPageData.WikiContent, err = wikiEntryContent(ctxWiki, curPage.GitPath)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	} else if ret.webPathIsDir {
		// add new "Home.md" in existing dir
		isNew = true
		editPageData.NewGitDir = ret.webPathEntry.GitPath
		editPageData.WikiTitle = "Home"
		editPageData.WebDirLink = ret.webPathEntry.WebLink
	} else {
		ctx.NotFound()
	}

	if isNew {
		ctx.Data["Title"] = ctx.Tr("repo.wiki.new_page_button")
		editPageData.WikiContent = ctx.Locale.TrString("repo.wiki.welcome")
	}

	ctx.Data["PageIsWikiEdit"] = !isNew
	ctx.Data["EditPageData"] = editPageData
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
		form.Message = ctx.Locale.TrString(util.Iif(form.OldGitPath == "", "repo.editor.add", "repo.editor.update"), form.Title)
	}

	newGitPath, err := wiki_service.EditWikiPage(ctxWiki, ctx.Doer, wiki_service.EditWikiPageOptions{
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

	meta, err := wiki_service.GetEntryMetaWithLastCommit(ctxWiki, newGitPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if form.OldGitPath == "" {
		notify_service.NewWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, meta.WebLink, form.Message)
	} else {
		notify_service.EditWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, meta.WebLink, form.Message)
	}
	ctx.JSONRedirect(ctx.Repo.RepoLink + "/wiki/" + meta.WebLink)
}

func WikiDeletePost(ctx *context.Context, ctxWiki *wiki_service.WikiContext) {
	gitPath := ctx.FormString("git_path")
	if gitPath == "" {
		ctx.ServerErrorAuto(util.NewInvalidArgumentErrorf("wiki file path is required"))
		return
	}
	meta, err := wiki_service.GetEntryMetaWithLastCommit(ctxWiki, gitPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if err := wiki_service.DeleteWikiEntry(ctxWiki, ctx.Doer, ctx.Repo.Repository, gitPath); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	notify_service.DeleteWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, meta.WebLink)
	ctx.JSONRedirect(ctx.Repo.RepoLink + "/wiki")
}
