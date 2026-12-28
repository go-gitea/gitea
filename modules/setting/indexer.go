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
	// Issue indexer type, currently support: bleve, db, elasticsearch (also compatible with OpenSearch) or meilisearch default is bleve
	IssueType string `ini:"ISSUE_INDEXER_TYPE"`

	// Issue indexer storage path, available when ISSUE_INDEXER_TYPE is bleve
	// By default, it is set to "{APP_DATA_PATH}/indexers/issues.bleve". A relative path is interpreted as "{AppWorkPath}/{ISSUE_INDEXER_PATH}".
	IssuePath string `ini:"ISSUE_INDEXER_PATH" example:""`

	// Issue indexer connection string, available when ISSUE_INDEXER_TYPE is elasticsearch (e.g. http://elastic:password@localhost:9200) or meilisearch (e.g. http://:apikey@localhost:7700)
	IssueConnStr  string `ini:"ISSUE_INDEXER_CONN_STR"`
	IssueConnAuth string `ini:"-"`

	// Issue indexer name, available when ISSUE_INDEXER_TYPE is elasticsearch or meilisearch.
	IssueIndexerName string

	// Timeout the indexer if it takes longer than this to start.
	// Set to -1 to disable timeout.
	StartupTimeout time.Duration `zero:"allowed"`

	// repo indexer by default disabled, since it uses a lot of disk space
	RepoIndexerEnabled bool

	// repo indexer units, the items to index, could be `sources`, `forks`, `mirrors`, `templates` or any combination of them separated by a comma.
	// If empty then all of them are indexed. To disable the indexer fully, please see REPO_INDEXER_ENABLED.
	RepoIndexerRepoTypes []string

	// Code search engine type, could be `bleve` or `elasticsearch` (also compatible with OpenSearch).
	RepoType string `ini:"REPO_INDEXER_TYPE"`

	// Index file used for code search. available when `REPO_INDEXER_TYPE` is bleve
	// By default, it is set to "{APP_DATA_PATH}/indexers/repos.bleve". A relative path is interpreted as "{AppWorkPath}/{REPO_INDEXER_PATH}".
	RepoPath string `ini:"REPO_INDEXER_PATH" example:""`

	// Code indexer connection string, available when `REPO_INDEXER_TYPE` is elasticsearch. i.e. http://elastic:changeme@localhost:9200
	RepoConnStr string `ini:"REPO_INDEXER_CONN_STR"`

	// Code indexer name, available when `REPO_INDEXER_TYPE` is elasticsearch
	RepoIndexerName string

	// Exclude vendored files from the index
	ExcludeVendored    bool           `ini:"REPO_INDEXER_EXCLUDE_VENDORED"`
	MaxIndexerFileSize int64          `ini:"MAX_FILE_SIZE"`
	IncludePatterns    []*GlobMatcher `ini:"-"`
	ExcludePatterns    []*GlobMatcher `ini:"-"`

	// Bleve engine has performance problems with fuzzy search, so we limit the fuzziness to 0 by default to disable it.
	// If you'd like to enable it, you can set it to a value between 0 and 2.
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
		// A comma separated list of glob patterns (see https://github.com/gobwas/glob) to include
		// in the index; default is empty
		Include string `ini:"REPO_INDEXER_INCLUDE"`

		// A comma separated list of glob patterns to exclude from the index; default is empty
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
