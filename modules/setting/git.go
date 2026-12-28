// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
)

// Git settings
var Git = struct {
	// The path of git executable. If empty, Gitea searches through the PATH environment.
	Path string

	// The HOME directory for Git, defaults to "{APP_DATA_PATH}/home"
	HomePath string `example:""`

	// Disables highlight of added and removed changes
	DisableDiffHighlight bool

	// Max number of lines allowed in a single file in diff view
	MaxGitDiffLines int

	// Max number of allowed characters in a line in diff view
	MaxGitDiffLineCharacters int

	// Max number of files shown in diff view
	MaxGitDiffFiles int

	// Default number of commits per page and maximum value of ?limit= on the commits page
	CommitsRangeSize int // CommitsRangeSize the default commits range size

	// Set the default branches range size
	BranchesRangeSize int // BranchesRangeSize the default branches range size

	// Arguments for command 'git gc', e.g. "--aggressive"
	// see more on http://git-scm.com/docs/git-gc/
	GCArgs []string `ini:"GC_ARGS" delim:" "`

	// Respond to pushes to a non-default branch with a URL for creating a Pull Request (if the repository has them enabled)
	PullRequestPushMessage bool

	// Print the progress of processing the references of a push
	VerbosePush bool

	// Only print the progress if processing takes longer than this
	VerbosePushDelay time.Duration

	// Set to true to forcibly set core.protectNTFS=false
	DisableCoreProtectNTFS bool

	// Disable the usage of using partial clones for git.
	DisablePartialClone bool

	// Allow the "sparse:oid" partial clone filter, which is CPU-intensive.
	EnablePartialCloneSparseOid bool

	// Set the similarity threshold passed to git commands via `--find-renames=<threshold>`.
	// Default is 50%, the same as git. Must be a integer percentage between 0% and 100%.
	DiffRenameSimilarityThreshold string
	Timeout                       struct {
		Migrate int
		Mirror  int
		GC      int `ini:"GC"`
	} `ini:"git.timeout"`
}{
	HomePath:                      "home",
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

var defaultGit = Git

func loadGitFrom(rootCfg ConfigProvider) {
	Git = defaultGit
	mustMapSetting(rootCfg, "git", &Git)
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

	for _, key := range secGitConfig.Keys() {
		GitConfig.SetOption(key.Name(), key.String())
	}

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
