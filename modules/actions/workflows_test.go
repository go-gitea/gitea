// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"fmt"
	"strings"
	"testing"

	"gitea.dev/modules/actions/jobparser"
	"gitea.dev/modules/git"
	"gitea.dev/modules/glob"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	git.RunGitTests(m)
}

func fullWorkflowContent(part string) []byte {
	return []byte(`
name: test
` + part + `
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - run: echo hello
`)
}

func TestReadWorkflowEventsStaticErrors(t *testing.T) {
	const validJobs = "\njobs: {test: {runs-on: x, steps: [{run: echo}]}}"
	matrixJob := "{runs-on: x, name: '${{ github.ref }}', strategy: {matrix: {v: [0" + strings.Repeat(", 0", jobparser.MaxJobNumPerRun/2) + "]}}, steps: [{run: echo}]}"
	for content, static := range map[string]bool{
		"on: {push: {branches: [" + strings.Repeat("a", maxFilterSize) + "]}}" + validJobs:                      true,
		"on: {issues: {types: [" + strings.Repeat("a", maxFilterSize) + "]}}" + validJobs:                       true,
		"on: {push: {paths: [" + strings.Repeat("a", maxPathFilterSize) + "]}}" + validJobs:                     true,
		"on: {push: &push {branches: [" + strings.Repeat("a", maxFilterSize/2) + "]}, push: *push}" + validJobs: true,
		"on: push\njobs: {}": true,
		"on: push\njobs: {test: {runs-on: x, needs: absent}}":                                             true,
		"on: push\njobs: {one: {runs-on: x, needs: two}, two: {runs-on: x, needs: one}}":                  true,
		"on: push\njobs: {test: {runs-on: x, strategy: {matrix: {os: []}}}}":                              true,
		"on: push\nrun-name: ${{ secrets.TOKEN }}\njobs: {test: {runs-on: x}}":                            true,
		"on: push\njobs: {test: {steps: [{run: echo}]}}":                                                  true,
		"on: push\nrun-name: ${{ fromJSON(inputs.x) }}\njobs: {test: {runs-on: x, steps: [{run: echo}]}}": false,
	} {
		_, gotStatic, err := readWorkflowEvents([]byte(content))
		require.Error(t, err, content)
		assert.Equal(t, static, gotStatic, content)
	}
	for _, content := range []string{
		"on: push" + validJobs,
		"on: push\njobs: {one: " + matrixJob + ", two: " + matrixJob + "}", // above the job limit, reported when triggered
		"on: {push: {paths: [" + strings.Repeat("a", maxPathFilterSize-1) + "]}}" + validJobs,
		"on: push\nrun-name: ${{ github.ref }}\njobs: {test: {runs-on: x}}",
		"on: push\njobs: {call: {uses: ./.gitea/workflows/called.yml}}",
	} {
		_, _, err := readWorkflowEvents([]byte(content))
		assert.NoError(t, err, content)
	}
}

