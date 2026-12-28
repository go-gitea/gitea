// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"time"

	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
)

type uiNotification struct {
	// Control how often the notification endpoint is polled to update the notification
	// The timeout will increase to MAX_TIMEOUT in TIMEOUT_STEPs if the notification count is unchanged
	// Set MIN_TIMEOUT to -1 to turn off
	MinTimeout  time.Duration
	MaxTimeout  time.Duration
	TimeoutStep time.Duration
}

type uiSVG struct {
	// Whether to render SVG files as images. If SVG rendering is disabled, SVG files are displayed as text and cannot be embedded in markdown files as images.
	Enabled bool `ini:"ENABLE_RENDER"`
}

type uiCSV struct {
	// Maximum allowed file size in bytes to render CSV files as table. (Set to 0 for no limit).
	MaxFileSize int64

	// Maximum allowed rows to render CSV files. (Set to 0 for no limit)
	MaxRows int
}

type uiAdmin struct {
	// Number of users that are displayed on one page
	UserPagingNum int

	// Number of repos that are displayed on one page
	RepoPagingNum int

	// Number of notices that are displayed on one page
	NoticePagingNum int

	// Number of organizations that are displayed on one page
	OrgPagingNum int
}

type uiUser struct {
	// Number of repos that are displayed on one page
	RepoPagingNum int

	// Number of orgs that are displayed on profile page
	OrgPagingNum int
}

type uiMeta struct {
	Author      string
	Description string
	Keywords    string
}

