// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"context"
	"slices"
	"strings"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/cachegroup"
	"gitea.dev/modules/commitstatus"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/services/gitdiff"
)

func toHeadCommitStatus(statuses []*git_model.CommitStatus) *commitstatus.CommitStatusState {
	combined := git_model.CalcCommitStatus(slices.DeleteFunc(statuses, git_model.IsWorkflowDispatchStatus))
	if combined == nil {
		return nil
	}
	return &combined.State
}

func toAPIAutoMerge(ctx context.Context, autoMerge *pull_model.AutoMerge) *api.PullRequestAutoMerge {
	commitTitle, commitMessage, _ := strings.Cut(autoMerge.Message, "\n\n")
	return &api.PullRequestAutoMerge{
		EnabledBy:     ToUser(ctx, autoMerge.Doer, nil),
		MergeMethod:   string(autoMerge.MergeStyle),
		CommitTitle:   commitTitle,
		CommitMessage: commitMessage,
	}
}

func doerRepoPermission(ctx context.Context, repo *repo_model.Repository, doer *user_model.User) access_model.Permission {
	repoPerm, err := cache.GetWithContextCache(ctx, cachegroup.RepoUserPermission, access_model.RepoUserPermissionCacheKey(repo.ID, doer),
		func(ctx context.Context, _key string) (access_model.Permission, error) {
			return access_model.GetDoerRepoPermission(ctx, repo, doer)
		},
	)
	if err != nil {
		log.Error("GetDoerRepoPermission[%d]: %v", repo.ID, err)
		repoPerm.AccessMode = perm.AccessModeNone
	}
	return repoPerm
}

// ToAPIPullRequest hides a head repository the doer cannot see
func ToAPIPullRequest(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User) *api.PullRequest {
	return toAPIPullRequest(ctx, pr, doer, false)
}

// ToPayloadPullRequest keeps the head repository regardless of the doer, for webhook and Actions payloads
func ToPayloadPullRequest(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User) *api.PullRequest {
	return toAPIPullRequest(ctx, pr, doer, true)
}