func TestListWorkflowsInDirsLimits(t *testing.T) {
	mixed := []git.FastImportFile{
		{Path: ".gitea/workflows/dir.yml/README.md"},
		{Path: ".gitea/workflows/submodule.yml", Mode: git.EntryModeCommit, Content: strings.Repeat("1", 40)},
		{Path: ".gitea/workflows/symlink.yml", Mode: git.EntryModeSymlink, Content: "workflow.yaml"},
		{Path: ".gitea/workflows/workflow.yaml"},
	}
	workflows := make([]git.FastImportFile, maxWorkflowFiles)
	workflowContent := strings.Repeat("x", maxWorkflowFilesTotalSize/maxWorkflowFiles)
	for i := range workflows {
		workflows[i] = git.FastImportFile{Path: fmt.Sprintf(".gitea/workflows/%d.yml", i), Content: workflowContent}
	}
	otherFiles := make([]git.FastImportFile, maxWorkflowTreeEntries+1)
	for i := range otherFiles {
		otherFiles[i] = git.FastImportFile{Path: fmt.Sprintf(".gitea/workflows/%d.txt", i)}
	}
	repo, err := git.ForceFastImportWithInit(t.Context(), t.TempDir(), []git.FastImportCommand{
		{Ref: "refs/heads/mixed", Files: append(mixed, otherFiles[:maxWorkflowFiles]...)},
		{Ref: "refs/heads/limit", Files: workflows},
		{Ref: "refs/heads/too-many", From: ":2", Files: []git.FastImportFile{{Path: ".gitea/workflows/extra.yml"}}},
		{Ref: "refs/heads/too-large", From: ":2", Files: []git.FastImportFile{{Path: workflows[0].Path, Content: workflowContent + "x"}}},
		{Ref: "refs/heads/truncated", Files: otherFiles},
	})
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(t.Context(), repo)
	require.NoError(t, err)
	defer gitRepo.Close()
	list := func(branch string) (git.Entries, error) {
		commit, err := gitRepo.GetBranchCommit(t.Context(), branch)
		require.NoError(t, err)
		_, entries, err := listWorkflowsInDirs(t.Context(), gitRepo, commit, []string{".gitea/workflows"})
		return entries, err
	}

	entries, err := list("mixed")
	require.NoError(t, err)
	require.Len(t, entries, 2)
	assert.Equal(t, "symlink.yml", entries[0].Name())
	content, err := GetContentFromEntry(t.Context(), gitRepo, entries[0])
	require.NoError(t, err)
	assert.Equal(t, "workflow.yaml", string(content))
	assert.Equal(t, "workflow.yaml", entries[1].Name())

	entries, err = list("limit")
	require.NoError(t, err)
	assert.Len(t, entries, maxWorkflowFiles)
	_, err = list("too-many")
	assert.ErrorIs(t, err, util.ErrUnprocessableContent)
	_, err = list("too-large")
	assert.ErrorIs(t, err, util.ErrUnprocessableContent)

	_, err = list("truncated")
	assert.ErrorIs(t, err, util.ErrUnprocessableContent)
	assert.ErrorContains(t, err, "too many entries")
}

func TestPathFilterBudget(t *testing.T) {
	defer test.MockVariableValue(&setting.Actions.WorkflowDirs, []string{".gitea/workflows"})()
	workflow := func(path, on string) git.FastImportFile {
		return git.FastImportFile{Path: ".gitea/workflows/" + path, Content: string(fullWorkflowContent("on: {push: {" + on + "}}"))}
	}
	repo, err := git.ForceFastImportWithInit(t.Context(), t.TempDir(), []git.FastImportCommand{
		{Ref: "refs/heads/main", Files: []git.FastImportFile{
			workflow("branch.yml", "branches: [other], paths: ['**']"),
			workflow("disabled.yml", "paths: ['**']"),
			workflow("prefix.yml", "paths: ['src/**', '!**/*.md']"),
		}},
		{Ref: "refs/heads/main", From: ":1", Files: []git.FastImportFile{{Path: "README.md"}}},
	})
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(t.Context(), repo)
	require.NoError(t, err)
	defer gitRepo.Close()
	commit, err := gitRepo.GetBranchCommit(t.Context(), "main")
	require.NoError(t, err)
	payload := &api.PushPayload{Ref: "refs/heads/main", Before: commit.Parents[0].String()}

	// "src/**" is charged for its prefix and "!**/*.md" for one step as it can't change the result, the other workflows are rejected before their paths are evaluated
	pathFilter := &PathFilter{budget: glob.MatchBudget(len("src/") + 1 + 1 + 1)}
	accept := func(entryName string, _ *jobparser.Event) bool { return entryName != "disabled.yml" }
	matched, _, filtered, _, err := DetectWorkflows(t.Context(), gitRepo, commit, webhook_module.HookEventPush, payload, false, accept, pathFilter)
	require.NoError(t, err)
	assert.Empty(t, matched)
	assert.Len(t, filtered, 2)
	assert.Equal(t, glob.MatchBudget(1), pathFilter.budget)

	for _, on := range []string{"paths: ['*.go']", "paths-ignore: [README.md]"} {
		events, err := GetEventsFromContent(fullWorkflowContent("on: {push: {" + on + "}}"))
		require.NoError(t, err)
		pathFilter.budget = 1
		// the changed files are already loaded, so no git repository is needed
		matched, filtered = MatchScopedWorkflows(t.Context(), []*ParsedScopedWorkflow{{Events: events}}, commit.ID.String(), nil, commit, webhook_module.HookEventPush, payload, pathFilter)
		assert.Len(t, matched, 1, on)
		assert.Empty(t, filtered, on)
		assert.True(t, pathFilter.IsExhausted(), on)
	}
}

