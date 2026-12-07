// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/commitstatus"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/json"
	"gitea.dev/modules/queue"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"
	"gitea.dev/services/mergequeue"
	pull_service "gitea.dev/services/pull"
	repo_service "gitea.dev/services/repository"
	commitstatus_service "gitea.dev/services/repository/commitstatus"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func waitForStackOperation(t *testing.T, id int64, settled ...string) *issues_model.StackOperation {
	t.Helper()
	require.NotEmpty(t, settled)
	var op *issues_model.StackOperation
	for range 20 {
		require.NoError(t, queue.GetManager().FlushAll(t.Context(), 15*time.Second))
		var err error
		op, err = issues_model.GetStackOperation(t.Context(), id)
		require.NoError(t, err)
		if slices.Contains(settled, op.State) {
			return op
		}
	}
	require.FailNow(t, "stack operation did not settle", "id=%d expected=%v state=%s error=%s", id, settled, op.State, op.LastError)
	return op
}

func TestNativeStackOrderedLanding(t *testing.T) {
	for _, style := range []repo_model.MergeStyle{repo_model.MergeStyleMerge, repo_model.MergeStyleSquash, repo_model.MergeStyleRebase} {
		t.Run(string(style), func(t *testing.T) {
			onGiteaRun(t, func(t *testing.T, _ *url.URL) {
				defer test.MockVariableValue(&setting.Repository.PullRequest.EnableStacks, true)()
				session := loginUser(t, "user2")
				actor := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
				repo, err := repo_service.CreateRepository(t.Context(), actor, actor, repo_service.CreateRepoOptions{
					Name: "ordered-stack-" + string(style), DefaultBranch: "master", AutoInit: true, Readme: "Default",
				})
				require.NoError(t, err)
				testCreateBranch(t, session, "user2", repo.Name, "branch/master", "release", http.StatusSeeOther)
				testEditFileToNewBranch(t, session, "user2", repo.Name, "release", "stack-lower", "README.md", "lower layer\n")
				testEditFileToNewBranch(t, session, "user2", repo.Name, "stack-lower", "stack-upper", "README.md", "lower layer\nupper layer\n")
				testPullCreate(t, session, "user2", repo.Name, true, "release", "stack-lower", "stack lower")
				testPullCreate(t, session, "user2", repo.Name, true, "stack-lower", "stack-upper", "stack upper")
				require.NoError(t, queue.GetManager().FlushAll(t.Context(), 10*time.Second))
				lower := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: repo.ID, HeadBranch: "stack-lower"})
				upper := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: repo.ID, HeadBranch: "stack-upper"})
				stack, err := pull_service.CreateStack(t.Context(), actor, repo, pull_service.CreateStackOptions{TrunkBranch: "release", PullRequestIDs: []int64{lower.ID, upper.ID}})
				require.NoError(t, err)
				token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
				req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/pulls/%d/merge", repo.FullName(), lower.Index), map[string]any{"do": string(style), "merge_when_checks_succeed": true, "merge_message_field": "preserve this message", "delete_branch_after_merge": true}).AddTokenAuth(token)
				response := MakeRequest(t, req, http.StatusUnprocessableEntity)
				assert.Contains(t, response.Body.String(), "Use Land on the stack page")
				operations, err := issues_model.GetStackOperations(t.Context(), stack.ID)
				require.NoError(t, err)
				assert.Empty(t, operations)

				require.ErrorIs(t, pull_service.Merge(t.Context(), upper.ID, actor, style, "", "", false), pull_service.ErrPullRequestStacked)
				if style == repo_model.MergeStyleMerge {
					rule := &git_model.ProtectedBranch{
						RepoID: repo.ID, RuleName: "release",
						ProtectedBranchConfig: git_model.ProtectedBranchConfig{RequireMergeQueue: true, MergeQueue: git_model.MergeQueueConfig{MergeMethod: repo_model.MergeStyleRebase}},
					}
					require.NoError(t, db.Insert(t.Context(), rule))
					_, err := pull_service.StartStackOperation(t.Context(), actor, pull_service.StackOperationOptions{StackID: stack.ID, ExpectedRevision: stack.Revision, Kind: "land", MergeStyle: style})
					require.ErrorContains(t, err, util.Iif(git.DefaultFeatures().SupportGitMergeTree, "cannot land stacks", "requires Git 2.40"))
					operations, err := issues_model.GetStackOperations(t.Context(), stack.ID)
					require.NoError(t, err)
					assert.Empty(t, operations)
					_, err = db.DeleteByID[git_model.ProtectedBranch](t.Context(), rule.ID)
					require.NoError(t, err)

					_, err = db.GetEngine(t.Context()).Insert(&git_model.ProtectedBranch{
						ProtectedBranchConfig: git_model.ProtectedBranchConfig{
							EnableStatusCheck:   true,
							StatusCheckContexts: []string{"stack-ci"},
						},
						RepoID: repo.ID, RuleName: "release",
					})
					require.NoError(t, err)
				}
				trunkBefore, err := git.GetFullCommitID(t.Context(), repo, "refs/heads/release")
				require.NoError(t, err)
				var op *issues_model.StackOperation
				if style == repo_model.MergeStyleSquash {
					entries, err := issues_model.GetStackEntries(t.Context(), stack.ID)
					require.NoError(t, err)
					layers := make([]map[string]any, 0, len(entries))
					for i, entry := range entries {
						pr := lower
						if i > 0 {
							pr = upper
						}
						layers = append(layers, map[string]any{"entry_id": entry.ID, "pull_id": entry.PullRequestID, "position": entry.Position, "head_branch": pr.HeadBranch, "expected_head": entry.HeadSHA, "old_parent": entry.OldParentSHA, "landing_base_sha": entry.OldParentSHA, "phase": "merging"})
					}
					journal, err := json.Marshal(map[string]any{"stage": "confirm", "layers": layers})
					require.NoError(t, err)
					// an interrupted landing of both layers that never reached the trunk
					op = &issues_model.StackOperation{StackID: stack.ID, ActorID: actor.ID, ExpectedRevision: stack.Revision, Kind: "land", MergeStyle: string(style), ThroughPosition: 2, State: "blocked", JournalJSON: string(journal)}
					require.NoError(t, issues_model.CreateStackOperation(t.Context(), op))
					require.NoError(t, pull_service.ResumeStackOperation(t.Context(), actor, op.ID))
				} else {
					through := 1
					if style == repo_model.MergeStyleRebase {
						through = 2
					}
					op, err = pull_service.StartStackOperation(t.Context(), actor, pull_service.StackOperationOptions{StackID: stack.ID, ExpectedRevision: stack.Revision, ThroughPosition: through, Kind: "land", MergeStyle: style})
					require.NoError(t, err)
				}
				if style == repo_model.MergeStyleMerge {
					op = waitForStackOperation(t, op.ID, "waiting", "completed", "blocked")
					require.Equal(t, "waiting", op.State, op.LastError)
					oldHead, err := git.GetFullCommitID(t.Context(), repo, "refs/heads/stack-lower")
					require.NoError(t, err)
					trunk, err := git.GetFullCommitID(t.Context(), repo, "refs/heads/release")
					require.NoError(t, err)
					advanced, _, err := gitcmd.NewCommand("commit-tree").AddDynamicArguments(trunk+"^{tree}").AddArguments("-p").AddDynamicArguments(trunk).AddArguments("-m", "trunk advanced while waiting").WithRepo(repo).WithEnv(append(os.Environ(), "GIT_AUTHOR_NAME=Stack Test", "GIT_AUTHOR_EMAIL=stack@example.com", "GIT_COMMITTER_NAME=Stack Test", "GIT_COMMITTER_EMAIL=stack@example.com")).RunStdString(t.Context())
					require.NoError(t, err)
					require.NoError(t, gitcmd.NewCommand("update-ref").AddDynamicArguments("refs/heads/release", strings.TrimSpace(advanced), trunk).WithRepo(repo).Run(t.Context()))
					require.NoError(t, commitstatus_service.CreateCommitStatus(t.Context(), repo, actor, oldHead, &git_model.CommitStatus{Context: "stack-ci", State: commitstatus.CommitStatusSuccess}))
					op = waitForStackOperation(t, op.ID, "waiting", "completed", "blocked")
					require.Equal(t, "waiting", op.State, op.LastError)
					newHead, err := git.GetFullCommitID(t.Context(), repo, "refs/heads/stack-lower")
					require.NoError(t, err)
					require.NotEqual(t, oldHead, newHead)
					assert.False(t, unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: lower.ID}).HasMerged)
					require.NoError(t, commitstatus_service.CreateCommitStatus(t.Context(), repo, actor, newHead, &git_model.CommitStatus{Context: "stack-ci", State: commitstatus.CommitStatusSuccess}))
				}
				op = waitForStackOperation(t, op.ID, "completed", "blocked")
				require.Equal(t, "completed", op.State, op.LastError)
				if style != repo_model.MergeStyleMerge {
					assert.Equal(t, 2, op.Completed, "both layers land in one push")
					count, _, err := gitcmd.NewCommand("rev-list", "--count").AddDynamicArguments(trunkBefore + "..refs/heads/release").WithRepo(repo).RunStdString(t.Context())
					require.NoError(t, err)
					assert.Equal(t, "2\n", count, "each layer lands as its own commit")
					assert.True(t, unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: upper.ID}).HasMerged)
				} else {
					lower = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: lower.ID})
					upper = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: upper.ID})
					assert.True(t, lower.HasMerged)
					assert.False(t, upper.HasMerged)
					assert.Equal(t, "release", upper.BaseBranch)
					trunk, err := git.GetFullCommitID(t.Context(), repo, "refs/heads/release")
					require.NoError(t, err)
					count, _, err := gitcmd.NewCommand("rev-list", "--count").AddDynamicArguments(trunk + "..refs/heads/stack-upper").WithRepo(repo).RunStdString(t.Context())
					require.NoError(t, err)
					assert.Equal(t, "1\n", count, "only the upper layer remains after landing the lower layer")
					stack, err = issues_model.GetStackByID(t.Context(), stack.ID)
					require.NoError(t, err)
					head, err := git.GetFullCommitID(t.Context(), repo, "refs/heads/stack-upper")
					require.NoError(t, err)
					require.NoError(t, commitstatus_service.CreateCommitStatus(t.Context(), repo, actor, head, &git_model.CommitStatus{Context: "stack-ci", State: commitstatus.CommitStatusSuccess}))
					op, err = pull_service.StartStackOperation(t.Context(), actor, pull_service.StackOperationOptions{StackID: stack.ID, ExpectedRevision: stack.Revision, ThroughPosition: 2, Kind: "land", MergeStyle: style})
					require.NoError(t, err)
					op = waitForStackOperation(t, op.ID, "completed", "blocked")
					require.Equal(t, "completed", op.State, op.LastError)
				}
				stack, err = issues_model.GetStackByID(t.Context(), stack.ID)
				require.NoError(t, err)
				assert.Equal(t, issues_model.StackStateComplete, stack.State)
				content, _, err := gitcmd.NewCommand("show").AddDynamicArguments("refs/heads/release:README.md").WithRepo(repo).RunStdString(t.Context())
				require.NoError(t, err)
				assert.Equal(t, "lower layer\nupper layer\n", content)
			})
		})
	}
}