// toAPIPullRequest assumes following fields have been assigned with valid values:
// Required - Issue
// Optional - Merger
func toAPIPullRequest(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User, isPayload bool) *api.PullRequest {
	var (
		baseBranch string
		headBranch string
		baseCommit *git.Commit
		err        error
	)

	if err = pr.LoadIssue(ctx); err != nil {
		log.Error("pr.LoadIssue[%d]: %v", pr.ID, err)
		return nil
	}

	if err = pr.Issue.LoadRepo(ctx); err != nil {
		log.Error("pr.Issue.LoadRepo[%d]: %v", pr.ID, err)
		return nil
	}

	apiIssue := ToAPIIssue(ctx, doer, pr.Issue)
	if err := pr.LoadBaseRepo(ctx); err != nil {
		log.Error("GetRepositoryById[%d]: %v", pr.ID, err)
		return nil
	}

	if err := pr.LoadHeadRepo(ctx); err != nil {
		log.Error("GetRepositoryById[%d]: %v", pr.ID, err)
		return nil
	}

	repoUserPerm := doerRepoPermission(ctx, pr.BaseRepo, doer)

	apiPullRequest := &api.PullRequest{
		ID:             pr.ID,
		URL:            pr.Issue.HTMLURL(ctx),
		Index:          pr.Index,
		Poster:         apiIssue.Poster,
		Title:          apiIssue.Title,
		Body:           apiIssue.Body,
		Labels:         apiIssue.Labels,
		Milestone:      apiIssue.Milestone,
		Assignee:       apiIssue.Assignee,
		Assignees:      util.SliceNilAsEmpty(apiIssue.Assignees),
		State:          apiIssue.State,
		Draft:          pr.IsWorkInProgress(ctx),
		IsLocked:       apiIssue.IsLocked,
		Comments:       apiIssue.Comments,
		ReviewComments: pr.GetReviewCommentsCount(ctx),
		HTMLURL:        pr.Issue.HTMLURL(ctx),
		DiffURL:        pr.Issue.DiffURL(),
		PatchURL:       pr.Issue.PatchURL(),
		HasMerged:      pr.HasMerged,
		MergeBase:      pr.MergeBase,
		Mergeable:      pr.Mergeable(ctx),
		Deadline:       apiIssue.Deadline,
		Created:        pr.Issue.CreatedUnix.AsTimePtr(),
		Updated:        pr.Issue.UpdatedUnix.AsTimePtr(),
		PinOrder:       util.Iif(apiIssue.PinOrder == -1, 0, apiIssue.PinOrder),
		ContentVersion: apiIssue.ContentVersion,

		// output "[]" rather than null to align to github outputs
		RequestedReviewers:      []*api.User{},
		RequestedReviewersTeams: []*api.Team{},

		AllowMaintainerEdit: pr.AllowMaintainerEdit,

		Base: &api.PRBranchInfo{
			Name:       pr.BaseBranch,
			Ref:        pr.BaseBranch,
			RepoID:     pr.BaseRepoID,
			Repository: ToRepo(ctx, pr.BaseRepo, repoUserPerm),
		},
		Head: &api.PRBranchInfo{
			Name:   pr.HeadBranch,
			Ref:    pr.GetGitHeadRefName(),
			RepoID: -1,
		},
	}

	if err = pr.LoadRequestedReviewers(ctx); err != nil {
		log.Error("LoadRequestedReviewers[%d]: %v", pr.ID, err)
		return nil
	}
	if err = pr.LoadRequestedReviewersTeams(ctx); err != nil {
		log.Error("LoadRequestedReviewersTeams[%d]: %v", pr.ID, err)
		return nil
	}

	for _, reviewer := range pr.RequestedReviewers {
		apiPullRequest.RequestedReviewers = append(apiPullRequest.RequestedReviewers, ToUser(ctx, reviewer, nil))
	}

	for _, reviewerTeam := range pr.RequestedReviewersTeams {
		convertedTeam, err := ToTeam(ctx, reviewerTeam, true)
		if err != nil {
			log.Error("LoadRequestedReviewersTeams[%d]: %v", pr.ID, err)
			return nil
		}

		apiPullRequest.RequestedReviewersTeams = append(apiPullRequest.RequestedReviewersTeams, convertedTeam)
	}

	if pr.Issue.ClosedUnix != 0 {
		apiPullRequest.Closed = pr.Issue.ClosedUnix.AsTimePtr()
	}

	gitRepo, err := git.OpenRepositoryFromContext(ctx, pr.BaseRepo)
	if err != nil {
		log.Error("OpenRepository[%s]: %v", pr.BaseRepo.FullName(), err)
		return nil
	}
	defer gitRepo.Close()

	exist, err := git_model.IsBranchExist(ctx, pr.BaseRepoID, pr.BaseBranch)
	if err != nil {
		log.Error("GetBranch[%s]: %v", pr.BaseBranch, err)
		return nil
	}

	if exist {
		baseCommit, err = gitRepo.GetBranchCommit(ctx, pr.BaseBranch)
		if err != nil && !git.IsErrNotExist(err) {
			log.Error("GetCommit[%s]: %v", baseBranch, err)
			return nil
		}

		if err == nil {
			apiPullRequest.Base.Sha = baseCommit.ID.String()
		}
	}

	if pr.Flow == issues_model.PullRequestFlowAGit {
		apiPullRequest.Head.Sha, err = gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
		if err != nil && !git.IsErrNotExist(err) { // a migrated pull request may have no head
			log.Error("GetRefCommitID[%s]: %v", pr.GetGitHeadRefName(), err)
			return nil
		}
		apiPullRequest.Head.RepoID = pr.BaseRepoID
		apiPullRequest.Head.Repository = apiPullRequest.Base.Repository
		apiPullRequest.Head.Name = ""
	}

	if pr.HeadRepo != nil && pr.Flow == issues_model.PullRequestFlowGithub {
		var headRepoPerm access_model.Permission
		if pr.IsFromFork() {
			headRepoPerm = doerRepoPermission(ctx, pr.HeadRepo, doer)
		}

		// a hidden head repository is read from the base repository's PR ref
		headGitRepo := gitRepo
		exist = false
		if isPayload || pr.IsSameRepo() || headRepoPerm.HasAnyUnitAccessOrPublicAccess() {
			apiPullRequest.Head.RepoID = pr.HeadRepo.ID
			if pr.IsFromFork() { // not request-cached, a lingering cat-file would block deleting the fork on Windows
				apiPullRequest.Head.Repository = ToRepo(ctx, pr.HeadRepo, headRepoPerm)
				headGitRepo, err = git.OpenRepository(ctx, pr.HeadRepo)
				if err != nil {
					log.Error("OpenRepository[%s]: %v", pr.HeadRepo.FullName(), err)
					return nil
				}
				defer headGitRepo.Close()
			} else {
				apiPullRequest.Head.Repository = apiPullRequest.Base.Repository
			}

			exist, err = git_model.IsBranchExist(ctx, pr.HeadRepoID, pr.HeadBranch)
			if err != nil {
				log.Error("GetBranch[%s]: %v", pr.HeadBranch, err)
				return nil
			}
		}

		// Outer scope variables to be used in diff calculation
		var (
			startCommitID string
			endCommitID   string
		)

		if !exist {
			headCommitID, err := headGitRepo.GetRefCommitID(ctx, apiPullRequest.Head.Ref)
			if err != nil && !git.IsErrNotExist(err) {
				log.Error("GetCommit[%s]: %v", pr.HeadBranch, err)
				return nil
			}
			if err == nil {
				apiPullRequest.Head.Sha = headCommitID
				endCommitID = headCommitID
			}
		} else {
			commit, err := headGitRepo.GetBranchCommit(ctx, pr.HeadBranch)
			if err != nil && !git.IsErrNotExist(err) {
				log.Error("GetCommit[%s]: %v", headBranch, err)
				return nil
			}
			if err == nil {
				apiPullRequest.Head.Ref = pr.HeadBranch
				apiPullRequest.Head.Sha = commit.ID.String()
				endCommitID = commit.ID.String()
			}
		}

		// Calculate diff
		startCommitID = pr.MergeBase

		diffShortStats, err := gitdiff.GetDiffShortStat(ctx, gitRepo, &gitdiff.DiffCommonOptions{BeforeCommitID: startCommitID, AfterCommitID: endCommitID})
		if err != nil {
			log.Error("GetDiffShortStat: %v", err)
		} else {
			apiPullRequest.ChangedFiles = &diffShortStats.NumFiles
			apiPullRequest.Additions = &diffShortStats.TotalAddition
			apiPullRequest.Deletions = &diffShortStats.TotalDeletion
		}
	}

	if len(apiPullRequest.Head.Sha) == 0 && len(apiPullRequest.Head.Ref) != 0 {
		refs, err := gitRepo.GetRefsFiltered(ctx, apiPullRequest.Head.Ref)
		if err != nil {
			log.Error("GetRefsFiltered[%s]: %v", apiPullRequest.Head.Ref, err)
			return nil
		} else if len(refs) == 0 {
			log.Error("unable to resolve PR head ref")
		} else {
			apiPullRequest.Head.Sha = refs[0].Object.String()
		}
	}

	if apiPullRequest.Head.Sha != "" {
		statuses, err := git_model.GetLatestCommitStatus(ctx, pr.BaseRepoID, apiPullRequest.Head.Sha, db.ListOptionsAll)
		if err != nil {
			log.Error("GetLatestCommitStatus[%d, %s]: %v", pr.BaseRepoID, apiPullRequest.Head.Sha, err)
		} else {
			apiPullRequest.HeadCommitStatus = toHeadCommitStatus(statuses)
		}
	}

	if pr.HasMerged {
		apiPullRequest.Merged = pr.MergedUnix.AsTimePtr()
		apiPullRequest.MergedCommitID = &pr.MergedCommitID
		apiPullRequest.MergedBy = ToUser(ctx, pr.Merger, nil)
	} else if !pr.Issue.IsClosed {
		if scheduled, autoMerge, err := pull_model.GetScheduledMergeByPullID(ctx, pr.ID); err != nil {
			log.Error("GetScheduledMergeByPullID[%d]: %v", pr.ID, err)
		} else if scheduled {
			apiPullRequest.AutoMerge = toAPIAutoMerge(ctx, autoMerge)
		}
	}

	return apiPullRequest
}