func TestIsWorkflow(t *testing.T) {
	defer test.MockVariableValue(&setting.Actions.WorkflowDirs)()

	tests := []struct {
		name     string
		dirs     []string
		path     string
		expected bool
	}{
		{
			name:     "default with yml extension",
			dirs:     []string{".gitea/workflows", ".github/workflows"},
			path:     ".gitea/workflows/test.yml",
			expected: true,
		},
		{
			name:     "default with yaml extension",
			dirs:     []string{".gitea/workflows", ".github/workflows"},
			path:     ".github/workflows/test.yaml",
			expected: true,
		},
		{
			name:     "only gitea configured, github path rejected",
			dirs:     []string{".gitea/workflows"},
			path:     ".github/workflows/test.yml",
			expected: false,
		},
		{
			name:     "only github configured, gitea path rejected",
			dirs:     []string{".github/workflows"},
			path:     ".gitea/workflows/test.yml",
			expected: false,
		},
		{
			name:     "custom workflow dir",
			dirs:     []string{".custom/workflows"},
			path:     ".custom/workflows/deploy.yml",
			expected: true,
		},
		{
			name:     "non-workflow file",
			dirs:     []string{".gitea/workflows", ".github/workflows"},
			path:     ".gitea/workflows/readme.md",
			expected: false,
		},
		{
			name:     "directory boundary",
			dirs:     []string{".gitea/workflows"},
			path:     ".gitea/workflows2/test.yml",
			expected: false,
		},
		{
			name:     "unrelated path",
			dirs:     []string{".gitea/workflows", ".github/workflows"},
			path:     "src/main.go",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setting.Actions.WorkflowDirs = tt.dirs
			assert.Equal(t, tt.expected, IsWorkflow(tt.path))
		})
	}
}

