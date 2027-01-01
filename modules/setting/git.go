// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"math/bits"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
)

// Git settings
var Git = struct {
	Path                 string
	HomePath             string
	DisableDiffHighlight bool

	MaxGitDiffLines               int
	MaxGitDiffLineCharacters      int
	MaxGitDiffFiles               int
	CommitsRangeSize              int // CommitsRangeSize the default commits range size
	BranchesRangeSize             int // BranchesRangeSize the default branches range size
	VerbosePush                   bool
	VerbosePushDelay              time.Duration
	GCArgs                        []string `ini:"GC_ARGS" delim:" "`
	PullRequestPushMessage        bool
	DisableCoreProtectNTFS        bool
	DisablePartialClone           bool
	EnablePartialCloneSparseOid   bool
	DiffRenameSimilarityThreshold string
	Timeout                       struct {
		Migrate int
		Mirror  int
		GC      int `ini:"GC"`
	} `ini:"git.timeout"`
}{
	DisableDiffHighlight:          false,
	MaxGitDiffLines:               1000,
	MaxGitDiffLineCharacters:      5000,
	MaxGitDiffFiles:               100,
	CommitsRangeSize:              50,
	BranchesRangeSize:             20,
	VerbosePush:                   true,
	VerbosePushDelay:              5 * time.Second,
	GCArgs:                        []string{},
	PullRequestPushMessage:        true,
	DisablePartialClone:           false,
	DiffRenameSimilarityThreshold: "50%",
	Timeout: struct {
		Migrate int
		Mirror  int
		GC      int `ini:"GC"`
	}{
		Migrate: 600,
		Mirror:  300,
		GC:      60,
	},
}

type GitConfigType struct {
	Options         map[string]string // git config key is case-insensitive, always use lower-case
	ShortHashLength int
}

func (c *GitConfigType) SetOption(key, val string) {
	c.Options[strings.ToLower(key)] = val
}

func (c *GitConfigType) GetOption(key string) string {
	return c.Options[strings.ToLower(key)]
}

var GitConfig = GitConfigType{
	Options:         make(map[string]string),
	ShortHashLength: 10,
}

func loadGitFrom(rootCfg ConfigProvider) {
	sec := rootCfg.Section("git")
	if err := sec.MapTo(&Git); err != nil {
		log.Fatal("Failed to map Git settings: %v", err)
	}
	if gcArgs := util.SliceRemoveAll(Git.GCArgs, "--auto"); len(gcArgs) != len(Git.GCArgs) {
		Git.GCArgs = gcArgs
		LogStartupProblem(1, log.WARN, "Ignoring --auto in [git] GC_ARGS, repository maintenance decides when git gc runs")
	}

	secGitConfig := rootCfg.Section("git.config")
	GitConfig.Options = make(map[string]string)
	GitConfig.SetOption("diff.algorithm", "histogram")
	GitConfig.SetOption("core.logAllRefUpdates", "true")
	GitConfig.SetOption("maintenance.auto", "false")
	GitConfig.SetOption("receive.autogc", "false")
	// git doesn't limit delta compression memory by default, follow Gitaly's limits
	GitConfig.SetOption("core.bigFileThreshold", "50m")
	GitConfig.SetOption("pack.threads", strconv.Itoa(max(1, bits.Len(uint(runtime.GOMAXPROCS(0)))-1))) // unlike NumCPU, respects container CPU limits
	GitConfig.SetOption("pack.windowMemory", "100m")                                                   // per thread

	for _, key := range secGitConfig.Keys() {
		GitConfig.SetOption(key.Name(), key.String())
	}

	Git.HomePath = sec.Key("HOME_PATH").MustString("home")
	if !filepath.IsAbs(Git.HomePath) {
		Git.HomePath = filepath.Join(AppDataPath, Git.HomePath)
	} else {
		Git.HomePath = filepath.Clean(Git.HomePath)
	}

	// validate for a integer percentage between 0% and 100%
	if !regexp.MustCompile(`^([0-9]|[1-9][0-9]|100)%$`).MatchString(Git.DiffRenameSimilarityThreshold) {
		log.Fatal("Invalid git.DIFF_RENAME_SIMILARITY_THRESHOLD: %s", Git.DiffRenameSimilarityThreshold)
	}
}
