// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/util"
)

const v1TitleDashMarker = ".-"

func (ctx *WikiContext) isFileTitleFormatV2() bool {
	return ctx.config.FileTitleFormat == "" || ctx.config.FileTitleFormat == "v2"
}

func validateWikiGitPath(gitPath, title string) error {
	// "/-" and "/raw" are reserved for special wiki pages, ".git" is reserved for git repository
	// so we don't want "/raw.md" or "/raw/foo.md" appear in the wiki
	firstField, _, hasDir := strings.Cut(gitPath, "/")
	if hasDir {
		if firstField == "-" || firstField == "raw" || util.AsciiEqualFold(firstField, ".git") {
			return repo_model.ErrWikiReservedName{Title: gitPath}
		}
		return nil
	}
	// no dir, so check the title instead of the gitPath, because the gitPath may have a file extension
	if title == "-" || title == "raw" || util.AsciiEqualFold(firstField, ".git") {
		return repo_model.ErrWikiReservedName{Title: title}
	}
	return nil
}

func (ctx *WikiContext) titleToGitPath(gitDir, title, ext string) (string, error) {
	if detectRenderablePageExt("foo"+ext) == "" {
		return "", util.NewInvalidArgumentErrorf("invalid file extension %q", ext)
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return "", util.NewInvalidArgumentErrorf("wiki title is empty")
	}

	stem := ctx.titleToGitSegment(title)
	gitPath := joinPath(gitDir, stem+ext)
	if err := validateWikiGitPath(gitPath, title); err != nil {
		return "", err
	}
	return gitPath, nil
}

func (ctx *WikiContext) titleToGitSegment(title string) string {
	if ctx.isFileTitleFormatV2() {
		return titleToGitSegmentV2(title)
	}
	return titleToGitSegmentV1(title)
}

func titleToWebPathV1(title string, forceDashMarker bool) string {
	if forceDashMarker || strings.Contains(title, "-") || strings.HasSuffix(title, ".md") {
		title += v1TitleDashMarker
	} else {
		title = strings.ReplaceAll(title, " ", "-")
	}
	return url.QueryEscape(title)
}

func titleToGitSegmentV1(title string) string {
	return strings.ReplaceAll(titleToWebPathV1(title, false), "+", " ")
}

func titleToWebPathV2(wikiTitle string) string {
	wikiTitle = strings.ReplaceAll(wikiTitle, " ", "-")
	return url.PathEscape(wikiTitle)
}

func titleToGitSegmentV2(title string) string {
	validator := util.PathNameValidator()
	unsafeName := util.AsciiEqualFold(title, ".git") || validator.InvalidNames.MatchString(title)
	var b strings.Builder
	safeEnd := len(strings.TrimRight(title, ". "))
	for i := 0; i < len(title); i++ {
		c := title[i]
		if c == '%' || c == 127 || validator.InvalidChars.MatchString(title[i:i+1]) ||
			(i >= safeEnd && (c == '.' || c == ' ')) ||
			(i == 0 && unsafeName) {
			const hex = "0123456789ABCDEF"
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		} else {
			b.WriteByte(c)
		}
	}

	return b.String()
}

func decodeGitPathSegmentV2(s string) string {
	ret, err := url.PathUnescape(s)
	if err != nil {
		return s
	}
	return ret
}

func (ctx *WikiContext) gitPageTitle(name, ext string) string {
	stem := name[:len(name)-len(ext)]
	// A trailing ".-" is reserved for legacy links, so v2 does not support titles ending in ".-" since it doesn't seem useful
	stem, hasDashMarker := strings.CutSuffix(stem, v1TitleDashMarker)

	if ctx.isFileTitleFormatV2() {
		return decodeGitPathSegmentV2(stem)
	}

	// legacy v1 format uses QueryUnescape to decode the title
	if !hasDashMarker {
		stem = strings.ReplaceAll(stem, "-", " ")
	}
	title, err := url.QueryUnescape(stem)
	if err != nil {
		title = stem
	}
	return title
}

func (ctx *WikiContext) gitDirectoryTitle(segment string) string {
	return ctx.gitPageTitle(segment, "")
}

