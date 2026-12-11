// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"bytes"
	"fmt"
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
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/routers/common"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
	git_service "gitea.dev/services/git"
	notify_service "gitea.dev/services/notify"
	repo_service "gitea.dev/services/repository"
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
	if !ctx.Repo.Permission.CanRead(unit.TypeWiki) &&
		!ctx.Repo.Permission.CanRead(unit.TypeExternalWiki) {
		if log.IsTrace() {
			log.Trace("Permission Denied: User %-v cannot read %-v or %-v of repo %-v\n"+
				"User in repo has Permissions: %-+v",
				ctx.Doer,
				unit.TypeWiki,
				unit.TypeExternalWiki,
				ctx.Repo.Repository,
				ctx.Repo.Permission)
		}
		ctx.NotFound()
		return
	}

	repoUnit, err := ctx.Repo.Repository.GetUnit(ctx, unit.TypeExternalWiki)
	if err == nil {
		ctx.Redirect(repoUnit.ExternalWikiConfig().ExternalWikiURL)
		return
	}
}

// PageMeta wiki page meta information
type PageMeta struct {
	IsDir        bool
	Name         string
	SubURL       string
	GitEntryName string
	UpdatedUnix  timeutil.TimeStamp
}

func wikiEntries(ctx *context.Context, repo *git.Repository, commit *git.Commit) (git.Entries, error) {
	if entries, ok := ctx.Data["WikiEntries"].(git.Entries); ok {
		return entries, nil
	}
	entries, err := wiki_service.ListFiles(ctx, repo, commit)
	if err == nil {
		ctx.Data["WikiEntries"] = entries
	}
	return entries, err
}

func findWikiRepoCommit(ctx *context.Context) (*git.Repository, *git.Commit, error) {
	wikiGitRepo, errGitRepo := git.RepositoryFromRequestContextOrOpen(ctx, ctx.Repo.Repository.WikiStorageRepo())
	if errGitRepo != nil {
		ctx.ServerErrorAuto(errGitRepo)
		return nil, nil, errGitRepo
	}

	commit, errCommit := wikiGitRepo.GetBranchCommit(ctx, ctx.Repo.Repository.DefaultWikiBranch)
	if git.IsErrNotExist(errCommit) {
		// if the default branch recorded in database is out of sync, then re-sync it
		gitRepoDefaultBranch, errBranch := git.GetDefaultBranch(ctx, ctx.Repo.Repository.WikiStorageRepo())
		if errBranch != nil {
			return wikiGitRepo, nil, errBranch
		}
		// update the default branch in the database
		errDb := repo_model.UpdateRepositoryColsNoAutoTime(ctx, &repo_model.Repository{ID: ctx.Repo.Repository.ID, DefaultWikiBranch: gitRepoDefaultBranch}, "default_wiki_branch")
		if errDb != nil {
			return wikiGitRepo, nil, errDb
		}
		ctx.Repo.Repository.DefaultWikiBranch = gitRepoDefaultBranch
		// retry to get the commit from the correct default branch
		commit, errCommit = wikiGitRepo.GetBranchCommit(ctx, ctx.Repo.Repository.DefaultWikiBranch)
	}
	if errCommit != nil {
		return wikiGitRepo, nil, errCommit
	}
	return wikiGitRepo, commit, nil
}

// wikiContentsByEntry returns the contents of the wiki page referenced by the
// given tree entry. Writes to ctx if an error occurs.
func wikiContentsByEntry(ctx *context.Context, wikiRepo *git.Repository, entry *git.TreeEntry) []byte {
	reader, err := entry.Blob(wikiRepo).DataAsync(ctx)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}
	defer reader.Close()
	content, err := util.ReadWithLimit(reader, 5*1024*1024) // 5MB should be enough for a wiki page
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}
	return content
}

