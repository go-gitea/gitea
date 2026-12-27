// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package webhook

import (
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	webhook_model "gitea.dev/models/webhook"
	"gitea.dev/modules/git"
	"gitea.dev/modules/json"
	"gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	webhook_module "gitea.dev/modules/webhook"
	"gitea.dev/services/convert"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWebhookService(t *testing.T) {
	unittest.PrepareTestEnv(t)
	t.Run("GetSlackHook", testWebhookGetSlackHook)
	t.Run("PrepareWebhooks", testWebhookPrepare)
	t.Run("MergeGroup", testWebhookMergeGroup)
	t.Run("AssigneeChanges", testWebhookAssigneeChanges)
	t.Run("PullReviewDismiss", testWebhookPullReviewDismiss)
	t.Run("PrepareBranchFilterMatch", testWebhookPrepareBranchFilterMatch)
	t.Run("PrepareBranchFilterNoMatch", testWebhookPrepareBranchFilterNoMatch)
	t.Run("WebhookUserMail", testWebhookUserMail)
	t.Run("CheckBranchFilter", testWebhookCheckBranchFilter)
	t.Run("PrepareTestWebhookIgnoresGates", testPrepareTestWebhookIgnoresGates)
	t.Run("PushCommits", testWebhookPushCommits)
}

func testWebhookAssigneeChanges(t *testing.T) {
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	assignee := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	for _, c := range []struct {
		name      string
		issueID   int64
		eventType webhook_module.HookEventType
	}{
		{"issue", 1, webhook_module.HookEventIssueAssign},
		{"pull request", 2, webhook_module.HookEventPullRequestAssign},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, removed := range []bool{false, true} {
				issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: c.issueID})
				require.NoError(t, issue.LoadAttributes(t.Context()))
				hook := &webhook_model.Webhook{
					RepoID:      issue.RepoID,
					URL:         "http://localhost/gitea-webhook-test-assignee-changes",
					ContentType: webhook_model.ContentTypeJSON,
					Events:      `{"send_everything":true}`,
					IsActive:    true,
				}
				require.NoError(t, db.Insert(t.Context(), hook))

				(&webhookNotifier{}).IssueChangeAssignee(t.Context(), doer, issue, assignee, removed, nil)

				task := unittest.AssertExistsAndLoadBean(t, &webhook_model.HookTask{HookID: hook.ID, EventType: c.eventType})
				var payload struct {
					Action  api.HookIssueAction `json:"action"`
					Changes *api.ChangesPayload `json:"changes"`
				}
				require.NoError(t, json.Unmarshal([]byte(task.PayloadContent), &payload))
				require.NotNil(t, payload.Changes)
				if removed {
					assert.Equal(t, api.HookIssueUnassigned, payload.Action)
					assert.Empty(t, payload.Changes.AddedAssignees)
					require.Len(t, payload.Changes.RemovedAssignees, 1)
					assert.Equal(t, assignee.ID, payload.Changes.RemovedAssignees[0].ID)
				} else {
					assert.Equal(t, api.HookIssueAssigned, payload.Action)
					assert.Empty(t, payload.Changes.RemovedAssignees)
					require.Len(t, payload.Changes.AddedAssignees, 1)
					assert.Equal(t, assignee.ID, payload.Changes.AddedAssignees[0].ID)
				}
			}
		})
	}
}

func testWebhookPullReviewDismiss(t *testing.T) {
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	review := unittest.AssertExistsAndLoadBean(t, &issues_model.Review{ID: 1})
	require.NoError(t, review.LoadIssue(t.Context()))
	require.NoError(t, review.Issue.LoadRepo(t.Context()))
	hook := &webhook_model.Webhook{
		RepoID:      review.Issue.RepoID,
		URL:         "http://localhost/gitea-webhook-test-review-dismiss",
		ContentType: webhook_model.ContentTypeJSON,
		Events:      `{"choose_events":true,"events":{"pull_request_review":true}}`,
		IsActive:    true,
	}
	require.NoError(t, db.Insert(t.Context(), hook))

	(&webhookNotifier{}).PullReviewDismiss(t.Context(), doer, review, &issues_model.Comment{Content: "outdated"})

	task := unittest.AssertExistsAndLoadBean(t, &webhook_model.HookTask{HookID: hook.ID, EventType: webhook_module.HookEventPullRequestReviewDismissed})
	var payload api.PullRequestPayload
	require.NoError(t, json.Unmarshal([]byte(task.PayloadContent), &payload))
	assert.Equal(t, api.HookIssueReviewDismissed, payload.Action)
	assert.Equal(t, doer.ID, payload.Sender.ID)
	assert.Equal(t, review.ReviewerID, payload.RequestedReviewer.ID)
	assert.Equal(t, string(webhook_module.HookEventPullRequestReviewApproved), payload.Review.Type)
	assert.Equal(t, "outdated", payload.Review.Content)
}