func (ctx *WikiContext) gitDirectoryTitles(gitDir string) []string {
	segments := strings.Split(gitDir, "/")
	for i, segment := range segments {
		segments[i] = ctx.gitDirectoryTitle(segment)
	}
	return segments
}

func (ctx *WikiContext) WebDirectoryTitle(gitDir string) string {
	return strings.Join(ctx.gitDirectoryTitles(gitDir), " / ")
}

func (ctx *WikiContext) gitDirToWebPath(gitDir string) string {
	titles := ctx.gitDirectoryTitles(gitDir)
	for i, title := range titles {
		titles[i] = titleToWebPathV2(title)
	}
	return strings.Join(titles, "/")
}

func joinPath(parent, child string) string {
	if parent == "" || parent == "." {
		return child
	}
	return parent + "/" + child
}

type decodedWebPathSegment string

func decodeWebPath(webPath string) []decodedWebPathSegment {
	webPath = strings.Trim(webPath, "/")
	if webPath == "" {
		return nil
	}
	segments := strings.Split(webPath, "/")
	result := make([]decodedWebPathSegment, len(segments))
	for i, segment := range segments {
		segment = strings.TrimSuffix(segment, v1TitleDashMarker)
		raw, err := url.PathUnescape(segment)
		if err != nil {
			result[i] = decodedWebPathSegment(segment)
		} else {
			result[i] = decodedWebPathSegment(raw)
		}
	}
	return result
}

func joinWebPath(segments []decodedWebPathSegment) decodedWebPathSegment {
	if len(segments) == 0 {
		return ""
	}
	return decodedWebPathSegment(strings.Join(func() []string {
		s := make([]string, 0, len(segments))
		for _, segment := range segments {
			if segment != "" {
				s = append(s, string(segment))
			}
		}
		return s
	}(), "/"))
}

func matchesExactGitPath(gitPath string, webPathFields []decodedWebPathSegment) bool {
	if gitPath == "" {
		return len(webPathFields) == 0
	}
	return slices.EqualFunc(strings.Split(gitPath, "/"), webPathFields, func(gitSegment string, webSegment decodedWebPathSegment) bool {
		return gitSegment == string(webSegment)
	})
}

func (e *EntryMeta) MatchesExactGitPath(webPath string) bool {
	return matchesExactGitPath(e.GitPath, decodeWebPath(webPath))
}

func detectRenderablePageExt(name string) string {
	r, ext := markup.DetectRendererTypeByFileExt(name)
	if r == nil {
		return ""
	}
	renderOpts, hasOpts := markup.GetExternalRendererOptions(r)
	if hasOpts && renderOpts.DisplayInIframe {
		// if the rendered content is displayed in an iframe, it's not supported yet
		return ""
	}
	return ext
}

func (ctx *WikiContext) matchGitPathSegment(wps decodedWebPathSegment, entry *git.TreeEntry) bool {
	webTitle := string(wps)
	name := entry.Name()
	if webTitle == name {
		return true
	}

	var gitTitle string
	if entry.IsDir() {
		gitTitle = ctx.gitPageTitle(name, "")
	} else if ext := detectRenderablePageExt(name); ext != "" {
		gitTitle = ctx.gitPageTitle(name, ext)
	}

	if len(gitTitle) != len(webTitle) {
		return false
	}
	for i := 0; i < len(gitTitle); i++ {
		g, w := gitTitle[i], webTitle[i]
		if g == w {
			continue
		}
		// TODO: can count ambiguous chars and rank the match
		looselyMatch := w == '-' && g == ' ' || w == '+' && g == ' '
		if !looselyMatch {
			return false
		}
	}
	return true
}

// MatchedGitParentDir is designed for future use,
// we could show the user a list of parent directories when the target doesn't exist
type MatchedGitParentDir struct {
	GitPath string
}