// wikiEntryByName returns the entry of a wiki page, along with a boolean
// indicating whether the entry exists. Writes to ctx if an error occurs.
// The last return value indicates whether the file should be returned as a raw file
func wikiEntryByName(ctx *context.Context, wikiRepo *git.Repository, commit *git.Commit, wikiName wiki_service.WebPath) (*git.TreeEntry, string, bool, bool) {
	entries, err := wikiEntries(ctx, wikiRepo, commit)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, "", false, false
	}
	matches := wiki_service.FindEntries(entries, wikiName)
	if len(matches) == 0 {
		return nil, "", true, false
	}
	entry := matches[0]
	alternatives := make([]PageMeta, 0, len(matches)-1)
	for _, other := range matches[1:] {
		alternatives = append(alternatives, PageMeta{Name: other.Name(), SubURL: util.PathEscapeSegments(other.Name())})
	}
	if _, exists := ctx.Data["WikiMatches"]; !exists {
		ctx.Data["WikiMatches"] = alternatives
	}
	return entry, entry.Name(), false, markup.DetectRendererTypeByFilename(entry.Name()) == nil
}

// wikiContentsByName returns the contents of a wiki page, along with a boolean
// indicating whether the page exists. Writes to ctx if an error occurs.
func wikiContentsByName(ctx *context.Context, wikiRepo *git.Repository, commit *git.Commit, wikiName wiki_service.WebPath) ([]byte, *git.TreeEntry, string, bool) {
	entry, gitFilename, noEntry, _ := wikiEntryByName(ctx, wikiRepo, commit, wikiName)
	if entry == nil {
		return nil, nil, "", true
	}
	return wikiContentsByEntry(ctx, wikiRepo, entry), entry, gitFilename, noEntry
}

func setWikiPageData(ctx *context.Context, filename string) {
	pageName := wiki_service.WebPath(util.PathEscapeSegments(filename))
	_, title := wiki_service.GitPathToUserTitle(filename)
	ctx.Data["PageURL"] = wiki_service.GitPathToURLPath(filename)
	if slices.Equal(wiki_service.WebPathSegments(wiki_service.WebPathFromRequest(ctx.PathParamRaw("*"))), strings.Split(filename, "/")) {
		ctx.Data["PageURL"] = string(pageName)
	}
	ctx.Data["old_title"] = title
	ctx.Data["Title"] = title
	ctx.Data["title"] = title
}

