// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"errors"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/modules/indexer"
	code_indexer "gitea.dev/modules/indexer/code"
	"gitea.dev/modules/setting"
	"gitea.dev/services/codesearch"
	"gitea.dev/services/context"
	wiki_service "gitea.dev/services/wiki"
)

func SearchCode(ctx *context.Context, opts *codesearch.Options) {
	keyword := ctx.FormTrim("q")
	ctx.Data["Keyword"] = keyword
	ctx.Data["IsRepoIndexerEnabled"] = opts.Engine == codesearch.Indexer
	if keyword == "" {
		return
	}
	opts.Doer = ctx.Doer
	opts.Paginator = &db.ListOptions{Page: max(1, ctx.FormInt("page")), PageSize: setting.UI.RepoSearchPagingNum}
	result, err := codesearch.Search(ctx, keyword, opts)
	if err != nil {
		if queryError, ok := errors.AsType[*indexer.SearchQueryError](err); ok {
			ctx.Data["CodeSearchError"] = queryError.Message
		} else if errors.Is(err, codesearch.ErrIndexerUnavailable) {
			ctx.Data["CodeIndexerUnavailable"] = true
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}
	ctx.Data["Language"] = result.Query.Language
	ctx.Data["KeywordWithoutLanguage"] = result.Query.WithoutLanguage()
	results := make([]*codeSearchResult, len(result.Results))
	for i, hit := range result.Results {
		results[i] = &codeSearchResult{Result: hit}
		for _, fragment := range code_indexer.BuildResultFragments(hit.Content, hit.ContentMatches) {
			content := strings.TrimSuffix(fragment.Content, "\n")
			lineNumbers := make([]int, 1+strings.Count(content, "\n"))
			for i := range lineNumbers {
				lineNumbers[i] = fragment.StartLine + i
			}
			results[i].Fragments = append(results[i].Fragments, code_indexer.HighlightSearchResultCode(hit.Filename, hit.Language, lineNumbers, content, fragment.Matches...))
		}
	}
	ctx.Data["SearchResults"] = results
	ctx.Data["SearchResultLanguages"] = result.Languages
	ctx.Data["RepoMaps"] = result.Repos
	ctx.Data["CodeSearchIncomplete"] = result.Incomplete
	ctx.Data["Page"] = context.NewPagerBuilder(ctx).TotalCount(result.Total).PerPageLimit(opts.Paginator.PageSize).CurPage(opts.Paginator.Page).Build()
}

type codeSearchResult struct {
	*code_indexer.Result
	Fragments [][]*code_indexer.ResultLine
}

// WikiPageName returns the display name of the wiki page the result file belongs to
func (r *codeSearchResult) WikiPageName() string {
	webPath, err := wiki_service.GitPathToWebPath(r.Filename)
	if err != nil {
		return r.Filename
	}
	_, name := wiki_service.WebPathToUserTitle(webPath)
	return name
}

// WikiPageURLPath returns the URL path (relative to "/wiki/") of the wiki page the result file belongs to
func (r *codeSearchResult) WikiPageURLPath() string {
	webPath, err := wiki_service.GitPathToWebPath(r.Filename)
	if err != nil {
		return ""
	}
	return wiki_service.WebPathToURLPath(webPath)
}