func MatchGitPaths(ctx *WikiContext, gitPath, webPath string) (entries []*EntryMeta, parentDirs []*MatchedGitParentDir, _ error) {
	webPath = strings.Trim(webPath, "/")
	if webPath == "" {
		return []*EntryMeta{{GitPath: gitPath, IsDir: true}}, nil, nil
	}

	gitRepo, commit, err := ctx.HeadCommit()
	if errors.Is(err, util.ErrNotExist) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}

	tree, err := commit.SubTree(ctx, gitRepo, gitPath)
	if err != nil {
		err = util.Iif(errors.Is(err, util.ErrNotExist), nil, err)
		return nil, nil, err
	}

	webPathFields := decodeWebPath(webPath)
	err = ctx.matchGitDirPaths(gitRepo, tree, &entries, &parentDirs, gitPath, webPathFields)
	if err != nil {
		return nil, nil, err
	}

	wikiEntryRank := func(entry *EntryMeta) int {
		subPath := strings.TrimPrefix(entry.GitPath, joinPath(gitPath, ""))
		// Links to exact Git paths select a specific page even when its title link is ambiguous.
		if matchesExactGitPath(subPath, webPathFields) {
			return -2
		}
		if slices.Equal(decodeWebPath(subPath), webPathFields) {
			return -1
		}
		if entry.IsPage() {
			return 0
		} else if entry.IsDir {
			return 2
		}
		return 1
	}
	slices.SortStableFunc(entries, func(a, b *EntryMeta) int {
		return cmp.Compare(wikiEntryRank(a), wikiEntryRank(b))
	})
	return entries, parentDirs, nil
}

func (ctx *WikiContext) matchGitDirPaths(gitRepo *git.Repository, tree *git.Tree, matchedEntries *[]*EntryMeta, matchedParentDirs *[]*MatchedGitParentDir, parentGitPath string, webPathFields []decodedWebPathSegment) error {
	subWebPathFields := webPathFields[1:]
	entries, err := tree.ListEntries(ctx, gitRepo)
	if err != nil {
		return err
	}

	var tryFullWebPath decodedWebPathSegment
	if parentGitPath == "" && len(webPathFields) > 1 {
		tryFullWebPath = joinWebPath(webPathFields)
	}

	matchedAny := false
	for _, entry := range entries {
		if tryFullWebPath != "" {
			// to support legacy "/N/A" links matching "N%2FA.md" in the root directory, we try to match the full webPath against the entry name first
			if ctx.matchGitPathSegment(tryFullWebPath, entry) {
				matchedAny = true
				*matchedEntries = append(*matchedEntries, ctx.gitEntryToMeta(parentGitPath, entry))
				continue
			}
		}

		if len(subWebPathFields) > 0 && !entry.IsDir() {
			// non-empty webPathFields means we are looking for a sub-dir, so skip non-dir entries
			continue
		}

		if !ctx.matchGitPathSegment(webPathFields[0], entry) {
			// skip entries that do not match the current webPath segment
			continue
		}

		matchedAny = true

		if len(subWebPathFields) == 0 {
			*matchedEntries = append(*matchedEntries, ctx.gitEntryToMeta(parentGitPath, entry))
			continue // no more webPathFields to match, so we are done with this entry
		}

		subTree, err := tree.SubTree(ctx, gitRepo, entry.Name())
		if err != nil {
			return err
		}

		subParentGitPath := joinPath(parentGitPath, entry.Name())
		err = ctx.matchGitDirPaths(gitRepo, subTree, matchedEntries, matchedParentDirs, subParentGitPath, subWebPathFields)
		if err != nil {
			return err
		}
	}

	if !matchedAny {
		*matchedParentDirs = append(*matchedParentDirs, &MatchedGitParentDir{GitPath: parentGitPath})
	}
	return nil
}

type ListDirectoryOptions struct {
	IncludePage    bool
	IncludeDir     bool
	IncludeMisc    bool
	FillLastCommit bool
	ExcludeTitles  container.Set[string]
}

func (ctx *WikiContext) gitEntryToMeta(gitDir string, entry *git.TreeEntry) *EntryMeta {
	gitPath := joinPath(gitDir, entry.Name())
	var webTitle, pageExt string
	if entry.IsDir() {
		webTitle = ctx.gitPageTitle(entry.Name(), "")
	} else if pageExt = detectRenderablePageExt(entry.Name()); pageExt != "" {
		webTitle = ctx.gitPageTitle(entry.Name(), pageExt)
	} else {
		webTitle = decodeGitPathSegmentV2(entry.Name()) // list non-page files with their raw names
	}

	webLink := joinPath(ctx.gitDirToWebPath(gitDir), titleToWebPathV2(webTitle))
	return &EntryMeta{
		IsDir:    entry.IsDir(),
		PageExt:  pageExt,
		WebTitle: webTitle,
		WebLink:  webLink,
		GitDir:   gitDir,
		GitPath:  gitPath,
		GitEntry: entry,
	}
}