func testWebhookGetSlackHook(t *testing.T) {
	w := &webhook_model.Webhook{
		Meta: `{"channel": "foo", "username": "username", "color": "blue"}`,
	}
	slackHook := GetSlackHook(w)
	assert.Equal(t, SlackMeta{
		Channel:  "foo",
		Username: "username",
		Color:    "blue",
	}, *slackHook)
}

func testWebhookPrepare(t *testing.T) {
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	hook := &webhook_model.Webhook{
		RepoID:      repo.ID,
		URL:         "http://localhost/gitea-webhook-test-prepare_webhooks",
		ContentType: webhook_model.ContentTypeJSON,
		Events:      `{"push_only":true}`,
		IsActive:    true,
	}
	require.NoError(t, db.Insert(t.Context(), hook))

	hookTask := &webhook_model.HookTask{HookID: hook.ID, EventType: webhook_module.HookEventPush}
	unittest.AssertNotExistsBean(t, hookTask)
	err := PrepareWebhooks(t.Context(), EventSource{Repository: repo}, webhook_module.HookEventPush, &api.PushPayload{Commits: []*api.PayloadCommit{{}}})
	require.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t, hookTask)
}

func testWebhookMergeGroup(t *testing.T) {
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	hook := &webhook_model.Webhook{RepoID: repo.ID, Type: webhook_module.GITEA, Events: `{"send_everything":true}`, IsActive: true}
	require.NoError(t, db.Insert(ctx, hook))
	headSHA, err := git.GetBranchCommitID(ctx, repo, repo.DefaultBranch)
	require.NoError(t, err)
	entry := &pull_model.MergeQueueEntry{BaseBranch: repo.DefaultBranch, GroupRef: "refs/heads/gitea-merge-queue/master/pr-1", GroupHeadSHA: headSHA}
	doer := repo.MustOwner(ctx)
	notifier := new(webhookNotifier)
	notifier.MergeGroupChanged(ctx, doer, repo, entry, api.HookMergeGroupChecksRequested, "")
	notifier.MergeGroupChanged(ctx, doer, repo, entry, api.HookMergeGroupDestroyed, "merged")

	tasks, err := hook.History(ctx, 1)
	require.NoError(t, err)
	require.Len(t, tasks, 5)
	for index, event := range []webhook_module.HookEventType{
		webhook_module.HookEventDelete, webhook_module.HookEventMergeGroup,
		webhook_module.HookEventMergeGroup, webhook_module.HookEventCreate, webhook_module.HookEventPush,
	} {
		assert.Equal(t, event, tasks[index].EventType)
	}
	var payload api.MergeGroupPayload
	require.NoError(t, json.Unmarshal([]byte(tasks[2].PayloadContent), &payload))
	assert.Equal(t, git.RefNameFromBranch(repo.DefaultBranch), getPayloadRef(&payload))
	require.NotNil(t, payload.MergeGroup.HeadCommit)
	assert.NotEmpty(t, payload.MergeGroup.HeadCommit.TreeID)
}

func testWebhookPrepareBranchFilterMatch(t *testing.T) {
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	hook := &webhook_model.Webhook{
		RepoID:      repo.ID,
		URL:         "http://localhost/gitea-webhook-test-branch_filter_match",
		ContentType: webhook_model.ContentTypeJSON,
		Events:      `{"push_only":true,"branch_filter":"{master,feature*}"}`,
		IsActive:    true,
	}
	require.NoError(t, db.Insert(t.Context(), hook))

	hookTask := &webhook_model.HookTask{HookID: hook.ID, EventType: webhook_module.HookEventPush}
	unittest.AssertNotExistsBean(t, hookTask)
	// this test also ensures that * doesn't handle / in any special way (like shell would)
	err := PrepareWebhooks(t.Context(), EventSource{Repository: repo}, webhook_module.HookEventPush, &api.PushPayload{Ref: "refs/heads/feature/7791", Commits: []*api.PayloadCommit{{}}})
	require.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t, hookTask)
}

func testWebhookPrepareBranchFilterNoMatch(t *testing.T) {
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	hook := &webhook_model.Webhook{
		RepoID:      repo.ID,
		URL:         "http://localhost/gitea-webhook-test-branch_filter_no_match",
		ContentType: webhook_model.ContentTypeJSON,
		Events:      `{"push_only":true,"branch_filter":"{master,feature*}"}`,
		IsActive:    true,
	}
	require.NoError(t, db.Insert(t.Context(), hook))

	hookTask := &webhook_model.HookTask{HookID: hook.ID, EventType: webhook_module.HookEventPush}
	unittest.AssertNotExistsBean(t, hookTask)
	err := PrepareWebhooks(t.Context(), EventSource{Repository: repo}, webhook_module.HookEventPush, &api.PushPayload{Ref: "refs/heads/fix_weird_bug"})
	require.NoError(t, err)
	unittest.AssertNotExistsBean(t, hookTask)
}