func TestNativeStackLandingThroughMergeQueue(t *testing.T) {
	if !git.DefaultFeatures().SupportGitMergeTree {
		t.Skip("landing a stack through the merge queue requires Git 2.40")
	}
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		defer test.MockVariableValue(&setting.Repository.PullRequest.EnableStacks, true)()
		ctx := t.Context()
		session := loginUser(t, "user2")
		actor := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		repo, err := repo_service.CreateRepository(ctx, actor, actor, repo_service.CreateRepoOptions{
			Name: "queued-stack", DefaultBranch: "master", AutoInit: true, Readme: "Default",
		})
		require.NoError(t, err)
		testEditFileToNewBranch(t, session, "user2", repo.Name, "master", "stack-1", "README.md", "one\n")
		testEditFileToNewBranch(t, session, "user2", repo.Name, "stack-1", "stack-2", "README.md", "one\ntwo\n")
		testEditFileToNewBranch(t, session, "user2", repo.Name, "stack-2", "stack-3", "README.md", "one\ntwo revised\n")
		testCreateFile(t, session, "user2", repo.Name, "master", "ahead", "ahead.txt", "ahead\n")
		testPullCreate(t, session, "user2", repo.Name, true, "master", "stack-1", "stack one")
		testPullCreate(t, session, "user2", repo.Name, true, "stack-1", "stack-2", "stack two")
		testPullCreate(t, session, "user2", repo.Name, true, "stack-2", "stack-3", "stack three")
		testPullCreate(t, session, "user2", repo.Name, true, "master", "ahead", "ahead")
		require.NoError(t, queue.GetManager().FlushAll(ctx, 10*time.Second))
		pulls := make([]*issues_model.PullRequest, 3)
		for i := range pulls {
			pulls[i] = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: repo.ID, HeadBranch: fmt.Sprintf("stack-%d", i+1)})
		}
		ahead := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: repo.ID, HeadBranch: "ahead"})
		stack, err := pull_service.CreateStack(ctx, actor, repo, pull_service.CreateStackOptions{TrunkBranch: "master", Mode: issues_model.StackModeMerge, PullRequestIDs: []int64{pulls[0].ID, pulls[1].ID, pulls[2].ID}})
		require.NoError(t, err)
		require.NoError(t, db.Insert(ctx, &git_model.ProtectedBranch{RepoID: repo.ID, RuleName: "master", ProtectedBranchConfig: git_model.ProtectedBranchConfig{
			EnableStatusCheck: true, StatusCheckContexts: []string{"ci"}, RequireMergeQueue: true,
			MergeQueue: git_model.MergeQueueConfig{
				MergeMethod: repo_model.MergeStyleSquash, MaxEntriesToBuild: 5, MinEntriesToMerge: 1, MaxEntriesToMerge: 5,
				GroupingStrategy: git_model.MergeQueueGroupingAllGreen, CheckResponseTimeoutMinutes: 60,
			},
		}}))
		setCI := func(ref string) {
			sha, err := git.GetFullCommitID(ctx, repo, ref)
			require.NoError(t, err)
			require.NoError(t, commitstatus_service.CreateCommitStatus(ctx, repo, actor, sha, &git_model.CommitStatus{Context: "ci", State: commitstatus.CommitStatusSuccess}))
		}
		for _, pr := range pulls {
			setCI(pr.GetGitHeadRefName())
		}

		// another pull request ahead in the queue, whose file the stack's squashes must keep
		_, _, err = mergequeue.Enqueue(ctx, actor, ahead, false, "")
		require.NoError(t, err)
		op, err := pull_service.StartStackOperation(ctx, actor, pull_service.StackOperationOptions{StackID: stack.ID, ExpectedRevision: stack.Revision, ThroughPosition: 2, Kind: "land", MergeStyle: repo_model.MergeStyleSquash})
		require.NoError(t, err)
		op = waitForStackOperation(t, op.ID, "waiting", "blocked")
		require.Equal(t, "waiting", op.State, op.LastError)

		// removing any layer removes the whole landing; retry queues it again
		require.NoError(t, mergequeue.Dequeue(ctx, actor, access_model.Permission{}, pulls[0]))
		op = waitForStackOperation(t, op.ID, "blocked")
		assert.Contains(t, op.LastError, string(issues_model.MergeQueueRemovedByUser))
		unittest.AssertNotExistsBean(t, &pull_model.MergeQueueMember{PullID: pulls[1].ID})
		require.NoError(t, pull_service.ResumeStackOperation(ctx, actor, op.ID))
		op = waitForStackOperation(t, op.ID, "waiting", "blocked")
		require.Equal(t, "waiting", op.State, op.LastError)

		flushMergeQueue(t)
		entry, err := pull_model.GetMergeQueueEntryByStackOperation(ctx, op.ID)
		require.NoError(t, err)
		require.NotNil(t, entry)
		require.NotEmpty(t, entry.GroupHeadSHA)
		aheadEntry, err := pull_model.GetMergeQueueEntryByPullID(ctx, ahead.ID)
		require.NoError(t, err)
		assert.Equal(t, aheadEntry.GroupHeadSHA, entry.BaseSHA)
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadRepository)
		lower := DecodeJSON(t, MakeRequest(t, NewRequestf(t, "GET", "/api/v1/repos/user2/%s/pulls/%d/merge-queue", repo.Name, pulls[0].Index).AddTokenAuth(token), http.StatusOK), &api.MergeQueueEntry{})
		lowerHead, err := git.GetFullCommitID(ctx, repo, pulls[0].GetGitHeadRefName())
		require.NoError(t, err)
		assert.Equal(t, lowerHead, lower.HeadSHA)
		assert.Equal(t, entry.GroupHeadSHA, lower.MergeGroupHeadSHA)
		for _, ref := range []string{aheadEntry.GroupRef, entry.GroupRef} {
			setCI(ref)
		}
		op = waitForStackOperation(t, op.ID, "completed", "blocked")
		require.Equal(t, "completed", op.State, op.LastError)

		for _, pr := range pulls[:2] {
			unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pr.ID, HasMerged: true})
		}
		unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: ahead.ID, HasMerged: true})
		gitRepo, err := git.OpenRepository(ctx, repo)
		require.NoError(t, err)
		defer gitRepo.Close()
		readFile := func(ref, path string) string {
			commit, err := gitRepo.GetCommit(ctx, ref)
			require.NoError(t, err)
			content, err := commit.GetFileContent(ctx, gitRepo, path, 1024)
			require.NoError(t, err)
			return content
		}
		assert.Equal(t, "ahead\n", readFile("master", "ahead.txt"))
		assert.Equal(t, "one\ntwo\n", readFile("master", "README.md"))
		// the layer above was updated from the landed layer's head, keeping its edit of that layer's line
		assert.Equal(t, "one\ntwo revised\n", readFile("stack-3", "README.md"))
		assert.Equal(t, "ahead\n", readFile("stack-3", "ahead.txt"))
	})
}
