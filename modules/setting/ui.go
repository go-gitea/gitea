// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"time"

	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
)

type uiNotification struct {
	MinTimeout  time.Duration
	MaxTimeout  time.Duration
	TimeoutStep time.Duration
}

type uiSVG struct {
	Enabled bool `ini:"ENABLE_RENDER"`
}

type uiCSV struct {
	MaxFileSize int64
	MaxRows     int
}

type uiAdmin struct {
	UserPagingNum   int
	RepoPagingNum   int
	NoticePagingNum int
	OrgPagingNum    int
}

type uiUser struct {
	RepoPagingNum int
	OrgPagingNum  int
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
var UI = withDefaults(struct {
	ExplorePagingNum          int
	IssuePagingNum            int
	RepoSearchPagingNum       int
	MembersPagingNum          int
	PackagesPagingNum         int
	FeedMaxCommitNum          int
	FeedPagingNum             int
	SitemapPagingNum          int
	GraphMaxCommitNum         int
	CodeCommentLines          int
	MaxDisplayFileSize        int64
	AmbiguousUnicodeDetection bool
	ShowUserEmail             bool
	DefaultTheme              string
	Themes                    []string
	FileIconTheme             string `enum:"basic,material"`
	FolderIconTheme           string `enum:"basic,material"`
	Reactions                 []string
	ReleaseReactions          []string
	ReactionsLookup           container.Set[string] `ini:"-"`
	ReleaseReactionsLookup    container.Set[string] `ini:"-"`
	ReactionMaxUserNum        int
	CustomEmojis              []string
	CustomEmojisMap           map[string]string `ini:"-"`
	EnabledEmojis             []string
	EnabledEmojisSet          container.Set[string] `ini:"-"`
	DefaultShowFullName       bool
	Notification              uiNotification `ini:"ui.notification"`
	SVG                       uiSVG          `ini:"ui.svg"`
	CSV                       uiCSV          `ini:"ui.csv"`
	Admin                     uiAdmin        `ini:"ui.admin"`
	User                      uiUser         `ini:"ui.user"`
	Meta                      uiMeta         `ini:"ui.meta"`
	SearchRepoDescription     bool
	OnlyShowRelevantRepos     bool   // false by default for private/enterprise instances, many of their repositories have no "description/topic", users just want to search by name
	ExploreDefaultSort        string `ini:"EXPLORE_PAGING_DEFAULT_SORT"`
	PreferredTimestampTense   string
}{
	CustomEmojisMap: map[string]string{"git": ":git:", "gitea": ":gitea:", "codeberg": ":codeberg:", "gitlab": ":gitlab:", "github": ":github:", "gogs": ":gogs:"},
}, "ui")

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
