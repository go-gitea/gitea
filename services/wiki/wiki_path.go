// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	"cmp"
	"context"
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

// Wiki paths use separate storage and URL encodings:
//   - Git filenames keep Unicode and safe ASCII unchanged.
//     Percent signs, unsafe ASCII characters, unsafe names (Windows device names and ".git")
//     are percent-escaped as needed.
//   - A title is always one segment: "a/b" becomes "a%2Fb.md". Directories
//     are supplied separately: directory "parent directory" and title "a/b"
//     become "parent directory/a%2Fb.md" and URL "parent-directory/a%2Fb".
//   - For example, "a%2fb" can resolve to "a%2fb.md", while "a/b" resolves to "b.md" inside directory "a"

var reservedWikiNames = []string{"_pages", "_new", "_edit", "raw"}

func TitleToGitPath(gitPath, title, ext string) (string, error) {
	if markup.DetectRendererTypeByFilename("foo"+ext) == nil {
		return "", util.NewInvalidArgumentErrorf("invalid file extension %q", ext)
	}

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

	full := gitPath
	if full != "" {
		full += "/"
	}
	full += b.String() + ext

	for s := range strings.SplitSeq(full, "/") {
		if slices.Contains(reservedWikiNames, s) || util.AsciiEqualFold(s, ".git") {
			return "", repo_model.ErrWikiReservedName{Title: s}
		}
	}
	return full, nil
}

func gitSegmentToTitle(s string, forPage bool) string {
	raw, err := url.PathUnescape(s)
	if err != nil {
		return s
	}
	if !forPage {
		return url.PathEscape(raw)
	}

	render, ext := markup.DetectRendererTypeByFilenameExtractExt(raw)
	if render == nil {
		return ""
	}
	raw = strings.TrimSuffix(raw, ext)
	raw = strings.TrimSuffix(raw, ".-") // legacy ".-" suffix for titles
	return raw
}

func titleToWebPath(wikiTitle string) string {
	wikiTitle = strings.ReplaceAll(wikiTitle, " ", "-")
	return url.PathEscape(wikiTitle)
}

func GitPathToWebPath(gp string) string {
	raw, err := url.PathUnescape(gp)
	if err != nil {
		raw = gp
	}
	return util.PathEscapeSegments(raw)
}

func joinPath(parent, child string) string {
	if parent == "" {
		return child
	}
	return parent + "/" + child
}

type MatchedGitParentDir struct {
	GitPath string
}

func MatchGitPaths(ctx *WikiContext, gitPath, webPath string) (entries []*EntryMeta, parentDirs []*MatchedGitParentDir, _ error) {
	gitRepo, commit, err := ctx.HeadCommit()
	if errors.Is(err, util.ErrNotExist) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}

	webPath = strings.Trim(webPath, "/")
	if webPath == "" {
		return []*EntryMeta{{GitPath: "", IsDir: true}}, nil, nil
	}

	webPathFields := strings.Split(webPath, "/")
	for i := range webPathFields {
		webPathFields[i], _ = url.PathUnescape(webPathFields[i])
	}

	tree, err := commit.SubTree(ctx, gitRepo, gitPath)
	if err != nil {
		err = util.Iif(errors.Is(err, util.ErrNotExist), nil, err)
		return nil, nil, err
	}

	err = matchGitDirPaths(ctx, gitRepo, tree, &entries, &parentDirs, gitPath, webPathFields)
	if err != nil {
		return nil, nil, err
	}

	decodedWebPath := strings.Join(webPathFields, "/")
	wikiEntryRank := func(entry *EntryMeta) int {
		subPath := strings.TrimPrefix(entry.GitPath, gitPath)
		subPath = strings.Trim(subPath, "/")
		if subPath == decodedWebPath {
			return -2
		}
		subPathDecoded, err := url.PathUnescape(subPath)
		if err == nil && subPathDecoded == decodedWebPath {
			return -1
		}
		if entry.IsPage {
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

func matchGitDirPaths(ctx context.Context, gitRepo *git.Repository, tree *git.Tree, matchedEntries *[]*EntryMeta, matchedParentDirs *[]*MatchedGitParentDir, parentGitPath string, webPathFields []string) error {
	subWebPathFields := webPathFields[1:]
	entries, err := tree.ListEntries(ctx, gitRepo)
	if err != nil {
		return err
	}

	matchedAny := false
	for i, entry := range entries {
		wp := titleToWebPath(gitSegmentToTitle(entry.Name(), i == len(webPathFields)-1 && !entry.IsDir()))
		if webPathFields[0] != wp {
			continue
		}
		matchedAny = true

		if len(subWebPathFields) == 0 {
			*matchedEntries = append(*matchedEntries, gitEntryToMeta(parentGitPath, entry))
			continue
		}

		subTree, err := tree.SubTree(ctx, gitRepo, entry.Name())
		if err != nil {
			return err
		}

		subParentGitPath := joinPath(parentGitPath, entry.Name())
		err = matchGitDirPaths(ctx, gitRepo, subTree, matchedEntries, matchedParentDirs, subParentGitPath, subWebPathFields)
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

func decodeRawName(s string) string {
	decoded, err := url.PathUnescape(s)
	if err != nil {
		return s
	}
	return decoded
}

func gitEntryToMeta(gitDir string, entry *git.TreeEntry) *EntryMeta {
	gitPath := joinPath(gitDir, entry.Name())
	var webTitle string
	var isPage bool
	if entry.IsDir() {
		webTitle = decodeRawName(entry.Name())
	} else {
		render, ext := markup.DetectRendererTypeByFilenameExtractExt(entry.Name())
		isPage = render != nil

		entryName := entry.Name()
		if isPage {
			entryName = strings.TrimSuffix(entryName, ext)
			entryName = strings.TrimSuffix(entryName, ".-") // legacy ".-" suffix for titles
		}
		webTitle = decodeRawName(entryName)
	}
	webLink := joinPath(GitPathToWebPath(gitDir), titleToWebPath(webTitle))
	return &EntryMeta{
		IsDir:    entry.IsDir(),
		IsPage:   isPage,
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
			matchedEntries = append(matchedEntries, entry)
		} else {
			isPage := markup.DetectRendererTypeByFilename(entry.Name()) != nil
			if isPage && opts.IncludePage {
				matchedEntries = append(matchedEntries, entry)
			} else if !isPage && opts.IncludeMisc {
				matchedEntries = append(matchedEntries, entry)
			}
		}
	}

	for _, entry := range matchedEntries {
		meta := gitEntryToMeta(gitDir, entry)
		if opts.ExcludeTitles.Contains(meta.WebTitle) {
			continue
		}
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

	meta := gitEntryToMeta(path.Dir(gitPath), gitEntry)
	meta.LastCommit, err = gitRepo.GetCommitByPath(ctx, gitPath)
	if err != nil {
		return nil, err
	}
	return meta, nil
}