// UI settings
//
// TODO: DefaultShowFullName is introduced by https://github.com/go-gitea/gitea/pull/6710
// But there are still many edge cases:
// * Many places still use "username", not respecting this setting
// * Many places use "Full Name" if it is not empty, cause inconsistent UI for users who have set their full name but some others don't
// * Even if DefaultShowFullName=false, many places still need to show the full name
// For most cases, either "username" or "username (Full Name)" should be used and are good enough.
// Only in very few cases (e.g.: unimportant lists, narrow layout), "username" or "Full Name" can be used.
var UI = struct {
	// Number of repositories that are displayed on one explore page
	ExplorePagingNum int

	// Number of issues that are displayed on one page
	IssuePagingNum int

	// Number of repositories that are displayed on one page of the search results
	RepoSearchPagingNum int

	// Number of members and teams that are displayed on one page of an organization
	MembersPagingNum int

	// Number of packages that are displayed on one page
	PackagesPagingNum int

	// Number of maximum commits displayed in one activity feed
	FeedMaxCommitNum int

	// Number of items that are displayed in home feed
	FeedPagingNum int

	// Number of items that are displayed in a single subsitemap
	SitemapPagingNum int

	// Number of maximum commits displayed in commit graph.
	GraphMaxCommitNum int

	// Number of line of codes shown for a code comment
	CodeCommentLines int

	// Max size of files to be displayed (default is 8MiB)
	MaxDisplayFileSize int64

	// Detect ambiguous unicode characters in file contents and show warnings on the UI
	AmbiguousUnicodeDetection bool

	// Whether the email of the user should be shown in the Explore Users page
	ShowUserEmail bool

	// Set the default theme for the Gitea install
	DefaultTheme string

	// All available themes. Allow users select personalized themes regardless of the value of `DEFAULT_THEME`.
	// Leave it empty to allow users to select any theme from "{CustomPath}/public/assets/css/theme-*.css"
	Themes []string

	// The icon theme for files (basic/material)
	FileIconTheme string `enum:"basic,material"`

	// The icon theme for folders (basic/material)
	FolderIconTheme string `enum:"basic,material"`

	// All available reactions users can choose on issues, pull requests and comments.
	// Values can be emoji alias (:smile:) or a unicode emoji.
	// For custom reactions, add a tightly cropped square image to public/assets/img/emoji/reaction_name.png
	Reactions []string

	// Reactions available for releases
	ReleaseReactions       []string
	ReactionsLookup        container.Set[string] `ini:"-"`
	ReleaseReactionsLookup container.Set[string] `ini:"-"`

	// Change the number of users that are displayed in reactions tooltip (triggered by mouse hover).
	ReactionMaxUserNum int

	// Additional Emojis not defined in the utf8 standard
	// By default we support gitea (:gitea:), to add more copy them to public/assets/img/emoji/emoji_name.png and add it to this config.
	// Dont mistake it for Reactions.
	CustomEmojis    []string
	CustomEmojisMap map[string]string `ini:"-"`

	// Comma separated list of enabled emojis, for example: smile, thumbsup, thumbsdown
	// Leave it empty to enable all emojis.
	EnabledEmojis    []string
	EnabledEmojisSet container.Set[string] `ini:"-"`

	// Whether the full name of the users should be shown where possible. If the full name isn't set, the username will be used.
	DefaultShowFullName bool
	Notification        uiNotification `ini:"ui.notification"`
	SVG                 uiSVG          `ini:"ui.svg"`
	CSV                 uiCSV          `ini:"ui.csv"`
	Admin               uiAdmin        `ini:"ui.admin"`
	User                uiUser         `ini:"ui.user"`
	Meta                uiMeta         `ini:"ui.meta"`

	// Whether to search within description at repository search on explore page.
	SearchRepoDescription bool

	// Whether to only show relevant repos on the explore page when no keyword is specified and default sorting is used.
	// A repo is considered irrelevant if it's a fork or if it has no metadata (no description, no icon, no topic).
	OnlyShowRelevantRepos bool // false by default for private/enterprise instances, many of their repositories have no "description/topic", users just want to search by name

	// Change the sort type of the explore pages.
	// Default is "recentupdate", but you also have "alphabetically", "reverselastlogin", "newest", "oldest".
	ExploreDefaultSort string `ini:"EXPLORE_PAGING_DEFAULT_SORT"`

	// The tense all timestamps should be rendered in. Possible values are `absolute` time (i.e. 1970-01-01, 11:59) and `mixed`.
	// `mixed` means most timestamps are rendered in relative time (i.e. 2 days ago).
	PreferredTimestampTense string
}{
	ExplorePagingNum:        20,
	SitemapPagingNum:        20,
	IssuePagingNum:          20,
	RepoSearchPagingNum:     20,
	MembersPagingNum:        20,
	FeedMaxCommitNum:        5,
	FeedPagingNum:           20,
	PackagesPagingNum:       20,
	GraphMaxCommitNum:       100,
	CodeCommentLines:        4,
	ReactionMaxUserNum:      10,
	MaxDisplayFileSize:      8388608,
	ShowUserEmail:           true,
	SearchRepoDescription:   true,
	DefaultTheme:            `gitea-auto`,
	FileIconTheme:           `material`,
	FolderIconTheme:         `basic`,
	Reactions:               []string{`+1`, `-1`, `laugh`, `hooray`, `confused`, `heart`, `rocket`, `eyes`},
	ReleaseReactions:        []string{`+1`, `laugh`, `hooray`, `heart`, `rocket`, `eyes`},
	CustomEmojis:            []string{`git`, `gitea`, `codeberg`, `gitlab`, `github`, `gogs`},
	CustomEmojisMap:         map[string]string{"git": ":git:", "gitea": ":gitea:", "codeberg": ":codeberg:", "gitlab": ":gitlab:", "github": ":github:", "gogs": ":gogs:"},
	ExploreDefaultSort:      "recentupdate",
	PreferredTimestampTense: "mixed",

	AmbiguousUnicodeDetection: true,

	Notification: uiNotification{
		MinTimeout:  10 * time.Second,
		TimeoutStep: 10 * time.Second,
		MaxTimeout:  60 * time.Second,
	},
	SVG: uiSVG{
		Enabled: true,
	},
	CSV: uiCSV{
		MaxFileSize: 524288,
		MaxRows:     2500,
	},
	Admin: uiAdmin{
		UserPagingNum:   50,
		RepoPagingNum:   50,
		NoticePagingNum: 25,
		OrgPagingNum:    50,
	},
	User: uiUser{
		RepoPagingNum: 15,
		OrgPagingNum:  15,
	},
	Meta: uiMeta{
		Author:      "Gitea - Git with a cup of tea",
		Description: "Gitea (Git with a cup of tea) is a painless self-hosted Git service written in Go",
		Keywords:    "go,git,self-hosted,gitea",
	},
}

var defaultUI = UI

func loadUIFrom(rootCfg ConfigProvider) {
	UI = defaultUI
	mustMapSetting(rootCfg, "ui", &UI)

	if UI.PreferredTimestampTense != "mixed" && UI.PreferredTimestampTense != "absolute" {
		log.Fatal("ui.PREFERRED_TIMESTAMP_TENSE must be either 'mixed' or 'absolute'")
	}

	UI.ReactionsLookup = container.SetOf(UI.Reactions...)
	UI.ReleaseReactionsLookup = container.SetOf(UI.ReleaseReactions...)

	UI.CustomEmojisMap = make(map[string]string)
	for _, emoji := range UI.CustomEmojis {
		UI.CustomEmojisMap[emoji] = ":" + emoji + ":"
	}
	UI.EnabledEmojisSet = container.SetOf(UI.EnabledEmojis...)
}