func renderViewPage(ctx *context.Context) (*git.Repository, *git.TreeEntry) {
	wikiGitRepo, commit, err := findWikiRepoCommit(ctx)
	if err != nil {
		if !git.IsErrNotExist(err) {
			ctx.ServerErrorAuto(err)
		}
		return nil, nil
	}

	// get the wiki pages list.
	entries, err := wikiEntries(ctx, wikiGitRepo, commit)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}
	pages := make([]PageMeta, 0, len(entries))
	for _, entry := range entries {
		if markup.DetectRendererTypeByFilename(entry.Name()) == nil {
			continue
		}
		if pageName := wiki_service.GitPathToPageName(entry.Name()); pageName == "_Sidebar" || pageName == "_Footer" {
			continue
		}
		_, displayName := wiki_service.GitPathToUserTitle(entry.Name())
		pages = append(pages, PageMeta{
			Name:         displayName,
			SubURL:       wiki_service.GitPathToURLPath(entry.Name()),
			GitEntryName: entry.Name(),
		})
	}
	ctx.Data["Pages"] = pages

	// get requested page name
	pageName := wiki_service.WebPathFromRequest(ctx.PathParamRaw("*"))
	if len(pageName) == 0 {
		pageName = "Home"
	}

	// lookup filename in wiki - get gitTree entry , real filename
	entry, pageFilename, noEntry, isRaw := wikiEntryByName(ctx, wikiGitRepo, commit, pageName)
	if noEntry {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
	}
	if isRaw {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/raw/" + string(pageName))
	}
	if entry == nil || ctx.Written() {
		return nil, nil
	}

	setWikiPageData(ctx, pageFilename)
	// get page content
	data := wikiContentsByEntry(ctx, wikiGitRepo, entry)
	if ctx.Written() {
		return nil, nil
	}

	rctx := renderhelper.NewRenderContextRepoWiki(ctx, ctx.Repo.Repository)

	renderFn := func(data []byte, filename string, rctx *markup.RenderContext) (*charset.EscapeStatus, template.HTML, error) {
		rctx.WithMarkupType("").WithRelativePath(filename)
		var output strings.Builder
		if err := markup.Render(rctx, bytes.NewReader(data), &output); err != nil {
			return nil, "", err
		}
		status, html := charset.EscapeControlHTML(template.HTML(output.String()), ctx.Locale, charset.EscapeOptionsForView())
		return status, html, nil
	}
	ctx.Data["EscapeStatus"], ctx.Data["WikiContentHTML"], err = renderFn(data, pageFilename, rctx)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}

	if rctx.TocShowInSection == markup.TocShowInSidebar && len(rctx.TocHeadingItems) > 0 {
		sb := strings.Builder{}
		markup.RenderTocHeadingItems(rctx, map[string]string{"open": ""}, &sb)
		ctx.Data["WikiSidebarTocHTML"] = template.HTML(sb.String())
	}

	if wiki_service.GitPathToPageName(pageFilename) != "_Sidebar" {
		sidebarContent, _, sidebarFilename, _ := wikiContentsByName(ctx, wikiGitRepo, commit, "_Sidebar")
		if ctx.Written() {
			return nil, nil
		}
		if sidebarFilename != "" {
			ctx.Data["WikiSidebarEscapeStatus"], ctx.Data["WikiSidebarHTML"], err = renderFn(sidebarContent, sidebarFilename, renderhelper.NewRenderContextRepoWiki(ctx, ctx.Repo.Repository))
			if err != nil {
				ctx.ServerErrorAuto(err)
				return nil, nil
			}
		}
	}
	if wiki_service.GitPathToPageName(pageFilename) != "_Footer" {
		footerContent, _, footerFilename, _ := wikiContentsByName(ctx, wikiGitRepo, commit, "_Footer")
		if ctx.Written() {
			return nil, nil
		}
		if footerFilename != "" {
			ctx.Data["WikiFooterEscapeStatus"], ctx.Data["WikiFooterHTML"], err = renderFn(footerContent, footerFilename, renderhelper.NewRenderContextRepoWiki(ctx, ctx.Repo.Repository))
			if err != nil {
				ctx.ServerErrorAuto(err)
				return nil, nil
			}
		}
	}
	// get commit count - wiki revisions
	commitsCount, _ := git.FileCommitsCount(ctx, ctx.Repo.Repository.WikiStorageRepo(), ctx.Repo.Repository.DefaultWikiBranch, pageFilename)
	ctx.Data["CommitCount"] = commitsCount

	return wikiGitRepo, entry
}

func renderRevisionPage(ctx *context.Context) (*git.Repository, *git.TreeEntry) {
	wikiGitRepo, commit, err := findWikiRepoCommit(ctx)
	if err != nil {
		if !git.IsErrNotExist(err) {
			ctx.ServerErrorAuto(err)
		}
		return nil, nil
	}

	// get requested page name
	pageName := wiki_service.WebPathFromRequest(ctx.PathParamRaw("*"))
	if len(pageName) == 0 {
		pageName = "Home"
	}

	// lookup filename in wiki - get page content, gitTree entry , real filename
	_, entry, pageFilename, noEntry := wikiContentsByName(ctx, wikiGitRepo, commit, pageName)
	if noEntry {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
	}
	if entry == nil || ctx.Written() {
		return nil, nil
	}

	setWikiPageData(ctx, pageFilename)
	// get commit count - wiki revisions
	commitsCount, _ := git.FileCommitsCount(ctx, ctx.Repo.Repository.WikiStorageRepo(), ctx.Repo.Repository.DefaultWikiBranch, pageFilename)
	ctx.Data["CommitCount"] = commitsCount

	// get page
	page := max(ctx.FormInt("page"), 1)

	// get Commit Count
	commitsHistory, _, err := wikiGitRepo.CommitsByFileAndRange(ctx,
		git.CommitsByFileAndRangeOptions{
			Revision: ctx.Repo.Repository.DefaultWikiBranch,
			File:     pageFilename,
			Page:     page,
		})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}
	ctx.Data["Commits"], err = git_service.ConvertFromGitCommit(ctx, commitsHistory, ctx.Repo.Repository, "") // no current ref sub path for wiki commit list
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}

	pager := context.NewPagerBuilder(ctx).TotalCount(commitsCount).PerPageLimit(setting.Git.CommitsRangeSize).CurPage(page).Build()
	ctx.Data["Page"] = pager

	return wikiGitRepo, entry
}