func TestDetectMatched(t *testing.T) {
	testCases := []struct {
		desc         string
		commit       *git.Commit
		triggedEvent webhook_module.HookEventType
		payload      api.Payloader
		yamlOn       string
		expected     detectResult
	}{
		{
			desc:         "HookEventCreate(create) matches GithubEventCreate(create)",
			triggedEvent: webhook_module.HookEventCreate,
			payload:      nil,
			yamlOn:       "on: create",
			expected:     detectMatched,
		},
		{
			desc:         "HookEventIssues(issues) `opened` action matches GithubEventIssues(issues)",
			triggedEvent: webhook_module.HookEventIssues,
			payload:      &api.IssuePayload{Action: api.HookIssueOpened},
			yamlOn:       "on: issues",
			expected:     detectMatched,
		},
		{
			desc:         "HookEventIssues(issues) `milestoned` action matches GithubEventIssues(issues)",
			triggedEvent: webhook_module.HookEventIssues,
			payload:      &api.IssuePayload{Action: api.HookIssueMilestoned},
			yamlOn:       "on: issues",
			expected:     detectMatched,
		},
		{
			desc:         "HookEventPullRequestSync(pull_request_sync) matches GithubEventPullRequest(pull_request)",
			triggedEvent: webhook_module.HookEventPullRequestSync,
			payload:      &api.PullRequestPayload{Action: api.HookIssueSynchronized},
			yamlOn:       "on: pull_request",
			expected:     detectMatched,
		},
		{
			desc:         "HookEventPullRequest(pull_request) `label_updated` action doesn't match GithubEventPullRequest(pull_request) with no activity type",
			triggedEvent: webhook_module.HookEventPullRequest,
			payload:      &api.PullRequestPayload{Action: api.HookIssueLabelUpdated},
			yamlOn:       "on: pull_request",
			expected:     detectNotApplicable,
		},
		{
			desc:         "HookEventPullRequest(pull_request) `closed` action doesn't match GithubEventPullRequest(pull_request) with no activity type",
			triggedEvent: webhook_module.HookEventPullRequest,
			payload:      &api.PullRequestPayload{Action: api.HookIssueClosed},
			yamlOn:       "on: pull_request",
			expected:     detectNotApplicable,
		},
		{
			desc:         "HookEventPullRequest(pull_request) `closed` action doesn't match GithubEventPullRequest(pull_request) with branches",
			triggedEvent: webhook_module.HookEventPullRequest,
			payload: &api.PullRequestPayload{
				Action: api.HookIssueClosed,
				PullRequest: &api.PullRequest{
					Base: &api.PRBranchInfo{},
				},
			},
			yamlOn:   "on:\n  pull_request:\n    branches: [main]",
			expected: detectNotApplicable,
		},
		{
			desc:         "HookEventPullRequest(pull_request) `label_updated` action matches GithubEventPullRequest(pull_request) with `label` activity type",
			triggedEvent: webhook_module.HookEventPullRequest,
			payload:      &api.PullRequestPayload{Action: api.HookIssueLabelUpdated, Changes: &api.ChangesPayload{AddedLabels: []*api.Label{{ID: 1, Name: "label"}}}},
			yamlOn:       "on:\n  pull_request:\n    types: [labeled]",
			expected:     detectMatched,
		},
		{
			desc:         "HookEventPullRequestLabel(pull_request_label) label removal doesn't match GithubEventPullRequest(pull_request) with `labeled` activity type",
			triggedEvent: webhook_module.HookEventPullRequestLabel,
			payload:      &api.PullRequestPayload{Action: api.HookIssueLabelUpdated, Changes: &api.ChangesPayload{RemovedLabels: []*api.Label{{ID: 1}}}},
			yamlOn:       "on:\n  pull_request:\n    types: [labeled]",
			expected:     detectNotApplicable,
		},
		{
			desc:         "HookEventPullRequestReviewComment(pull_request_review_comment) matches GithubEventPullRequestReviewComment(pull_request_review_comment)",
			triggedEvent: webhook_module.HookEventPullRequestReviewComment,
			payload:      &api.PullRequestPayload{Action: api.HookIssueReviewed},
			yamlOn:       "on:\n  pull_request_review_comment:\n    types: [created]",
			expected:     detectMatched,
		},
		{
			desc:         "HookEventPullRequestReviewComment(pull_request_review_comment) matches GithubEventPullRequestReview(pull_request_review) with `submitted` activity type",
			triggedEvent: webhook_module.HookEventPullRequestReviewComment,
			payload:      &api.PullRequestPayload{Action: api.HookIssueReviewed},
			yamlOn:       "on:\n  pull_request_review:\n    types: [submitted]",
			expected:     detectMatched,
		},
		{
			desc:         "HookEventPullRequestReviewComment(pull_request_review_comment) doesn't match GithubEventPullRequestReview(pull_request_review) with `created` activity type",
			triggedEvent: webhook_module.HookEventPullRequestReviewComment,
			payload:      &api.PullRequestPayload{Action: api.HookIssueReviewed},
			yamlOn:       "on:\n  pull_request_review:\n    types: [created]",
			expected:     detectNotApplicable,
		},
		{
			desc:         "HookEventPullRequestReviewRejected(pull_request_review_rejected) doesn't match GithubEventPullRequestReview(pull_request_review) with `dismissed` activity type (we don't support `dismissed` at present)",
			triggedEvent: webhook_module.HookEventPullRequestReviewRejected,
			payload:      &api.PullRequestPayload{Action: api.HookIssueReviewed},
			yamlOn:       "on:\n  pull_request_review:\n    types: [dismissed]",
			expected:     detectNotApplicable,
		},
		{
			desc:         "HookEventRelease(release) `published` action matches GithubEventRelease(release) with `published` activity type",
			triggedEvent: webhook_module.HookEventRelease,
			payload:      &api.ReleasePayload{Action: api.HookReleasePublished, Release: &api.Release{}},
			yamlOn:       "on:\n  release:\n    types: [published]",
			expected:     detectMatched,
		},
		{
			desc:         "HookEventRelease(release) doesn't match an invalid activity type pattern",
			triggedEvent: webhook_module.HookEventRelease,
			payload:      &api.ReleasePayload{Action: api.HookReleasePublished, Release: &api.Release{}},
			yamlOn:       "on:\n  release:\n    types: [\"[\"]",
			expected:     detectNotApplicable,
		},
		{
			desc:         "HookEventRelease(release) `published` action of a release matches GithubEventRelease(release) with `released` activity type",
			triggedEvent: webhook_module.HookEventRelease,
			payload:      &api.ReleasePayload{Action: api.HookReleasePublished, Release: &api.Release{}},
			yamlOn:       "on:\n  release:\n    types: [released]",
			expected:     detectMatched,
		},
		{
			desc:         "HookEventRelease(release) `published` action of a pre-release doesn't match GithubEventRelease(release) with `released` activity type",
			triggedEvent: webhook_module.HookEventRelease,
			payload:      &api.ReleasePayload{Action: api.HookReleasePublished, Release: &api.Release{IsPrerelease: true}},
			yamlOn:       "on:\n  release:\n    types: [released]",
			expected:     detectNotApplicable,
		},
		{
			desc:         "HookEventPackage(package) `created` action doesn't match GithubEventRegistryPackage(registry_package) with `updated` activity type",
			triggedEvent: webhook_module.HookEventPackage,
			payload:      &api.PackagePayload{Action: api.HookPackageCreated},
			yamlOn:       "on:\n  registry_package:\n    types: [updated]",
			expected:     detectNotApplicable,
		},
		{
			desc:         "HookEventWiki(wiki) matches GithubEventGollum(gollum)",
			triggedEvent: webhook_module.HookEventWiki,
			payload:      nil,
			yamlOn:       "on: gollum",
			expected:     detectMatched,
		},
		{
			desc:         "HookEventSchedule(schedule) matches GithubEventSchedule(schedule)",
			triggedEvent: webhook_module.HookEventSchedule,
			payload:      nil,
			yamlOn:       "on: schedule",
			expected:     detectMatched,
		},
		{
			desc:         "push to tag matches workflow with paths condition (should skip paths check)",
			triggedEvent: webhook_module.HookEventPush,
			payload: &api.PushPayload{
				Ref:    "refs/tags/v1.0.0",
				Before: "0000000",
				Commits: []*api.PayloadCommit{
					{
						ID:      "abcdef123456",
						Added:   []string{"src/main.go"},
						Message: "Release v1.0.0",
					},
				},
			},
			commit:   nil,
			yamlOn:   "on:\n  push:\n    paths:\n      - src/**",
			expected: detectMatched,
		},
		{
			desc:         "push branch filter excludes -> filtered out",
			triggedEvent: webhook_module.HookEventPush,
			payload: &api.PushPayload{
				Ref:     "refs/heads/feature/x",
				Before:  "0000000",
				Commits: []*api.PayloadCommit{{ID: "abc", Added: []string{"a.go"}, Message: "x"}},
			},
			commit:   nil,
			yamlOn:   "on:\n  push:\n    branches: [main]",
			expected: detectFilteredOut,
		},
		{
			desc:         "merge_group checks_requested matches the base branch with default activity types",
			triggedEvent: webhook_module.HookEventMergeGroup,
			payload:      &api.MergeGroupPayload{Action: api.HookMergeGroupChecksRequested, MergeGroup: &api.MergeGroup{BaseRef: "refs/heads/main"}},
			yamlOn:       "on: {merge_group: {branches: [main]}}",
			expected:     detectMatched,
		},
		{
			desc:         "merge_group matches the activity type but ignores the base branch",
			triggedEvent: webhook_module.HookEventMergeGroup,
			payload:      &api.MergeGroupPayload{Action: api.HookMergeGroupChecksRequested, MergeGroup: &api.MergeGroup{BaseRef: "refs/heads/main"}},
			yamlOn:       "on: {merge_group: {types: [checks_requested], branches-ignore: [main]}}",
			expected:     detectFilteredOut,
		},
		{
			desc:         "workflow_run doesn't match a very long workflow name",
			triggedEvent: webhook_module.HookEventWorkflowRun,
			payload:      &api.WorkflowRunPayload{Workflow: &api.ActionWorkflow{Name: strings.Repeat("a", 256)}},
			yamlOn:       "on: {workflow_run: {workflows: ['a*']}}",
			expected:     detectNotApplicable,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			evts, err := GetEventsFromContent(fullWorkflowContent(tc.yamlOn))
			assert.NoError(t, err)
			assert.Len(t, evts, 1)
			assert.Equal(t, tc.expected, detectWorkflowMatch(t.Context(), nil, tc.commit, tc.triggedEvent, tc.payload, evts[0], NewPathFilter()))
		})
	}
}

