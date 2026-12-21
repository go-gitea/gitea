// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"gitea.dev/modules/log"
)

// Indexer settings
var Indexer = struct {
	IssueType        string        `ini:"ISSUE_INDEXER_TYPE"`
	IssuePath        string        `ini:"ISSUE_INDEXER_PATH"`
	IssueConnStr     string        `ini:"ISSUE_INDEXER_CONN_STR"`
	IssueConnAuth    string        `ini:"-"`
	IssueIndexerName string        `ini:"ISSUE_INDEXER_NAME"`
	StartupTimeout   time.Duration `zero:"allowed"`

	RepoIndexerEnabled   bool
	RepoIndexerRepoTypes []string
	RepoType             string         `ini:"REPO_INDEXER_TYPE"`
	RepoPath             string         `ini:"REPO_INDEXER_PATH"`
	RepoConnStr          string         `ini:"REPO_INDEXER_CONN_STR"`
	RepoIndexerName      string         `ini:"REPO_INDEXER_NAME"`
	MaxIndexerFileSize   int64          `ini:"MAX_FILE_SIZE"`
	IncludePatterns      []*GlobMatcher `ini:"-"`
	ExcludePatterns      []*GlobMatcher `ini:"-"`
	ExcludeVendored      bool           `ini:"REPO_INDEXER_EXCLUDE_VENDORED"`

	TypeBleveMaxFuzzniess int `ini:"TYPE_BLEVE_MAX_FUZZINESS"`
}{
	IssueType:        "bleve",
	IssuePath:        "indexers/issues.bleve",
	IssueConnStr:     "",
	IssueConnAuth:    "",
	IssueIndexerName: "gitea_issues",
	StartupTimeout:   30 * time.Second,

	RepoIndexerEnabled:   false,
	RepoIndexerRepoTypes: []string{"sources", "forks", "mirrors", "templates"},
	RepoType:             "bleve",
	RepoPath:             "indexers/repos.bleve",
	RepoConnStr:          "",
	RepoIndexerName:      "gitea_codes",
	MaxIndexerFileSize:   1024 * 1024,
	ExcludeVendored:      true,
}

var defaultIndexer = Indexer

func loadIndexerFrom(rootCfg ConfigProvider) {
	Indexer = defaultIndexer
	Indexer.IssuePath = filepath.ToSlash(filepath.Join(AppDataPath, "indexers/issues.bleve"))
	Indexer.RepoPath = filepath.ToSlash(filepath.Join(AppDataPath, "indexers/repos.bleve"))
	mustMapSetting(rootCfg, "indexer", &Indexer)
	switch Indexer.IssueType {
	case "bleve":
		Indexer.IssueConnStr = ""
		if !filepath.IsAbs(Indexer.IssuePath) {
			Indexer.IssuePath = filepath.Join(AppWorkPath, Indexer.IssuePath)
		}
		Indexer.IssuePath = filepath.ToSlash(Indexer.IssuePath)
		checkOverlappedPath("[indexer].ISSUE_INDEXER_PATH", Indexer.IssuePath)
	case "meilisearch":
		u, err := url.Parse(Indexer.IssueConnStr)
		if err != nil {
			LogStartupProblem(1, log.WARN, "[indexer].ISSUE_INDEXER_CONN_STR is not a valid URL") // the error would contain the password
			u = &url.URL{}
		}
		Indexer.IssueConnAuth, _ = u.User.Password()
		u.User = nil
		Indexer.IssueConnStr = u.String()
	}

	if !filepath.IsAbs(Indexer.RepoPath) {
		Indexer.RepoPath = filepath.Join(AppWorkPath, Indexer.RepoPath)
	}
	Indexer.RepoPath = filepath.ToSlash(Indexer.RepoPath)

	var patterns struct {
		Include string `ini:"REPO_INDEXER_INCLUDE"`
		Exclude string `ini:"REPO_INDEXER_EXCLUDE"`
	}
	mustMapSetting(rootCfg, "indexer", &patterns)
	Indexer.IncludePatterns = IndexerGlobFromString(patterns.Include)
	Indexer.ExcludePatterns = IndexerGlobFromString(patterns.Exclude)
}

// IndexerGlobFromString parses a comma separated list of patterns and returns a glob.Glob slice suited for repo indexing
func IndexerGlobFromString(globstr string) []*GlobMatcher {
	extarr := make([]*GlobMatcher, 0, 10)
	for expr := range strings.SplitSeq(strings.ToLower(globstr), ",") {
		expr = strings.TrimSpace(expr)
		if expr != "" {
			if g, err := GlobMatcherCompile(expr, '.', '/'); err != nil {
				LogStartupProblem(1, log.WARN, "Invalid glob expression '%s' (skipped): %v", expr, err)
			} else {
				extarr = append(extarr, g)
			}
		}
	}
	return extarr
}