func renderEditPage(ctx *context.Context) {
	wikiGitRepo, commit, err := findWikiRepoCommit(ctx)
	if err != nil {
		if !git.IsErrNotExist(err) {
			ctx.ServerErrorAuto(err)
		}
		return
	}

	// get requested page name
	pageName := wiki_service.WebPathFromRequest(ctx.PathParamRaw("*"))
	if len(pageName) == 0 {
		pageName = "Home"
	}

	// lookup filename in wiki -  gitTree entry , real filename
	entry, filename, noEntry, isRaw := wikiEntryByName(ctx, wikiGitRepo, commit, pageName)
	if noEntry {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki/?action=_pages")
	}
	if isRaw {
		ctx.HTTPError(http.StatusForbidden, "Editing of raw wiki files is not allowed")
	}
	if entry == nil || ctx.Written() {
		return
	}

	setWikiPageData(ctx, filename)
	ctx.Data["OldFileName"] = filename
	// get wiki page content
	data := wikiContentsByEntry(ctx, wikiGitRepo, entry)
	if ctx.Written() {
		return
	}

	ctx.Data["WikiEditContent"] = string(data)
}

// WikiPost renders post of wiki page
func WikiPost(ctx *context.Context) {
	switch ctx.FormString("action") {
	case "_new":
		if !ctx.Repo.Permission.CanWrite(unit.TypeWiki) {
			ctx.NotFound()
			return
		}
		NewWikiPost(ctx)
		return
	case "_delete":
		if !ctx.Repo.Permission.CanWrite(unit.TypeWiki) {
			ctx.NotFound()
			return
		}
		DeleteWikiPagePost(ctx)
		return
	}

	if !ctx.Repo.Permission.CanWrite(unit.TypeWiki) {
		ctx.NotFound()
		return
	}
	EditWikiPost(ctx)
}