func ToAPIPullRequests(ctx context.Context, baseRepo *repo_model.Repository, baseRepoPerm access_model.Permission, prs issues_model.PullRequestList, doer *user_model.User) ([]*api.PullRequest, error) {
	for _, pr := range prs {
		pr.BaseRepo = baseRepo
		if pr.BaseRepoID == pr.HeadRepoID {
			pr.HeadRepo = baseRepo
		}
	}

	// NOTE: load head repositories
	if err := prs.LoadRepositories(ctx); err != nil {
		return nil, err
	}
	issueList, err := prs.LoadIssues(ctx)
	if err != nil {
		return nil, err
	}

	if err := issueList.LoadLabels(ctx); err != nil {
		return nil, err
	}
	if err := issueList.LoadPosters(ctx); err != nil {
		return nil, err
	}
	if err := issueList.LoadAttachments(ctx); err != nil {
		return nil, err
	}
	if err := issueList.LoadMilestones(ctx); err != nil {
		return nil, err
	}
	if err := issueList.LoadAssignees(ctx); err != nil {
		return nil, err
	}
	if err = issueList.LoadPinOrder(ctx); err != nil {
		return nil, err
	}

	reviews, err := prs.LoadReviews(ctx)
	if err != nil {
		return nil, err
	}
	if err = reviews.LoadReviewers(ctx); err != nil {
		return nil, err
	}
	if err = reviews.LoadReviewersTeams(ctx); err != nil {
		return nil, err
	}

	reviewersMap := make(map[int64][]*user_model.User)
	reviewerTeamsMap := make(map[int64][]*organization.Team)
	for _, review := range reviews {
		if review.Reviewer != nil {
			reviewersMap[review.IssueID] = append(reviewersMap[review.IssueID], review.Reviewer)
		} else if review.ReviewerTeam != nil {
			reviewerTeamsMap[review.IssueID] = append(reviewerTeamsMap[review.IssueID], review.ReviewerTeam)
		}
	}

	mergers, err := user_model.GetUsersMapByIDs(ctx, container.FilterSlice(prs, func(pr *issues_model.PullRequest) (int64, bool) {
		return pr.MergerID, pr.HasMerged && pr.MergerID > 0
	}))
	if err != nil {
		return nil, err
	}

	reviewCounts, err := prs.LoadReviewCommentsCounts(ctx)
	if err != nil {
		return nil, err
	}

	gitRepo, err := git.OpenRepositoryFromContext(ctx, baseRepo)
	if err != nil {
		return nil, err
	}
	defer gitRepo.Close()

	apiRepo := ToRepo(ctx, baseRepo, baseRepoPerm)

	autoMerges, err := pull_model.GetScheduledMergeByPullIDs(ctx, container.FilterSlice(prs, func(pr *issues_model.PullRequest) (int64, bool) {
		return pr.ID, !pr.Issue.IsClosed
	}))
	if err != nil {
		return nil, err
	}

	baseBranchCache := make(map[string]*git_model.Branch)
	apiTeamCache := make(map[int64]*api.Team)
	apiPullRequests := make([]*api.PullRequest, 0, len(prs))
	for _, pr := range prs {
		apiIssue := ToAPIIssue(ctx, doer, pr.Issue)

		apiPullRequest := &api.PullRequest{
			ID:             pr.ID,
			URL:            pr.Issue.HTMLURL(ctx),
			Index:          pr.Index,
			Poster:         apiIssue.Poster,
			Title:          apiIssue.Title,
			Body:           apiIssue.Body,
			Labels:         apiIssue.Labels,
			Milestone:      apiIssue.Milestone,
			Assignee:       apiIssue.Assignee,
			Assignees:      apiIssue.Assignees,
			State:          apiIssue.State,
			Draft:          pr.IsWorkInProgress(ctx),
			IsLocked:       apiIssue.IsLocked,
			Comments:       apiIssue.Comments,
			ReviewComments: reviewCounts[pr.IssueID],
			HTMLURL:        pr.Issue.HTMLURL(ctx),
			DiffURL:        pr.Issue.DiffURL(),
			PatchURL:       pr.Issue.PatchURL(),
			HasMerged:      pr.HasMerged,
			MergeBase:      pr.MergeBase,
			Mergeable:      pr.Mergeable(ctx),
			Deadline:       apiIssue.Deadline,
			Created:        pr.Issue.CreatedUnix.AsTimePtr(),
			Updated:        pr.Issue.UpdatedUnix.AsTimePtr(),
			PinOrder:       util.Iif(apiIssue.PinOrder == -1, 0, apiIssue.PinOrder),
			ContentVersion: apiIssue.ContentVersion,

			AllowMaintainerEdit: pr.AllowMaintainerEdit,

			Base: &api.PRBranchInfo{
				Name:       pr.BaseBranch,
				Ref:        pr.BaseBranch,
				RepoID:     pr.BaseRepoID,
				Repository: apiRepo,
			},
			Head: &api.PRBranchInfo{
				Name:   pr.HeadBranch,
				Ref:    pr.GetGitHeadRefName(),
				RepoID: -1,
			},
		}

		pr.RequestedReviewers = reviewersMap[pr.IssueID]
		for _, reviewer := range pr.RequestedReviewers {
			apiPullRequest.RequestedReviewers = append(apiPullRequest.RequestedReviewers, ToUser(ctx, reviewer, nil))
		}

		pr.RequestedReviewersTeams = reviewerTeamsMap[pr.IssueID]
		for _, reviewerTeam := range pr.RequestedReviewersTeams {
			convertedTeam, ok := apiTeamCache[reviewerTeam.ID]
			if !ok {
				convertedTeam, err = ToTeam(ctx, reviewerTeam, true)
				if err != nil {
					log.Error("LoadRequestedReviewersTeams[%d]: %v", pr.ID, err)
					return nil, err
				}
				apiTeamCache[reviewerTeam.ID] = convertedTeam
			}

			apiPullRequest.RequestedReviewersTeams = append(apiPullRequest.RequestedReviewersTeams, convertedTeam)
		}

		if pr.Issue.ClosedUnix != 0 {
			apiPullRequest.Closed = pr.Issue.ClosedUnix.AsTimePtr()
		}

		baseBranch, ok := baseBranchCache[pr.BaseBranch]
		if !ok {
			baseBranch, err = git_model.GetBranchExisting(ctx, baseRepo.ID, pr.BaseBranch)
			if err == nil {
				baseBranchCache[pr.BaseBranch] = baseBranch
			} else if !git_model.IsErrBranchNotExist(err) {
				return nil, err
			}
		}
		if baseBranch != nil {
			apiPullRequest.Base.Sha = baseBranch.CommitID
		}
		if pr.HeadRepoID == pr.BaseRepoID {
			apiPullRequest.Head.Repository = apiPullRequest.Base.Repository
		}

		// pull request head branch, both repository and branch could not exist
		if pr.HeadRepo != nil && pr.HeadRepoID != pr.BaseRepoID {
			if headRepoPerm := doerRepoPermission(ctx, pr.HeadRepo, doer); headRepoPerm.HasAnyUnitAccessOrPublicAccess() {
				apiPullRequest.Head.Repository = ToRepo(ctx, pr.HeadRepo, headRepoPerm)
			}
		}
		if apiPullRequest.Head.Repository != nil {
			apiPullRequest.Head.RepoID = pr.HeadRepo.ID
		}
		if pr.IsAgitFlow() {
			apiPullRequest.Head.Name = ""
		} else if apiPullRequest.Head.Repository != nil {
			exist, err := git_model.IsBranchExist(ctx, pr.HeadRepo.ID, pr.HeadBranch)
			if err != nil {
				log.Error("IsBranchExist[%d]: %v", pr.HeadRepo.ID, err)
				return nil, err
			}
			if exist && pr.HeadBranch != "" {
				apiPullRequest.Head.Ref = pr.HeadBranch
			}
		}
		apiPullRequest.Head.Sha, err = gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
		if err != nil {
			log.Error("GetRefCommitID[%s]: %v", pr.GetGitHeadRefName(), err)
		}

		if len(apiPullRequest.Head.Sha) == 0 && len(apiPullRequest.Head.Ref) != 0 {
			refs, err := gitRepo.GetRefsFiltered(ctx, apiPullRequest.Head.Ref)
			if err != nil {
				log.Error("GetRefsFiltered[%s]: %v", apiPullRequest.Head.Ref, err)
				return nil, err
			} else if len(refs) == 0 {
				log.Error("unable to resolve PR head ref")
			} else {
				apiPullRequest.Head.Sha = refs[0].Object.String()
			}
		}

		if pr.HasMerged {
			apiPullRequest.Merged = pr.MergedUnix.AsTimePtr()
			apiPullRequest.MergedCommitID = &pr.MergedCommitID
			apiPullRequest.MergedBy = ToUser(ctx, user_model.GetPossibleUserFromMap(pr.MergerID, mergers), nil)
		} else if autoMerge := autoMerges[pr.ID]; autoMerge != nil {
			apiPullRequest.AutoMerge = toAPIAutoMerge(ctx, autoMerge)
		}

		// Do not provide "ChangeFiles/Additions/Deletions" for the PR list, because the "diff" is quite slow
		// If callers are interested in these values, they should do a separate request to get the PR details
		if apiPullRequest.ChangedFiles != nil || apiPullRequest.Additions != nil || apiPullRequest.Deletions != nil {
			setting.PanicInDevOrTesting("ChangedFiles/Additions/Deletions should not be set in PR list")
		}

		apiPullRequests = append(apiPullRequests, apiPullRequest)
	}

	headSHAs := container.FilterSlice(apiPullRequests, func(apiPullRequest *api.PullRequest) (string, bool) {
		return apiPullRequest.Head.Sha, apiPullRequest.Head.Sha != ""
	})
	if len(headSHAs) > 0 {
		statusMap, err := git_model.GetLatestCommitStatusForRepoCommitIDs(ctx, baseRepo.ID, headSHAs)
		if err != nil {
			return nil, err
		}
		for _, apiPullRequest := range apiPullRequests {
			apiPullRequest.HeadCommitStatus = toHeadCommitStatus(statusMap[apiPullRequest.Head.Sha])
		}
	}

	return apiPullRequests, nil
}