func ListDirectory(ctx *WikiContext, gitDir string, opts ListDirectoryOptions) (ret []*EntryMeta, _ error) {
	gitDir = util.Iif(gitDir == ".", "", gitDir)
	gitRepo, commit, err := ctx.HeadCommit()
	if errors.Is(err, util.ErrNotExist) {
		return ret, nil
	} else if err != nil {
		return nil, err
	}

	tree, err := commit.SubTree(ctx, gitRepo, gitDir)
	if err != nil {
		return nil, err
	}
	entries, err := tree.ListEntries(ctx, gitRepo)
	if err != nil {
		return nil, err
	}

	matchedEntries := make(git.Entries, 0, len(entries))
	for _, entry := range entries {
		if entry.IsSubModule() || entry.IsLink() {
			continue
		}
		if entry.IsDir() {
			if !opts.IncludeDir {
				continue
			}
		} else {
			isPage := detectRenderablePageExt(entry.Name()) != ""
			if !util.Iif(isPage, opts.IncludePage, opts.IncludeMisc) {
				continue
			}
		}

		meta := ctx.gitEntryToMeta(gitDir, entry)
		if opts.ExcludeTitles.Contains(meta.WebTitle) {
			continue
		}
		matchedEntries = append(matchedEntries, entry)
		ret = append(ret, meta)
	}

	if opts.FillLastCommit {
		commits, _, err := matchedEntries.GetCommitsInfo(ctx, 0, "", gitRepo, commit, gitDir)
		if err != nil {
			return nil, err
		}
		for i, info := range commits {
			if info.Commit == nil {
				return nil, fmt.Errorf("missing last commit for wiki page %q", info.Entry.Name())
			}
			ret[i].LastCommit = info.Commit
		}
	}
	return ret, nil
}

func GetEntryMetaWithLastCommit(ctx *WikiContext, gitPath string) (*EntryMeta, error) {
	gitRepo, commit, err := ctx.HeadCommit()
	if err != nil {
		return nil, err
	}

	gitEntry, err := commit.GetTreeEntryByPath(ctx, gitRepo, gitPath)
	if err != nil {
		return nil, err
	}

	gitDir, _ := path.Split(gitPath)
	meta := ctx.gitEntryToMeta(strings.TrimSuffix(gitDir, "/"), gitEntry)
	meta.LastCommit, err = commit.GetCommitByPath(ctx, gitRepo, gitPath)
	if err != nil {
		return nil, err
	}
	return meta, nil
}

// GetEntryMeta returns the meta of a git path, the last commit is not filled
func GetEntryMeta(ctx *WikiContext, gitPath string) (*EntryMeta, error) {
	gitRepo, commit, err := ctx.HeadCommit()
	if err != nil {
		return nil, err
	}
	gitEntry, err := commit.GetTreeEntryByPath(ctx, gitRepo, gitPath)
	if err != nil {
		return nil, err
	}
	gitDir, _ := path.Split(gitPath)
	return ctx.gitEntryToMeta(strings.TrimSuffix(gitDir, "/"), gitEntry), nil
}

// IsContentPage tells whether the git path is a renderable page other than the _Sidebar and _Footer
func (ctx *WikiContext) IsContentPage(gitPath string) bool {
	name := path.Base(gitPath)
	ext := detectRenderablePageExt(name)
	if ext == "" {
		return false
	}
	title := ctx.gitPageTitle(name, ext)
	return title != "_Sidebar" && title != "_Footer"
}

// GitPathToTitle returns the unescaped title of a page including its directories, e.g.: "parent dir / Discuss N/A"
func (ctx *WikiContext) GitPathToTitle(gitPath string) string {
	gitDir, name := path.Split(gitPath)
	title := ctx.gitPageTitle(name, detectRenderablePageExt(name))
	if gitDir == "" {
		return title
	}
	return ctx.WebDirectoryTitle(strings.TrimSuffix(gitDir, "/")) + " / " + title
}