// Wiki renders single wiki page
func Wiki(ctx *context.Context) {
	ctx.Data["CanWriteWiki"] = ctx.Repo.Permission.CanWrite(unit.TypeWiki) && !ctx.Repo.Repository.IsArchived

	switch ctx.FormString("action") {
	case "_pages":
		WikiPages(ctx)
		return
	case "_revision":
		WikiRevision(ctx)
		return
	case "_edit":
		if !ctx.Repo.Permission.CanWrite(unit.TypeWiki) {
			ctx.NotFound()
			return
		}
		EditWiki(ctx)
		return
	case "_new":
		if !ctx.Repo.Permission.CanWrite(unit.TypeWiki) {
			ctx.NotFound()
			return
		}
		NewWiki(ctx)
		return
	}

	if !repo_service.HasWiki(ctx, ctx.Repo.Repository) {
		ctx.Data["Title"] = ctx.Tr("repo.wiki")
		ctx.HTML(http.StatusOK, tplWikiStart)
		return
	}

	wikiGitRepo, entry := renderViewPage(ctx)
	if ctx.Written() {
		return
	}
	if entry == nil {
		ctx.Data["Title"] = ctx.Tr("repo.wiki")
		ctx.HTML(http.StatusOK, tplWikiStart)
		return
	}

	wikiPath := entry.Name()
	// Get last change information.
	lastCommit, err := wikiGitRepo.GetCommitByPath(ctx, wikiPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Committer"] = lastCommit.Committer

	ctx.HTML(http.StatusOK, tplWikiView)
}

// WikiRevision renders file revision list of wiki page
func WikiRevision(ctx *context.Context) {
	ctx.Data["CanWriteWiki"] = ctx.Repo.Permission.CanWrite(unit.TypeWiki) && !ctx.Repo.Repository.IsArchived

	if !repo_service.HasWiki(ctx, ctx.Repo.Repository) {
		ctx.Data["Title"] = ctx.Tr("repo.wiki")
		ctx.HTML(http.StatusOK, tplWikiStart)
		return
	}

	wikiGitRepo, entry := renderRevisionPage(ctx)
	if ctx.Written() {
		return
	}
	if entry == nil {
		ctx.Data["Title"] = ctx.Tr("repo.wiki")
		ctx.HTML(http.StatusOK, tplWikiStart)
		return
	}

	// Get last change information.
	wikiPath := entry.Name()
	lastCommit, err := wikiGitRepo.GetCommitByPath(ctx, wikiPath)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Committer"] = lastCommit.Committer

	ctx.HTML(http.StatusOK, tplWikiRevision)
}

// WikiPages render wiki pages list page
func WikiPages(ctx *context.Context) {
	if !repo_service.HasWiki(ctx, ctx.Repo.Repository) {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki")
		return
	}

	ctx.Data["Title"] = ctx.Tr("repo.wiki.pages")
	ctx.Data["CanWriteWiki"] = ctx.Repo.Permission.CanWrite(unit.TypeWiki) && !ctx.Repo.Repository.IsArchived

	wikiGitRepo, commit, err := findWikiRepoCommit(ctx)
	if err != nil {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki")
		return
	}

	entries, directory, err := wiki_service.ListDirectory(ctx, wikiGitRepo, commit, wiki_service.WebPathFromRequest(ctx.PathParamRaw("*")))
	if err != nil {
		if git.IsErrNotExist(err) {
			ctx.NotFound()
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}
	ctx.Data["WikiDirectory"] = directory
	if directory != "" {
		parent := path.Dir(directory)
		if parent == "." {
			parent = ""
		}
		ctx.Data["WikiParentURL"] = ctx.Repo.RepoLink + "/wiki/" + wiki_service.GitDirectoryToURLPath(parent) + "?action=_pages"
	}
	entries.CustomSort(base.NaturalSortCompare)
	pages := make([]PageMeta, 0, len(entries))
	pageEntries := make(git.Entries, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && (!entry.IsRegular() || markup.DetectRendererTypeByFilename(entry.Name()) == nil) {
			continue
		}
		filename := path.Join(directory, entry.Name())
		_, displayName := wiki_service.GitPathToUserTitle(filename)
		subURL := wiki_service.GitPathToURLPath(filename)
		if entry.IsDir() {
			displayName = entry.Name()
			subURL = wiki_service.GitDirectoryToURLPath(filename) + "?action=_pages"
		}
		pageEntries = append(pageEntries, entry)
		pages = append(pages, PageMeta{
			IsDir:        entry.IsDir(),
			Name:         displayName,
			SubURL:       subURL,
			GitEntryName: filename,
		})
	}
	if len(pageEntries) > 0 {
		commits, _, err := pageEntries.GetCommitsInfo(ctx, 0, ctx.Repo.RepoLink, wikiGitRepo, commit, directory)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		for i, info := range commits {
			if info.Commit == nil {
				ctx.ServerErrorAuto(fmt.Errorf("missing last commit for wiki page %q", info.Entry.Name()))
				return
			}
			pages[i].UpdatedUnix = timeutil.TimeStamp(info.Commit.Committer.When.Unix())
		}
	}
	ctx.Data["Pages"] = pages

	ctx.HTML(http.StatusOK, tplWikiPages)
}

// WikiRaw outputs raw blob requested by user (image for example)
func WikiRaw(ctx *context.Context) {
	wikiGitRepo, commit, err := findWikiRepoCommit(ctx)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	providedWebPath := wiki_service.WebPathFromRequest(ctx.PathParamRaw("*"))
	entry, _, _, _ := wikiEntryByName(ctx, wikiGitRepo, commit, providedWebPath)
	if ctx.Written() {
		return
	}

	if entry != nil {
		if err = common.ServeBlob(ctx.Base, ctx.Repo.Repository, ctx.Repo.TreePath, entry.Blob(wikiGitRepo), nil); err != nil {
			ctx.ServerErrorAuto(err)
		}
		return
	}

	ctx.NotFound()
}

func wikiHandleEditError(ctx *context.Context, wikiName wiki_service.WebPath, err error) {
	if repo_model.IsErrWikiReservedName(err) {
		ctx.JSONErrorWithField(ctx.Tr("repo.wiki.reserved_page", wikiName), "title")
	} else if repo_model.IsErrWikiAlreadyExist(err) {
		ctx.JSONErrorWithField(ctx.Tr("repo.wiki.page_already_exists"), "title")
	} else {
		ctx.ServerErrorAuto(err)
	}
}

// NewWiki render wiki create page
func NewWiki(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("repo.wiki.new_page")

	if !repo_service.HasWiki(ctx, ctx.Repo.Repository) {
		ctx.Data["title"] = "Home"
	}
	if ctx.FormString("title") != "" {
		ctx.Data["title"] = ctx.FormString("title")
	}

	ctx.HTML(http.StatusOK, tplWikiNew)
}

// NewWikiPost response for wiki create request
func NewWikiPost(ctx *context.Context) {
	form := context.GetFetchActionForm[*forms.WikiEditForm](ctx)
	if form == nil {
		return
	}

	wikiName := wiki_service.UserTitleToWebPath("", form.Title)
	if form.Message == "" {
		form.Message = ctx.Locale.TrString("repo.editor.add", form.Title)
	}

	err := wiki_service.AddWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, wikiName, form.Content, form.Message)
	if err != nil {
		wikiHandleEditError(ctx, wikiName, err)
		return
	}

	notify_service.NewWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, wiki_service.WebPathToURLPath(wikiName), form.Message)

	filename := wiki_service.WebPathToGitPath(wikiName)
	ctx.JSONRedirect(ctx.Repo.RepoLink + "/wiki/" + util.PathEscapeSegments(filename))
}

