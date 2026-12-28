// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gitea.dev/modules/log"
)

const (
	// some of the values are from GitHub defaults
	defaultMaxRerunAttempts       = 50
	defaultMaxConcurrentTaskPicks = 16
	defaultArtifactRetentionDays  = 90
	defaultLogRetentionDays       = 365
	defaultRunRetentionDays       = 400
)

// Actions settings
var (
	Actions = struct {
		// Enable/Disable actions capabilities
		Enabled    bool
		LogStorage *Storage `ini:"-"` // how the created logs should be stored

		// Default platform to get action plugins, `github` for `https://github.com`, `self` for the current Gitea instance.
		DefaultActionsURL defaultActionsURL `ini:"DEFAULT_ACTIONS_URL"`

		// Log compression type, `none` for no compression, `zstd` for zstd compression.
		// Other compression types like `gzip` are NOT supported, since seekable stream is required for log view.
		// It's always recommended to use compression when using local disk as log storage if CPU or memory is not a bottleneck.
		// And for object storage services like S3, which is billed for requests, it would cause extra 2 times of get requests for each log view.
		// But it will save storage space and network bandwidth, so it's still recommended to use compression.
		LogCompression  logCompression `ini:"LOG_COMPRESSION" example:"zstd"`
		ArtifactStorage *Storage       `ini:"-"` // how the created artifacts should be stored

		// Days to keep logs. Old logs will be deleted after this period. 0 means keep forever.
		LogRetentionDays int64 `ini:"LOG_RETENTION_DAYS"`

		// Days to keep artifacts. Old artifacts will be deleted after this period. 0 means keep forever.
		// Changes only apply to newly uploaded artifacts, existing ones keep the expiry stored when they were uploaded.
		// Workflows can request a shorter retention period, down to 1 day.
		ArtifactRetentionDays int64 `ini:"ARTIFACT_RETENTION_DAYS"`

		// Max artifact size in bytes that can be browsed or previewed in the web UI. Set to 0 to disable artifact previews, or -1 for no limit.
		ArtifactPreviewMaxSize int64 `ini:"ARTIFACT_PREVIEW_MAX_SIZE"`

		// Days to keep completed runs. Old runs and everything under them will be deleted after this period. 0 means keep forever.
		RunRetentionDays int64 `ini:"RUN_RETENTION_DAYS"`

		// Timeout to stop the task which have running status, but haven't been updated for a long time
		ZombieTaskTimeout time.Duration `ini:"ZOMBIE_TASK_TIMEOUT" zero:"allowed"`

		// Timeout to stop the tasks which have running status and continuous updates, but don't end for a long time
		EndlessTaskTimeout time.Duration `ini:"ENDLESS_TASK_TIMEOUT" zero:"allowed"`

		// Timeout to cancel the jobs which haven't started and haven't been updated for a long time
		AbandonedJobTimeout time.Duration `ini:"ABANDONED_JOB_TIMEOUT" zero:"allowed"`

		// Strings committers can place inside a commit message or PR title to skip executing the corresponding actions workflow
		SkipWorkflowStrings []string `ini:"SKIP_WORKFLOW_STRINGS"`

		// Comma-separated list of workflow directories, the first one to exist
		// in a repo is used to find Actions workflow files
		WorkflowDirs []string `ini:"WORKFLOW_DIRS"`

		// Comma-separated list of scoped workflow directories in a source repository, the first one to exist is used.
		// Files here are picked up only when the repo is registered as a scoped-workflow source; in any other repo they neither run repo-level nor scope-level.
		// Must not overlap with WORKFLOW_DIRS. Leave empty so no directory is scanned; no scoped workflows are found or run.
		ScopedWorkflowDirs []string `ini:"SCOPED_WORKFLOW_DIRS"`

		// Maximum number of attempts a single workflow run can have. Default value is 50.
		MaxRerunAttempts int64 `ini:"MAX_RERUN_ATTEMPTS"`

		// Maximum number of runners that may run the task-assignment query concurrently, per Gitea instance.
		// Caps this instance's DB load when many runners poll at once; excess runners retry on their next poll.
		// In a multi-instance deployment the cluster-wide limit is this value times the number of instances. Default value is 16.
		MaxConcurrentTaskPicks int `ini:"MAX_CONCURRENT_TASK_PICKS"`
	}{
		Enabled:                true,
		DefaultActionsURL:      defaultActionsURLGitHub,
		SkipWorkflowStrings:    []string{"[skip ci]", "[ci skip]", "[no ci]", "[skip actions]", "[actions skip]"},
		WorkflowDirs:           []string{".gitea/workflows", ".github/workflows"},
		ScopedWorkflowDirs:     []string{".gitea/scoped_workflows"},
		MaxRerunAttempts:       defaultMaxRerunAttempts,
		MaxConcurrentTaskPicks: defaultMaxConcurrentTaskPicks,
		ArtifactPreviewMaxSize: 10 * 1024 * 1024,
		LogRetentionDays:       defaultLogRetentionDays,
		ArtifactRetentionDays:  defaultArtifactRetentionDays,
		RunRetentionDays:       defaultRunRetentionDays,
		ZombieTaskTimeout:      10 * time.Minute,
		EndlessTaskTimeout:     3 * time.Hour,
		AbandonedJobTimeout:    24 * time.Hour,
	}
)

