// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	"cmp"
	"context"
	"net/url"
	"path"
	"slices"
	"strings"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/public"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/services/convert"
)

// Wiki paths use separate storage and URL encodings:
//   - Git filenames keep Unicode and safe ASCII unchanged.
//     Percent signs, unsafe ASCII characters, unsafe names (Windows device names and ".git")
//     are percent-escaped as needed.
//   - A title is always one segment: "a/b" becomes "a%2Fb.md". Directories
//     are supplied separately: directory "parent directory" and title "a/b"
//     become "parent directory/a%2Fb.md" and URL "parent-directory/a%2Fb".
//   - WebPath contains URL-escaped segments separated by literal slashes.
//     Use PathEscapeSegments for links to Git filenames so storage escapes survive URL decoding.
//   - For example, "a%2fb" can resolve to "a%2fb.md", while "a/b" resolves to "b.md" inside directory "a"
//
// Resolution first lists all regular files recursively. An exact match between
// the decoded request segments and an unmodified Git filename takes precedence.
// Otherwise, compare normalized segments against filenames and their stems:
// decode percent escapes once, remove legacy ".-" suffixes, and treat spaces and
// hyphens equally, preserving case and segment boundaries. Prefer renderable pages,
// then text, other files, and images, with Git order breaking ties.
// Friendly page URLs omit the extension and legacy ".-" markers, and replace
// spaces with hyphens. Exact filename links retain their encoding and extension
// so users can select an ambiguous file, e.g. "a%20b.md" versus "a-b.md".
//
// New pages default to .md. Edit forms retain the exact original Git filename;
// saving uses the current storage encoding and preserves the original extension,
// removes the original file if present, and overwrites the destination if needed.
// Editing a title preserves its directory and treats slashes as title characters.
// The file extension selects the markup renderer, including Org mode for .org files.

type WebPath string

var reservedWikiNames = []string{"_pages", "_new", "_edit", "raw"}

func validateWebPath(name WebPath) error {
	for _, s := range WebPathSegments(name) {
		if slices.Contains(reservedWikiNames, s) {
			return repo_model.ErrWikiReservedName{Title: s}
		}
	}
	return nil
}

func unescapeSegment(s string) string {
	if decoded, err := url.PathUnescape(s); err == nil {
		return decoded
	}
	return s
}

func WebPathSegments(s WebPath) []string {
	segments := strings.Split(string(s), "/")
	for i := range segments {
		segments[i] = unescapeSegment(segments[i])
	}
	return segments
}