// EditWiki render wiki modify page
func EditWiki(ctx *context.Context) {
	ctx.Data["PageIsWikiEdit"] = true

	if !repo_service.HasWiki(ctx, ctx.Repo.Repository) {
		ctx.Redirect(ctx.Repo.RepoLink + "/wiki")
		return
	}

	renderEditPage(ctx)
	if ctx.Written() {
		return
	}

	ctx.HTML(http.StatusOK, tplWikiNew)
}

// EditWikiPost response for wiki modify request
func EditWikiPost(ctx *context.Context) {
	form := context.GetFetchActionForm[*forms.WikiEditForm](ctx)
	if form == nil {
		return
	}

	oldFilename := form.OldFileName
	directory, _ := wiki_service.GitPathToUserTitle(oldFilename)
	newWikiName := wiki_service.UserTitleToWebPath(directory, form.Title)
	if form.Message == "" {
		form.Message = ctx.Locale.TrString("repo.editor.update", form.Title)
	}

	if err := wiki_service.EditWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, oldFilename, newWikiName, form.Content, form.Message); err != nil {
		wikiHandleEditError(ctx, newWikiName, err)
		return
	}

	newFilename := wiki_service.PageGitPath(newWikiName, form.OldFileName)
	pageURL := wiki_service.GitPathToURLPath(newFilename)
	notify_service.EditWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, pageURL, form.Message)
	ctx.JSONRedirect(ctx.Repo.RepoLink + "/wiki/" + pageURL)
}

// DeleteWikiPagePost delete wiki page
func DeleteWikiPagePost(ctx *context.Context) {
	wikiName := wiki_service.WebPathFromRequest(ctx.PathParamRaw("*"))
	wikiName = util.IfZero(wikiName, "Home")
	if err := wiki_service.DeleteWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, wikiName); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	notify_service.DeleteWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, string(wikiName))

	ctx.JSONRedirect(ctx.Repo.RepoLink + "/wiki/")
}