type defaultActionsURL string

func (url defaultActionsURL) URL() string {
	switch url {
	case defaultActionsURLGitHub:
		return "https://github.com"
	case defaultActionsURLSelf:
		return strings.TrimSuffix(AppURL, "/")
	default:
		// This should never happen, but just in case, use GitHub as fallback
		return "https://github.com"
	}
}

const (
	defaultActionsURLGitHub = "github" // https://github.com
	defaultActionsURLSelf   = "self"   // the root URL of the self-hosted Gitea instance
	// DefaultActionsURL only supports GitHub and the self-hosted Gitea.
	// It's intentionally not supported more, so please be cautious before adding more like "gitea" or "gitlab".
	// If you get some trouble with `uses: username/action_name@version` in your workflow,
	// please consider to use `uses: https://the_url_you_want_to_use/username/action_name@version` instead.
)

type logCompression string

func (c logCompression) IsValid() bool {
	return c.IsNone() || c.IsZstd()
}

func (c logCompression) IsNone() bool {
	return string(c) == "none"
}

func (c logCompression) IsZstd() bool {
	return c == "" || string(c) == "zstd"
}

var defaultActions = Actions

func loadActionsFrom(rootCfg ConfigProvider) error {
	Actions = defaultActions
	sec := rootCfg.Section("actions")
	sec.MapTo(&Actions)
	if !Actions.Enabled {
		Repository.DisabledRepoUnits = append(Repository.DisabledRepoUnits, "repo.actions")
	}

	if urls := string(Actions.DefaultActionsURL); urls != defaultActionsURLGitHub && urls != defaultActionsURLSelf {
		url, _, _ := strings.Cut(urls, ",")
		if strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "http://") {
			LogStartupProblem(1, log.ERROR, "[actions] DEFAULT_ACTIONS_URL does not support %q as custom URL any longer, fallback to %q",
				urls,
				defaultActionsURLGitHub,
			)
			Actions.DefaultActionsURL = defaultActionsURLGitHub
		} else {
			return fmt.Errorf("unsupported [actions] DEFAULT_ACTIONS_URL: %q", urls)
		}
	}

	// don't support to read configuration from [actions]
	var err error
	Actions.LogStorage, err = getStorage(rootCfg, "actions_log", "", nil)
	if err != nil {
		return err
	}

	actionsSec, _ := rootCfg.GetSection("actions.artifacts")

	Actions.ArtifactStorage, err = getStorage(rootCfg, "actions_artifacts", "", actionsSec)
	if err != nil {
		return err
	}

	if !Actions.LogCompression.IsValid() {
		return fmt.Errorf("invalid [actions] LOG_COMPRESSION: %q", Actions.LogCompression)
	}

	workflowDirs := normalizeWorkflowDirs(Actions.WorkflowDirs)
	if len(workflowDirs) == 0 {
		return errors.New("[actions] WORKFLOW_DIRS must contain at least one entry")
	}
	Actions.WorkflowDirs = workflowDirs

	if sec.HasKey("SCOPED_WORKFLOW_DIRS") { // MapTo keeps the default for an empty value
		Actions.ScopedWorkflowDirs = sec.Key("SCOPED_WORKFLOW_DIRS").Strings(",")
	}
	// SCOPED_WORKFLOW_DIRS may be empty (feature disabled), but it must not overlap with WORKFLOW_DIRS:
	// a scoped dir nested in (or equal to) a workflow dir would make the same file run both repo-level and scope-level.
	Actions.ScopedWorkflowDirs = normalizeWorkflowDirs(Actions.ScopedWorkflowDirs)
	for _, scopedDir := range Actions.ScopedWorkflowDirs {
		for _, workflowDir := range Actions.WorkflowDirs {
			if scopedDir == workflowDir ||
				strings.HasPrefix(scopedDir, workflowDir+"/") ||
				strings.HasPrefix(workflowDir, scopedDir+"/") {
				return fmt.Errorf("[actions] SCOPED_WORKFLOW_DIRS entry %q overlaps with WORKFLOW_DIRS entry %q", scopedDir, workflowDir)
			}
		}
	}

	return nil
}

// normalizeWorkflowDirs trims, normalizes separators and drops empty/trailing-slash entries.
func normalizeWorkflowDirs(dirs []string) []string {
	normalized := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		dir = strings.ReplaceAll(dir, `\`, `/`)
		dir = strings.TrimRight(dir, "/")
		normalized = append(normalized, dir)
	}
	return normalized
}
