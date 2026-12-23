// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	"strings"

	"gitea.dev/modules/git"
	"gitea.dev/modules/util"
)

// Legacy URLs and Git filenames (v1)
//   - "Home Page" => "/wiki/Home-Page" => "/.wiki.git/Home-Page.md"
//   - "100% Free" => "/wiki/100%25+Free" => "/.wiki.git/100%25 Free.md"
//   - "2000-01-02 meeting" => "/wiki/2000-01-02+meeting.-" => "/.wiki.git/2000-01-02 meeting.-.md"
//
// ========
//
// Current URLs (used by both formats) and Git filenames (v2):
//   - Git filenames keep Unicode and safe ASCII unchanged.
//     Percent signs, unsafe ASCII characters, unsafe names (Windows device names and ".git")
//     are percent-escaped as needed.
//   - A title is always one segment: "a/b" becomes "a%2Fb.md". Directories
//     are supplied separately: directory "parent directory" and title "a/b"
//     become "parent directory/a%2Fb.md" and URL "parent-directory/a%2Fb".
//
// Samples:
//   - "Home Page" => "/wiki/Home-Page" => "/.wiki.git/Home Page.md"
//   - "100% Free" => "/wiki/100%25-Free" => "/.wiki.git/100%25 Free.md"
//   - "2000-01-02 meeting" => "/wiki/2000-01-02-meeting" => "/.wiki.git/2000-01-02 meeting.md"
//   - should also match ["/wiki/2000-01-02+meeting", "/wiki/2000-01-02+meeting.-"] => ["/.wiki.git/2000-01-02 meeting.md", "/.wiki.git/2000-01-02 meeting.-.md"]
//
// The file name (path) in the git repo is the source of truth for a page's title.
// When a user visits a page, the web link will be used to find the git entries.
// If multiple git entries match the web link, a prompt will be shown to the user to show all the matching pages.
// The assumption is that there should not be too many conflicts in a real wiki repo,
// and it's fine to tolerate the mismatched pages caused by conflicting names (and users can fix them by renaming some pages).
//
// When a directory is visited, if it contains a "Home" page, it will be shown as the default page for that directory.
// Otherwise, a list of pages in that directory will be shown.
//
// Still not implemented yet (can be done in the future):
// - full API support
// - full directory management (e.g.: rename, move, delete)
// - better UI for directory listing and navigation (including page&dir name conflict handling)
// - at the moment, WebLink is used as much as possible for better user experience, to handle name conflicts better in the future:
//   - find the entries which have conflicting names
//   - if a page has a conflicting name, then use GitPath, otherwise use WebLink

type EntryMeta struct {
	IsDir   bool
	PageExt string

	WebTitle string // e.g.: "Discuss N/A"
	WebLink  string // e.g.: "parent-dir/Discuss-N%2FA"
	GitDir   string // e.g.: "parent dir"
	GitPath  string // e.g.: "parent dir/Discuss N%2FA.md"
	GitEntry *git.TreeEntry

	LastCommit *git.Commit
}

func (e *EntryMeta) IsPage() bool {
	return e.PageExt != ""
}

func (e *EntryMeta) WebDirLink() string {
	if e.IsDir {
		return e.WebLink
	}
	dir, _, found := strings.CutLast(e.WebLink, "/")
	return util.Iif(found, dir, "") // CutLast returns the whole string if there is no separator
}
