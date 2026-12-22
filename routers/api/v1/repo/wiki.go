// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"path"
	"slices"

	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/routers/api/v1/utils"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"
	notify_service "gitea.dev/services/notify"
	wiki_service "gitea.dev/services/wiki"
)

func newWikiContext(ctx *context.APIContext) *wiki_service.WikiContext {
	return wiki_service.NewWikiContext(ctx, ctx.Repo.Repository, ctx.Locale)
}

func singlePageEntryByWebPath(ctx *context.APIContext) (*wiki_service.WikiContext, *wiki_service.EntryMeta) {
	ctxWiki := newWikiContext(ctx)
	wikiWebPath := ctx.PathParamRaw("*")
	entries, _, err := wiki_service.MatchGitPaths(ctxWiki, "", wikiWebPath)
	if err != nil {
		ctx.APIErrorAuto(err)
		return ctxWiki, nil
	}

	isNonPage := func(entry *wiki_service.EntryMeta) bool {
		return !entry.IsPage() || !entry.GitEntry.IsRegular()
	}
	// Exact Git paths take precedence over title matches, even when they point to a non-page entry.
	if len(entries) > 0 && entries[0].MatchesExactGitPath(wikiWebPath) {
		if isNonPage(entries[0]) {
			ctx.APIError(http.StatusBadRequest, "Wiki path does not refer to a page")
			return ctxWiki, nil
		}
		return ctxWiki, entries[0]
	}

	pages := slices.DeleteFunc(entries, isNonPage)
	// The API currently requires an unambiguous path to a page.
	if len(pages) == 0 {
		ctx.APIError(http.StatusNotFound, "Wiki page not found")
		return ctxWiki, nil
	} else if len(pages) > 1 {
		ctx.APIError(http.StatusBadRequest, "Wiki path is ambiguous")
		return ctxWiki, nil
	}
	return ctxWiki, pages[0]
}

// NewWikiPage response for wiki create request
func NewWikiPage(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/wiki/new repository repoCreateWikiPage
	// ---
	// summary: Create a wiki page
	// consumes:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: body
	//   in: body
	//   schema:
	//     "$ref": "#/definitions/CreateWikiPageOptions"
	// responses:
	//   "201":
	//     "$ref": "#/responses/WikiPage"
	//   default:
	//     "$ref": "#/responses/error"

	form := web.GetForm[*api.CreateWikiPageOptions](ctx)
	if form.Message == "" {
		form.Message = fmt.Sprintf("Add %q", form.Title)
	}

	content, err := base64.StdEncoding.DecodeString(form.ContentBase64)
	if err != nil {
		ctx.APIError(http.StatusBadRequest, err.Error())
		return
	}

	ctxWiki := newWikiContext(ctx)
	newGitPath, err := wiki_service.EditWikiPage(ctxWiki, ctx.Doer, wiki_service.EditWikiPageOptions{
		WikiTitle:     form.Title,
		WikiContent:   string(content),
		FileExt:       ".md",
		CommitMessage: form.Message,
	})
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}

	wikiPage := getWikiPage(ctx, ctxWiki, newGitPath)
	if wikiPage == nil {
		return
	}
	notify_service.NewWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, wikiPage.SubURL, form.Message)
	ctx.JSON(http.StatusCreated, wikiPage)
}