func testWebhookUserMail(t *testing.T) {
	defer test.MockVariableValue(&setting.Service.NoReplyAddress, "no-reply.com")()
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	assert.Equal(t, user.GetPlaceholderEmail(), convert.ToUser(t.Context(), user, nil).Email)
	assert.Equal(t, user.Email, convert.ToUser(t.Context(), user, user).Email)
}

func testWebhookCheckBranchFilter(t *testing.T) {
	cases := []struct {
		filter string
		ref    git.RefName
		match  bool
	}{
		{"", "any-ref", true},
		{"*", "any-ref", true},
		{"**", "any-ref", true},

		{"main", git.RefNameFromBranch("main"), true},
		{"main", git.RefNameFromTag("main"), false},

		{"feature/*", git.RefNameFromBranch("feature"), false},
		{"feature/*", git.RefNameFromBranch("feature/foo"), true},
		{"feature/*", git.RefNameFromTag("feature/foo"), false},

		{"{refs/heads/feature/*,refs/tags/release/*}", git.RefNameFromBranch("feature/foo"), true},
		{"{refs/heads/feature/*,refs/tags/release/*}", git.RefNameFromBranch("main"), false},
		{"{refs/heads/feature/*,refs/tags/release/*}", git.RefNameFromTag("release/bar"), true},
		{"{refs/heads/feature/*,refs/tags/release/*}", git.RefNameFromTag("dev"), false},
	}
	for _, v := range cases {
		assert.Equal(t, v.match, checkBranchFilter(v.filter, v.ref), "filter: %q ref: %q", v.filter, v.ref)
	}
}

func testPrepareTestWebhookIgnoresGates(t *testing.T) {
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	hook := &webhook_model.Webhook{
		RepoID:      repo.ID,
		URL:         "http://localhost/gitea-webhook-test-prepare_test_webhook",
		ContentType: webhook_model.ContentTypeJSON,
		IsActive:    true,
		HookEvent: &webhook_module.HookEvent{
			ChooseEvents: true,
			BranchFilter: "dev",
			HookEvents: webhook_module.HookEvents{
				webhook_module.HookEventWorkflowRun: true,
			},
		},
	}
	require.NoError(t, hook.UpdateEvent())
	require.NoError(t, db.Insert(t.Context(), hook))

	payload := &api.PushPayload{
		Ref:     "refs/heads/master",
		Commits: []*api.PayloadCommit{{}},
	}
	hookTask := &webhook_model.HookTask{HookID: hook.ID, EventType: webhook_module.HookEventPush}

	// Real deliveries stay gated: no push event + branch filter mismatch => nothing queued.
	unittest.AssertNotExistsBean(t, hookTask)
	require.NoError(t, PrepareWebhook(t.Context(), hook, webhook_module.HookEventPush, payload))
	unittest.AssertNotExistsBean(t, hookTask)

	// Manual test delivery always queues so the endpoint can be verified.
	require.NoError(t, PrepareTestWebhook(t.Context(), hook, webhook_module.HookEventPush, payload))
	unittest.AssertExistsAndLoadBean(t, hookTask)
}

func testWebhookPushCommits(t *testing.T) {
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 16})
	pusher := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	hook := &webhook_model.Webhook{
		RepoID:      repo.ID,
		URL:         "http://localhost/gitea-webhook-test-push-commits",
		ContentType: webhook_model.ContentTypeJSON,
		Events:      `{"push_only":true}`,
		IsActive:    true,
	}
	require.NoError(t, db.Insert(t.Context(), hook))

	pushCommits := repository.NewPushCommits()
	pushCommits.Len = 3
	pushCommits.Commits = []*repository.PushCommit{
		{
			Sha1:           "69554a6",
			CommitterEmail: "user2@example.com",
			CommitterName:  "User2",
			AuthorEmail:    "user2@example.com",
			AuthorName:     "User2",
			Message:        "not signed commit",
		},
		{
			Sha1:           "27566bd",
			CommitterEmail: "user2@example.com",
			CommitterName:  "User2",
			AuthorEmail:    "user2@example.com",
			AuthorName:     "User2",
			Message:        "good signed commit (with not yet validated email)",
		},
		{
			Sha1:           "5099b81",
			CommitterEmail: "user2@example.com",
			CommitterName:  "User2",
			AuthorEmail:    "user2@example.com",
			AuthorName:     "User2",
			Message:        "good signed commit",
		},
	}
	pushCommits.HeadCommit = pushCommits.Commits[0]

	opts := &repository.PushUpdateOptions{
		RefFullName: git.RefName("refs/heads/master"),
		OldCommitID: "5099b81",
		NewCommitID: "69554a6",
	}

	(&webhookNotifier{}).PushCommits(t.Context(), pusher, repo, opts, pushCommits)

	hookTask := unittest.AssertExistsAndLoadBean(t, &webhook_model.HookTask{HookID: hook.ID, EventType: webhook_module.HookEventPush})
	var payload api.PushPayload
	require.NoError(t, json.Unmarshal([]byte(hookTask.PayloadContent), &payload))
	assert.Equal(t, 3, payload.TotalCommits)
	assert.Len(t, payload.Commits, 3)
}