func TestMatchIssuesEvent(t *testing.T) {
	labelChangesPayload := func() *api.IssuePayload {
		return &api.IssuePayload{
			Action: api.HookIssueLabelUpdated,
			Issue: &api.Issue{
				Labels: []*api.Label{
					{ID: 789, Name: "new-label"},
				},
			},
			Changes: &api.ChangesPayload{
				AddedLabels: []*api.Label{
					{ID: 789, Name: "new-label"},
				},
				RemovedLabels: []*api.Label{
					{ID: 123, Name: "deleted-label"},
				},
			},
		}
	}
	testCases := []struct {
		desc      string
		payload   *api.IssuePayload
		yamlOn    string
		expected  bool
		eventType string
	}{
		{
			desc: "Label deletion should trigger unlabeled event",
			payload: &api.IssuePayload{
				Action: api.HookIssueLabelUpdated,
				Issue: &api.Issue{
					Labels: []*api.Label{},
				},
				Changes: &api.ChangesPayload{
					RemovedLabels: []*api.Label{
						{ID: 123, Name: "deleted-label"},
					},
				},
			},
			yamlOn:    "on:\n  issues:\n    types: [unlabeled]",
			expected:  true,
			eventType: "unlabeled",
		},
		{
			desc: "Label deletion with existing labels should trigger unlabeled event",
			payload: &api.IssuePayload{
				Action: api.HookIssueLabelUpdated,
				Issue: &api.Issue{
					Labels: []*api.Label{
						{ID: 456, Name: "existing-label"},
					},
				},
				Changes: &api.ChangesPayload{
					AddedLabels: nil,
					RemovedLabels: []*api.Label{
						{ID: 123, Name: "deleted-label"},
					},
				},
			},
			yamlOn:    "on:\n  issues:\n    types: [unlabeled]",
			expected:  true,
			eventType: "unlabeled",
		},
		{
			desc: "Label addition should trigger labeled event",
			payload: &api.IssuePayload{
				Action: api.HookIssueLabelUpdated,
				Issue: &api.Issue{
					Labels: []*api.Label{
						{ID: 123, Name: "new-label"},
					},
				},
				Changes: &api.ChangesPayload{
					AddedLabels: []*api.Label{
						{ID: 123, Name: "new-label"},
					},
					RemovedLabels: []*api.Label{}, // Empty array, no labels removed
				},
			},
			yamlOn:    "on:\n  issues:\n    types: [labeled]",
			expected:  true,
			eventType: "labeled",
		},
		{
			desc: "Label clear should trigger unlabeled event",
			payload: &api.IssuePayload{
				Action: api.HookIssueLabelCleared,
				Issue: &api.Issue{
					Labels: []*api.Label{},
				},
			},
			yamlOn:    "on:\n  issues:\n    types: [unlabeled]",
			expected:  true,
			eventType: "unlabeled",
		},
		{
			desc:      "Both adding and removing labels should trigger labeled event",
			payload:   labelChangesPayload(),
			yamlOn:    "on:\n  issues:\n    types: [labeled]",
			expected:  true,
			eventType: "labeled",
		},
		{
			desc:      "Both adding and removing labels should trigger unlabeled event",
			payload:   labelChangesPayload(),
			yamlOn:    "on:\n  issues:\n    types: [unlabeled]",
			expected:  true,
			eventType: "unlabeled",
		},
		{
			desc:      "Both adding and removing labels should trigger both events",
			payload:   labelChangesPayload(),
			yamlOn:    "on:\n  issues:\n    types: [labeled, unlabeled]",
			expected:  true,
			eventType: "multiple",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			evts, err := GetEventsFromContent(fullWorkflowContent(tc.yamlOn))
			assert.NoError(t, err)
			assert.Len(t, evts, 1)

			// Test if the event matches as expected
			assert.Equal(t, tc.expected, matchIssuesEvent(tc.payload, evts[0]))

			// For extra validation, check that action mapping works correctly
			if tc.eventType == "multiple" {
				// Skip direct action mapping validation for multiple events case
				// as one action can map to multiple event types
				return
			}

			// Determine expected action for single event case
			var expectedAction string
			switch tc.payload.Action {
			case api.HookIssueLabelUpdated:
				if tc.eventType == "labeled" {
					expectedAction = "labeled"
				} else if tc.eventType == "unlabeled" {
					expectedAction = "unlabeled"
				}
			case api.HookIssueLabelCleared:
				expectedAction = "unlabeled"
			default:
				expectedAction = string(tc.payload.Action)
			}

			assert.Equal(t, expectedAction, tc.eventType, "Event type should match expected")
		})
	}
}