// EditWikiPage response for wiki modify request
func EditWikiPage(ctx *context.APIContext) {
	// swagger:operation PATCH /repos/{owner}/{repo}/wiki/page/{pageName} repository repoEditWikiPage
	// ---
	// summary: Edit a wiki page
	// consumes:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: pageName
	//   in: path
	//   description: name of the page
	//   type: string
	//   required: true
	// - name: body
	//   in: body
	//   schema:
	//     "$ref": "#/definitions/EditWikiPageOptions"
	// responses:
	//   "200":
	//     "$ref": "#/responses/WikiPage"
	//   default:
	//     "$ref": "#/responses/error"

	form := web.GetForm[*api.EditWikiPageOptions](ctx)
	ctxWiki, curPage := singlePageEntryByWebPath(ctx)
	if curPage == nil {
		return
	}

	form.Title = util.IfZero(form.Title, curPage.WebTitle)
	form.Message = util.IfZero(form.Message, fmt.Sprintf("Update %q", form.Title))

	content, err := base64.StdEncoding.DecodeString(form.ContentBase64)
	if err != nil {
		ctx.APIError(http.StatusBadRequest, err.Error())
		return
	}

	newGitPath, err := wiki_service.EditWikiPage(ctxWiki, ctx.Doer, wiki_service.EditWikiPageOptions{
		OldGitPath:    curPage.GitPath,
		NewGitDir:     curPage.GitDir,
		WikiTitle:     form.Title,
		WikiContent:   string(content),
		FileExt:       curPage.PageExt,
		CommitMessage: form.Message,
	})
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}

	wikiPage := getWikiPage(ctx, ctxWiki, newGitPath)
	if wikiPage == nil {
		return
	}
	notify_service.EditWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, wikiPage.SubURL, form.Message)
	ctx.JSON(http.StatusOK, wikiPage)
}

func getWikiPage(ctx *context.APIContext, ctxWiki *wiki_service.WikiContext, gitPath string) *api.WikiPage {
	wikiRepo, commit, err := ctxWiki.HeadCommit()
	if err != nil {
		ctx.APIErrorAuto(err)
		return nil
	}

	blob, err := commit.GetBlobByPath(ctx, wikiRepo, gitPath)
	if err != nil {
		ctx.APIErrorAuto(err)
		return nil
	}
	content, err := blob.GetBlobContent(ctx, setting.UI.MaxDisplayFileSize) // use the same limit as the web UI for consistency
	if err != nil {
		ctx.APIErrorAuto(err)
		return nil
	}

	subPages, err := wiki_service.ListDirectory(ctxWiki, path.Dir(gitPath), wiki_service.ListDirectoryOptions{IncludePage: true})
	if err != nil {
		ctx.APIErrorAuto(err)
		return nil
	}

	sidebarContent, footerContent := "", ""
	for _, subPage := range subPages {
		switch subPage.WebTitle {
		case "_Sidebar":
			sidebarContent, _ = subPage.GitEntry.Blob(wikiRepo).GetBlobContent(ctx, setting.UI.MaxDisplayFileSize)
		case "_Footer":
			footerContent, _ = subPage.GitEntry.Blob(wikiRepo).GetBlobContent(ctx, setting.UI.MaxDisplayFileSize)
		}
	}

	// get commit count - wiki revisions
	commitsCount, _ := git.FileCommitsCount(ctx, ctx.Repo.Repository.WikiStorageRepo(), ctx.Repo.Repository.DefaultWikiBranch, gitPath)
	metaData, _ := toWikiPageMetaDataByPath(ctxWiki, gitPath)
	return &api.WikiPage{
		WikiPageMetaData: metaData,
		ContentBase64:    base64.StdEncoding.EncodeToString(util.UnsafeStringToBytes(content)),
		CommitCount:      commitsCount,
		Sidebar:          base64.StdEncoding.EncodeToString(util.UnsafeStringToBytes(sidebarContent)),
		Footer:           base64.StdEncoding.EncodeToString(util.UnsafeStringToBytes(footerContent)),
	}
}

// DeleteWikiPage delete wiki page
func DeleteWikiPage(ctx *context.APIContext) {
	// swagger:operation DELETE /repos/{owner}/{repo}/wiki/page/{pageName} repository repoDeleteWikiPage
	// ---
	// summary: Delete a wiki page
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: pageName
	//   in: path
	//   description: name of the page
	//   type: string
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	_, curPage := singlePageEntryByWebPath(ctx)
	if curPage == nil {
		return
	}

	if err := wiki_service.DeleteWikiEntry(ctx, ctx.Doer, ctx.Repo.Repository, curPage.GitPath); err != nil {
		ctx.APIErrorAuto(err)
		return
	}

	notify_service.DeleteWikiPage(ctx, ctx.Doer, ctx.Repo.Repository, curPage.WebLink)
	ctx.Status(http.StatusNoContent)
}