func escapeGitSegment(s string) string {
	validator := util.PathNameValidator()
	base, _, _ := strings.Cut(s, ".")
	unsafeName := strings.EqualFold(s, ".git") || validator.InvalidNames.MatchString(base)
	var b strings.Builder
	safeEnd := len(strings.TrimRight(s, ". "))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '%' || c == 127 || validator.InvalidChars.MatchString(s[i:i+1]) ||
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

func WebPathToGitPath(s WebPath) string {
	return PageGitPath(s, "")
}

// PageGitPath uses the original page's format when saving an edit.
func PageGitPath(name WebPath, oldFilename string) string {
	ext := path.Ext(oldFilename)
	if ext == "" {
		ext = ".md"
	}
	segments := WebPathSegments(name)
	segments[len(segments)-1] += ext
	for i := range segments {
		segments[i] = escapeGitSegment(segments[i])
	}
	return strings.Join(segments, "/")
}

func GitPathToWebPath(s string) (WebPath, error) {
	if markup.DetectRendererTypeByFilename(s) == nil {
		return "", repo_model.ErrWikiInvalidFileName{FileName: s}
	}
	return WebPath(util.PathEscapeSegments(s)), nil
}

// GitPathToPageName decodes storage escapes without turning an escaped slash into a directory.
func GitPathToPageName(filename string) WebPath {
	return gitPathToName(strings.TrimSuffix(filename, path.Ext(filename)))
}

func gitPathToName(filename string) WebPath {
	segments := strings.Split(filename, "/")
	for i := range segments {
		segments[i] = url.PathEscape(strings.TrimSuffix(unescapeSegment(segments[i]), ".-"))
	}
	return WebPath(strings.Join(segments, "/"))
}

func GitPathToUserTitle(filename string) (directory WebPath, title string) {
	name := GitPathToPageName(filename)
	return WebPath(path.Dir(string(name))), unescapeSegment(path.Base(string(name)))
}

func WebPathToURLPath(s WebPath) string {
	segments := WebPathSegments(s)
	for i := range segments {
		segments[i] = url.PathEscape(strings.ReplaceAll(strings.TrimSuffix(segments[i], ".-"), " ", "-"))
	}
	return strings.Join(segments, "/")
}

func GitPathToURLPath(filename string) string {
	return WebPathToURLPath(GitPathToPageName(filename))
}

func GitDirectoryToURLPath(directory string) string {
	return WebPathToURLPath(gitPathToName(directory))
}

func WebPathFromRequest(s string) WebPath { return WebPath(s) }

// UserTitleToWebPath appends one title segment to an escaped directory path.
func UserTitleToWebPath(directory WebPath, title string) WebPath {
	title = strings.TrimSpace(title)
	if title == "" || title == "." || title == ".." {
		title = "unnamed"
	}
	return WebPath(util.PathJoinRel(string(directory), url.PathEscape(title)))
}

func normalizedSegments(s string) []string {
	segments := strings.Split(s, "/")
	for i := range segments {
		segments[i] = strings.ReplaceAll(strings.TrimSuffix(unescapeSegment(segments[i]), ".-"), "-", " ")
	}
	return segments
}

// MatchFiles prefers an exact filename, then ranks normalized matches by file type.
func MatchFiles(files []string, name WebPath) []string {
	matches := matchPaths(files, name, true)
	slices.SortStableFunc(matches, func(a, b string) int {
		return cmp.Compare(wikiFileRank(a), wikiFileRank(b))
	})
	return matches
}

func matchPaths(files []string, name WebPath, matchStem bool) []string {
	requested := WebPathSegments(name)
	for _, file := range files {
		if slices.Equal(requested, strings.Split(file, "/")) {
			return []string{file}
		}
	}
	normalized := normalizedSegments(string(name))
	var matches []string
	for _, file := range files {
		stem := file
		if matchStem {
			stem = strings.TrimSuffix(file, path.Ext(file))
		}
		if slices.Equal(normalized, normalizedSegments(stem)) || slices.Equal(normalized, normalizedSegments(file)) {
			matches = append(matches, file)
		}
	}
	return matches
}

func wikiFileRank(filename string) int {
	mimeType := public.DetectWellKnownMimeType(path.Ext(filename))
	switch {
	case markup.DetectRendererTypeByFilename(filename) != nil:
		return 0
	case strings.HasPrefix(mimeType, "text/"):
		return 1
	case strings.HasPrefix(mimeType, "image/"):
		return 3
	default:
		return 2
	}
}

func ListFiles(ctx context.Context, repo *git.Repository, commit *git.Commit) (git.Entries, error) {
	entries, err := commit.Tree().ListEntriesRecursiveFast(ctx, repo)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(entries, func(entry *git.TreeEntry) bool { return !entry.IsRegular() }), nil
}

// ListDirectory resolves directory segments and lists their immediate children.
func ListDirectory(ctx context.Context, repo *git.Repository, commit *git.Commit, name WebPath) (git.Entries, string, error) {
	tree := commit.Tree()
	directory := ""
	for segment := range strings.SplitSeq(strings.Trim(string(name), "/"), "/") {
		if segment == "" {
			continue
		}
		entries, err := tree.ListEntries(ctx, repo)
		if err != nil {
			return nil, "", err
		}
		var directories []string
		for _, entry := range entries {
			if entry.IsDir() {
				directories = append(directories, entry.Name())
			}
		}
		matches := matchPaths(directories, WebPath(segment), false)
		if len(matches) == 0 {
			return nil, "", git.ErrNotExist{RelPath: string(name)}
		}
		directory = path.Join(directory, matches[0])
		tree, err = tree.SubTree(ctx, repo, matches[0])
		if err != nil {
			return nil, "", err
		}
	}
	entries, err := tree.ListEntries(ctx, repo)
	return entries, directory, err
}

func FindEntries(entries git.Entries, name WebPath) git.Entries {
	files := make([]string, len(entries))
	byName := make(map[string]*git.TreeEntry, len(entries))
	for i, entry := range entries {
		files[i] = entry.Name()
		byName[entry.Name()] = entry
	}
	var matches git.Entries
	for _, file := range MatchFiles(files, name) {
		matches = append(matches, byName[file])
	}
	return matches
}

// ToWikiPageMetaData converts meta information to a WikiPageMetaData
func ToWikiPageMetaData(wikiName WebPath, lastCommit *git.Commit, repo *repo_model.Repository) *api.WikiPageMetaData {
	filename := strings.Join(WebPathSegments(wikiName), "/")
	subURL := GitPathToURLPath(filename)
	// Preserve legacy API display names without changing editable titles.
	title := strings.TrimSuffix(path.Base(filename), path.Ext(filename))
	if !strings.HasSuffix(title, ".-") {
		title = strings.ReplaceAll(title, "-", " ")
	}
	title = unescapeSegment(strings.TrimSuffix(title, ".-"))
	return &api.WikiPageMetaData{
		Title:      title,
		HTMLURL:    repo.HTMLURL() + "/wiki/" + subURL,
		SubURL:     subURL,
		LastCommit: convert.ToWikiCommit(lastCommit),
	}
}