// ListWikiPages get wiki pages list
func ListWikiPages(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/wiki/pages repository repoGetWikiPages
	// ---
	// summary: Get all wiki pages
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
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
	//     "$ref": "#/responses/WikiPageList"
	//   default:
	//     "$ref": "#/responses/error"

	ctxWiki := newWikiContext(ctx)
	opts := utils.GetListOptions(ctx)

	entries, err := wiki_service.ListDirectory(ctxWiki, "", wiki_service.ListDirectoryOptions{
		IncludePage:    true,
		FillLastCommit: true,
	})
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	pageEntries := util.PaginateSlice(entries, opts.Page, opts.PageSize)
	pages := make([]*api.WikiPageMetaData, 0, len(pageEntries))
	for _, entry := range pageEntries {
		pages = append(pages, toWikiPageMetaDataByEntry(ctxWiki, entry))
	}

	ctx.SetLinkHeader(int64(len(entries)), opts.PageSize)
	ctx.SetTotalCountHeader(int64(len(entries)))
	ctx.JSON(http.StatusOK, pages)
}

// GetWikiPage get single wiki page
func GetWikiPage(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/wiki/page/{pageName} repository repoGetWikiPage
	// ---
	// summary: Get a wiki page
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: pageName
	//   in: path
	//   description: name of the page
	//   type: string
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/WikiPage"
	//   default:
	//     "$ref": "#/responses/error"

	ctxWiki, curPage := singlePageEntryByWebPath(ctx)
	if curPage == nil {
		return
	}
	wikiPage := getWikiPage(ctx, ctxWiki, curPage.GitPath)
	if wikiPage == nil {
		return
	}
	ctx.JSON(http.StatusOK, wikiPage)
}

// ListPageRevisions renders file revision list of wiki page
func ListPageRevisions(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/wiki/revisions/{pageName} repository repoGetWikiPageRevisions
	// ---
	// summary: Get revisions of a wiki page
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: pageName
	//   in: path
	//   description: name of the page
	//   type: string
	//   required: true
	// - name: page
	//   in: query
	//   description: page number of results to return (1-based)
	//   type: integer
	// responses:
	//   "200":
	//     "$ref": "#/responses/WikiCommitList"
	//   default:
	//     "$ref": "#/responses/error"

	ctxWiki, curPage := singlePageEntryByWebPath(ctx)
	if curPage == nil {
		return
	}

	// get commit count - wiki revisions
	commitsCount, _ := git.FileCommitsCount(ctx, ctx.Repo.Repository.WikiStorageRepo(), ctx.Repo.Repository.DefaultWikiBranch, curPage.GitPath)

	page := max(ctx.FormInt("page"), 1)

	// get Commit Count
	commitsHistory, _, err := ctxWiki.MustGitRepo().CommitsByFileAndRange(ctx, git.CommitsByFileAndRangeOptions{
		Revision: ctx.Repo.Repository.DefaultWikiBranch,
		File:     curPage.GitPath,
		Page:     page,
	})
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}

	// FIXME: SetLinkHeader missing
	ctx.SetTotalCountHeader(commitsCount)
	ctx.JSON(http.StatusOK, convert.ToWikiCommitList(commitsHistory, commitsCount))
}

func toWikiPageMetaDataByPath(ctxWiki *wiki_service.WikiContext, gitPath string) (*api.WikiPageMetaData, error) {
	entryMeta, err := wiki_service.GetEntryMetaWithLastCommit(ctxWiki, gitPath)
	if err != nil {
		return nil, err
	}
	return toWikiPageMetaDataByEntry(ctxWiki, entryMeta), nil
}

func toWikiPageMetaDataByEntry(ctxWiki *wiki_service.WikiContext, entryMeta *wiki_service.EntryMeta) *api.WikiPageMetaData {
	return &api.WikiPageMetaData{
		Title:      entryMeta.WebTitle,
		HTMLURL:    ctxWiki.Repo.HTMLURL(ctxWiki) + "/wiki/" + entryMeta.WebLink,
		SubURL:     entryMeta.WebLink,
		LastCommit: convert.ToWikiCommit(entryMeta.LastCommit),
	}
}
