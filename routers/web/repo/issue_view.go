// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"errors"
	"fmt"
	"html/template"
	"math/big"
	"net/http"
	"slices"
	"sort"
	"strconv"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	access_model "gitea.dev/models/perm/access"
	project_model "gitea.dev/models/project"
	pull_model "gitea.dev/models/pull"
	"gitea.dev/models/renderhelper"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/emoji"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/references"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web/middleware"
	asymkey_service "gitea.dev/services/asymkey"
	"gitea.dev/services/context"
	"gitea.dev/services/context/upload"
	issue_service "gitea.dev/services/issue"
	"gitea.dev/services/notifications"
	pull_service "gitea.dev/services/pull"
	repo_service "gitea.dev/services/repository"
	user_service "gitea.dev/services/user"
)

// roleDescriptor returns the role descriptor for a comment in/with the given repo, poster and issue
func roleDescriptor(ctx *context.Context, repo *repo_model.Repository, poster *user_model.User, permsCache map[int64]access_model.Permission, issue *issues_model.Issue, hasOriginalAuthor bool) (roleDesc issues_model.RoleDescriptor, err error) {
	if hasOriginalAuthor {
		// the poster is a migrated user, so no need to detect the role
		return roleDesc, nil
	}

	if poster.IsGhost() || !poster.IsIndividual() {
		return roleDesc, nil
	}

	roleDesc.IsPoster = issue.IsPoster(poster.ID) // check whether the comment's poster is the issue's poster

	// Guess the role of the poster in the repo by permission
	perm, hasPermCache := permsCache[poster.ID]
	if !hasPermCache {
		perm, err = access_model.GetIndividualUserRepoPermission(ctx, repo, poster)
		if err != nil {
			return roleDesc, err
		}
	}
	if permsCache != nil {
		permsCache[poster.ID] = perm
	}

	// Check if the poster is owner of the repo.
	if perm.IsOwner() {
		// If the poster isn't a site admin, then is must be the repo's owner
		if !poster.IsAdmin {
			roleDesc.RoleInRepo = issues_model.RoleRepoOwner
			return roleDesc, nil
		}
		// Otherwise (poster is site admin), check if poster is the real repo admin.
		if access_model.IsUserRealRepoAdmin(ctx, repo, poster) {
			roleDesc.RoleInRepo = issues_model.RoleRepoOwner
			return roleDesc, nil
		}
	}

	// If repo is organization, check Member role
	if err = repo.LoadOwner(ctx); err != nil {
		return roleDesc, err
	}
	if repo.Owner.IsOrganization() {
		if isMember, err := organization.IsOrganizationMember(ctx, repo.Owner.ID, poster.ID); err != nil {
			return roleDesc, err
		} else if isMember {
			roleDesc.RoleInRepo = issues_model.RoleRepoMember
			return roleDesc, nil
		}
	}

	// If the poster is the collaborator of the repo
	if isCollaborator, err := repo_model.IsCollaborator(ctx, repo.ID, poster.ID); err != nil {
		return roleDesc, err
	} else if isCollaborator {
		roleDesc.RoleInRepo = issues_model.RoleRepoCollaborator
		return roleDesc, nil
	}

	hasMergedPR, err := issues_model.HasMergedPullRequestInRepo(ctx, repo.ID, poster.ID)
	if err != nil {
		return roleDesc, err
	} else if hasMergedPR {
		roleDesc.RoleInRepo = issues_model.RoleRepoContributor
	} else if issue.IsPull {
		// only display first time contributor in the first opening pull request
		roleDesc.RoleInRepo = issues_model.RoleRepoFirstTimeContributor
	}

	return roleDesc, nil
}

// checkBlockedByIssues return canRead and notPermitted
func checkBlockedByIssues(ctx *context.Context, blockers []*issues_model.DependencyInfo) (canRead, notPermitted []*issues_model.DependencyInfo) {
	for _, blocker := range blockers {
		perm, err := ctx.DoerRepoPermission(&blocker.Repository)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return nil, nil
		}
		if perm.CanReadIssuesOrPulls(blocker.Issue.IsPull) {
			canRead = append(canRead, blocker)
		} else {
			notPermitted = append(notPermitted, blocker)
		}
	}
	sortDependencyInfo(canRead)
	sortDependencyInfo(notPermitted)
	return canRead, notPermitted
}

func sortDependencyInfo(blockers []*issues_model.DependencyInfo) {
	sort.Slice(blockers, func(i, j int) bool {
		if blockers[i].RepoID == blockers[j].RepoID {
			return blockers[i].Issue.CreatedUnix < blockers[j].Issue.CreatedUnix
		}
		return blockers[i].RepoID < blockers[j].RepoID
	})
}

func addParticipant(poster *user_model.User, participants []*user_model.User) []*user_model.User {
	for _, part := range participants {
		if poster.ID == part.ID {
			return participants
		}
	}
	return append(participants, poster)
}

// combineXRefComments keeps only the first reference from each issue, carrying over the action of later ones
func combineXRefComments(issue *issues_model.Issue) {
	first := make(map[int64]*issues_model.Comment)
	for i := 0; i < len(issue.Comments); {
		c := issue.Comments[i]
		if !issues_model.CommentTypeIsRef(c.Type) || c.RefIssueID == 0 {
			i++
			continue
		}
		prev, ok := first[c.RefIssueID]
		if !ok {
			first[c.RefIssueID] = c
			i++
			continue
		}
		switch {
		case c.RefAction == references.XRefActionNeutered: // a removed mention never overrides a live one
		case prev.RefAction == references.XRefActionNeutered:
			prev.RefAction, prev.RefCommentID = c.RefAction, c.RefCommentID
		case c.RefAction != references.XRefActionNone:
			prev.RefAction = c.RefAction
		}
		issue.Comments = append(issue.Comments[:i], issue.Comments[i+1:]...)
	}
}

// project workflows post as the user who triggered them, the metadata keeps their changes apart
func sameCommentMetaData(a, b *issues_model.CommentMetaData) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

// combineLabelComments combine the nearby label comments as one.
func combineLabelComments(issue *issues_model.Issue) {
	var prev, cur *issues_model.Comment
	for i := 0; i < len(issue.Comments); i++ {
		cur = issue.Comments[i]
		if i > 0 {
			prev = issue.Comments[i-1]
		}
		if i == 0 || cur.Type != issues_model.CommentTypeLabel ||
			(prev != nil && (prev.PosterID != cur.PosterID || prev.OriginalAuthor != cur.OriginalAuthor)) ||
			(prev != nil && cur.CreatedUnix-prev.CreatedUnix >= 60) ||
			(prev != nil && !sameCommentMetaData(prev.CommentMetaData, cur.CommentMetaData)) {
			if cur.Type == issues_model.CommentTypeLabel && cur.Label != nil {
				if cur.Content != "1" {
					cur.RemovedLabels = append(cur.RemovedLabels, cur.Label)
				} else {
					cur.AddedLabels = append(cur.AddedLabels, cur.Label)
				}
			}
			continue
		}

		if cur.Label != nil { // now cur MUST be label comment
			if prev.Type == issues_model.CommentTypeLabel { // we can combine them only prev is a label comment
				if cur.Content != "1" {
					// remove labels from the AddedLabels list if the label that was removed is already
					// in this list, and if it's not in this list, add the label to RemovedLabels
					addedAndRemoved := false
					for i, label := range prev.AddedLabels {
						if cur.Label.ID == label.ID {
							prev.AddedLabels = append(prev.AddedLabels[:i], prev.AddedLabels[i+1:]...)
							addedAndRemoved = true
							break
						}
					}
					if !addedAndRemoved {
						prev.RemovedLabels = append(prev.RemovedLabels, cur.Label)
					}
				} else {
					// remove labels from the RemovedLabels list if the label that was added is already
					// in this list, and if it's not in this list, add the label to AddedLabels
					removedAndAdded := false
					for i, label := range prev.RemovedLabels {
						if cur.Label.ID == label.ID {
							prev.RemovedLabels = append(prev.RemovedLabels[:i], prev.RemovedLabels[i+1:]...)
							removedAndAdded = true
							break
						}
					}
					if !removedAndAdded {
						prev.AddedLabels = append(prev.AddedLabels, cur.Label)
					}
				}
				prev.CreatedUnix = cur.CreatedUnix
				// remove the current comment since it has been combined to prev comment
				issue.Comments = append(issue.Comments[:i], issue.Comments[i+1:]...)
				i--
			} else { // if prev is not a label comment, start a new group
				if cur.Content != "1" {
					cur.RemovedLabels = append(cur.RemovedLabels, cur.Label)
				} else {
					cur.AddedLabels = append(cur.AddedLabels, cur.Label)
				}
			}
		}
	}
}

func prepareIssueViewLoad(ctx *context.Context) *issues_model.Issue {
	issue, err := issues_model.GetIssueByIndex(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("index"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}
	issue.Repo = ctx.Repo.Repository
	ctx.Data["Issue"] = issue

	if err = issue.LoadPullRequest(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}
	return issue
}

func handleViewIssueRedirectExternal(ctx *context.Context) {
	if ctx.PathParam("type") == "issues" {
		// If issue was requested we check if repo has external tracker and redirect
		extIssueUnit, err := ctx.Repo.Repository.GetUnit(ctx, unit.TypeExternalTracker)
		if err == nil && extIssueUnit != nil {
			if extIssueUnit.ExternalTrackerConfig().ExternalTrackerStyle == markup.IssueNameStyleNumeric || extIssueUnit.ExternalTrackerConfig().ExternalTrackerStyle == "" {
				index := ctx.PathParam("index")
				res, err := markup.ExpandExternalTrackerLinkFormat(extIssueUnit.ExternalTrackerConfig().ExternalTrackerFormat, ctx.Repo.Repository.OwnerName, ctx.Repo.Repository.Name, index)
				if err != nil {
					log.Error("unable to expand template vars for issue url. issue: %s, err: %v", index, err)
					ctx.ServerErrorAuto(err)
					return
				}
				ctx.Redirect(res)
				return
			}
		} else if err != nil && !repo_model.IsErrUnitTypeNotExist(err) {
			ctx.ServerErrorAuto(err)
			return
		}
	}
}

// ViewIssue render issue view page
func ViewIssue(ctx *context.Context) {
	handleViewIssueRedirectExternal(ctx)
	if ctx.Written() {
		return
	}

	issue := prepareIssueViewLoad(ctx)
	if ctx.Written() {
		return
	}

	// Make sure type and URL matches.
	if ctx.PathParam("type") == "issues" && issue.IsPull {
		ctx.Redirect(issue.Link())
		return
	} else if ctx.PathParam("type") == "pulls" && !issue.IsPull {
		ctx.Redirect(issue.Link())
		return
	}

	if issue.IsPull {
		MustAllowPulls(ctx)
		if ctx.Written() {
			return
		}
		ctx.Data["PageIsPullList"] = true
		ctx.Data["PageIsPullConversation"] = true
	} else {
		MustEnableIssues(ctx)
		if ctx.Written() {
			return
		}
		ctx.Data["PageIsIssueList"] = true
		ctx.Data["NewIssueChooseTemplate"] = issue_service.HasTemplatesOrContactLinks(ctx, ctx.Repo.Repository, ctx.Repo.GitRepo)
	}

	ctx.Data["IsProjectsEnabled"] = ctx.Repo.Permission.CanRead(unit.TypeProjects)
	ctx.Data["AllowedIssueReactions"] = setting.UI.Reactions
	upload.AddUploadContext(ctx, "comment")

	if err := issue.LoadAttributes(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	var err error
	if issue.Comments, err = issue_service.FilterReadableComments(ctx, ctx.Doer, ctx.Repo.Permission, issue, issue.Comments); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	combineXRefComments(issue)

	ctx.Data["Title"] = fmt.Sprintf("#%d - %s", issue.Index, emoji.ReplaceAliases(issue.Title))

	if ctx.IsSigned {
		// Update issue-user.
		if err := notifications.SetIssueReadBy(ctx, issue.ID, ctx.Doer.ID); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	pageMetaData := retrieveRepoIssueMetaData(ctx, ctx.Repo.Repository, issue, issue.IsPull)
	if ctx.Written() {
		return
	}
	pageMetaData.LabelsData.SetSelectedLabels(issue.Labels)

	prViewInfo := newPullRequestViewInfo()
	prepareFuncs := []func(*context.Context, *issues_model.Issue){
		prepareIssueViewContent,
		prepareIssueViewCommentsAndSidebarParticipants,
		prepareIssueViewSidebarWatch,
		prepareIssueViewSidebarTimeTracker,
		prepareIssueViewSidebarDependency,
		prepareIssueViewSidebarPin,
	}
	if issue.IsPull {
		prepareFuncs = append(prepareFuncs,
			prViewInfo.prepareViewInfo,
			prViewInfo.prepareMergeBox,
		)
	}
	for _, prepareFunc := range prepareFuncs {
		prepareFunc(ctx, issue)
		if ctx.Written() {
			return
		}
	}

	// Get more information if it's a pull request.
	if issue.IsPull {
		if issue.PullRequest.HasMerged {
			ctx.Data["DisableStatusChange"] = issue.PullRequest.HasMerged
		} else {
			ctx.Data["DisableStatusChange"] = prViewInfo.IsPullRequestBroken && issue.IsClosed
		}
	}

	ctx.Data["Reference"] = issue.Ref
	ctx.Data["SignInLink"] = middleware.RedirectLinkUserLogin(ctx.Req)
	ctx.Data["IsIssuePoster"] = ctx.IsSigned && issue.IsPoster(ctx.Doer.ID)
	ctx.Data["HasIssuesOrPullsWritePermission"] = ctx.Repo.Permission.CanWriteIssuesOrPulls(issue.IsPull)
	ctx.Data["HasProjectsWritePermission"] = ctx.Repo.Permission.CanWrite(unit.TypeProjects)
	ctx.Data["IsRepoAdmin"] = ctx.Repo.Permission.IsAdmin()
	ctx.Data["LockReasons"] = setting.Repository.Issue.LockReasons
	ctx.Data["RefEndName"] = git.RefName(issue.Ref).ShortName()

	if ctx.Repo.Permission.CanRead(unit.TypeCode) {
		tags, err := repo_model.GetTagNamesByRepoID(ctx, ctx.Repo.Repository.ID)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		ctx.Data["Tags"] = tags
	}

	ctx.Data["CanBlockUser"] = func(blocker, blockee *user_model.User) bool {
		return user_service.CanBlockUser(ctx, ctx.Doer, blocker, blockee)
	}

	if !setting.IsProd && issue.PullRequest != nil && prViewInfo.MergeBoxData != nil && prViewInfo.MergeBoxData.ReloadingInterval == 0 {
		prViewInfo.MergeBoxData.ReloadingInterval = 1 // in dev env, force using the reloading logic to make sure it won't break
	}

	ctx.HTML(http.StatusOK, tplIssueView)
}

func ViewPullMergeBox(ctx *context.Context) {
	issue := prepareIssueViewLoad(ctx)
	if ctx.Written() {
		return
	}
	if !issue.IsPull {
		ctx.NotFound()
		return
	}
	prViewInfo := newPullRequestViewInfo()
	prViewInfo.prepareViewInfo(ctx, issue)
	if ctx.Written() {
		return
	}
	prViewInfo.prepareMergeBox(ctx, issue)
	if ctx.Written() {
		return
	}

	// TODO: it should use a dedicated struct to render the pull merge box, to make sure all data is prepared correctly
	ctx.Data["IsIssuePoster"] = ctx.IsSigned && issue.IsPoster(ctx.Doer.ID)
	ctx.Data["HasIssuesOrPullsWritePermission"] = ctx.Repo.Permission.CanWriteIssuesOrPulls(issue.IsPull)
	ctx.HTML(http.StatusOK, tplPullMergeBox)
}

func prepareIssueViewSidebarDependency(ctx *context.Context, issue *issues_model.Issue) {
	if issue.IsPull && !ctx.Repo.Permission.CanRead(unit.TypeIssues) {
		ctx.Data["IssueDependencySearchType"] = "pulls"
	} else if !issue.IsPull && !ctx.Repo.Permission.CanRead(unit.TypePullRequests) {
		ctx.Data["IssueDependencySearchType"] = "issues"
	} else {
		ctx.Data["IssueDependencySearchType"] = "all"
	}

	// Check if the user can use the dependencies
	ctx.Data["CanCreateIssueDependencies"] = ctx.Repo.CanCreateIssueDependencies(ctx, ctx.Doer, issue.IsPull)

	// check if dependencies can be created across repositories
	ctx.Data["AllowCrossRepositoryDependencies"] = setting.Service.AllowCrossRepositoryDependencies

	// Get Dependencies
	blockedBy, _, err := issue.BlockedByDependencies(ctx, db.ListOptions{})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["BlockedByDependencies"], ctx.Data["BlockedByDependenciesNotPermitted"] = checkBlockedByIssues(ctx, blockedBy)
	if ctx.Written() {
		return
	}

	blocking, err := issue.BlockingDependencies(ctx)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.Data["BlockingDependencies"], ctx.Data["BlockingDependenciesNotPermitted"] = checkBlockedByIssues(ctx, blocking)
}

func (prInfo *pullRequestViewInfo) prepareMergeBoxCommitSigning(ctx *context.Context) {
	pull := prInfo.issue.PullRequest
	data := prInfo.MergeBoxData

	pb := prInfo.ProtectedBranchRule
	if pb == nil || !pb.RequireSignedCommits || ctx.Doer == nil {
		return
	}

	_, _, _, err := asymkey_service.SignMerge(ctx, pull, ctx.Doer, ctx.Repo.GitRepo, pull.BaseBranch, pull.GetGitHeadRefName())
	data.mergeSigningError = err
	if err != nil && !asymkey_service.IsErrWontSign(err) && !errors.Is(err, util.ErrNotExist) {
		log.Error("Error whilst checking if could sign pr %d in repo %s. Error: %v", pull.ID, pull.BaseRepo.FullName(), err)
	}
}

func prepareIssueViewSidebarWatch(ctx *context.Context, issue *issues_model.Issue) {
	iw := new(issues_model.IssueWatch)
	if ctx.Doer != nil {
		iw.UserID = ctx.Doer.ID
		iw.IssueID = issue.ID
		var err error
		iw.IsWatching, err = issues_model.CheckIssueWatch(ctx, ctx.Doer, issue)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}
	ctx.Data["IssueWatch"] = iw
}

func prepareIssueViewSidebarTimeTracker(ctx *context.Context, issue *issues_model.Issue) {
	if !ctx.Repo.Repository.IsTimetrackerEnabled(ctx) {
		return
	}

	if ctx.IsSigned {
		// Deal with the stopwatch
		isStopwatchRunning := issues_model.StopwatchExists(ctx, ctx.Doer.ID, issue.ID)
		ctx.Data["IsStopwatchRunning"] = isStopwatchRunning
		if !isStopwatchRunning {
			exists, _, swIssue, err := issues_model.HasUserStopwatch(ctx, ctx.Doer.ID)
			if err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			ctx.Data["HasUserStopwatch"] = exists
			if exists {
				// Add warning if the user has already a stopwatch
				// Add link to the issue of the already running stopwatch
				ctx.Data["OtherStopwatchURL"] = swIssue.Link()
			}
		}
		ctx.Data["CanUseTimetracker"] = ctx.Repo.CanUseTimetracker(ctx, issue, ctx.Doer)
	} else {
		ctx.Data["CanUseTimetracker"] = false
	}
	var err error
	if ctx.Data["WorkingUsers"], err = issues_model.TotalTimesForEachUser(ctx, &issues_model.FindTrackedTimesOptions{IssueID: issue.ID}); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
}

func (prInfo *pullRequestViewInfo) prepareMergeBoxDeleteBranch(ctx *context.Context, canDelete bool) {
	pull := prInfo.issue.PullRequest
	isPullBranchDeletable := canDelete &&
		pull.HeadRepo != nil &&
		(!pull.HasMerged || prInfo.HeadBranchCommitID == prInfo.CompareInfo.HeadCommitID)
	if isPullBranchDeletable {
		isPullBranchDeletable, _ = git_model.IsBranchExist(ctx, pull.HeadRepo.ID, pull.HeadBranch)
	}

	if isPullBranchDeletable {
		exist, err := issues_model.HasUnmergedPullRequestsByHeadInfo(ctx, pull.HeadRepoID, pull.HeadBranch)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}

		isPullBranchDeletable = !exist
	}
	prInfo.MergeBoxData.IsPullBranchDeletable = isPullBranchDeletable
}

// prepareMergeBoxRevert links a merged pull request to the commit page's revert form for its merge commit,
// onto the base branch, for a user who can write the code there
func (prInfo *pullRequestViewInfo) prepareMergeBoxRevert(ctx *context.Context) {
	pull := prInfo.issue.PullRequest
	if !pull.HasMerged || pull.MergedCommitID == "" || ctx.Repo.Repository.IsArchived || !ctx.Repo.Permission.CanWrite(unit.TypeCode) {
		return
	}

	// The merge style isn't recorded. A merge commit, or the only commit of a one-commit pull request, is the
	// whole change, but after a rebase or fast-forward merge the merged commit is only the last of several.
	if len(prInfo.CompareInfo.Commits) != 1 {
		mergedCommit, err := ctx.Repo.GitRepo.GetCommit(ctx, pull.MergedCommitID)
		if err != nil {
			log.Error("GetCommit(%s): %v", pull.MergedCommitID, err)
			return
		}
		if mergedCommit.ParentCount() < 2 {
			return
		}
	}

	baseBranch := pull.BaseBranch
	baseBranchExists, err := git_model.IsBranchExist(ctx, ctx.Repo.Repository.ID, baseBranch)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if !baseBranchExists {
		// a merged pull request keeps the name its base branch had when it was merged
		renamedBranch, isRenamed, err := git_model.FindRenamedBranch(ctx, ctx.Repo.Repository.ID, baseBranch)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		if !isRenamed {
			return
		}
		baseBranch = renamedBranch.To
		if baseBranchExists, err = git_model.IsBranchExist(ctx, ctx.Repo.Repository.ID, baseBranch); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}
	if baseBranchExists {
		prInfo.MergeBoxData.RevertLink = fmt.Sprintf("%s/_cherrypick/%s/%s?cherry-pick-type=revert",
			ctx.Repo.RepoLink, pull.MergedCommitID, util.PathEscapeSegments(baseBranch))
	}
}

func prepareIssueViewSidebarPin(ctx *context.Context, issue *issues_model.Issue) {
	var pinAllowed bool
	if err := issue.LoadPinOrder(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if issue.PinOrder == 0 {
		var err error
		pinAllowed, err = issues_model.IsNewPinAllowed(ctx, issue.RepoID, issue.IsPull)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	} else {
		pinAllowed = true
	}

	ctx.Data["NewPinAllowed"] = pinAllowed
	ctx.Data["PinEnabled"] = setting.Repository.Issue.MaxPinned != 0
}

func prepareIssueViewCommentsAndSidebarParticipants(ctx *context.Context, issue *issues_model.Issue) {
	var (
		role                 issues_model.RoleDescriptor
		ok                   bool
		marked               = make(map[int64]issues_model.RoleDescriptor)
		comment              *issues_model.Comment
		participants         = make([]*user_model.User, 1, 10)
		latestCloseCommentID int64
		err                  error
	)

	marked[issue.PosterID] = issue.ShowRole

	// Render comments and fetch participants.
	participants[0] = issue.Poster

	if err := issue.Comments.LoadAttachmentsByIssue(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if err := issue.Comments.LoadPosters(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	permCache := make(map[int64]access_model.Permission)

	for _, comment = range issue.Comments {
		comment.Issue = issue

		if comment.Type == issues_model.CommentTypeComment || comment.Type == issues_model.CommentTypeReview {
			rctx := renderhelper.NewRenderContextRepoComment(ctx, issue.Repo, renderhelper.RepoCommentOptions{
				FootnoteContextID: strconv.FormatInt(comment.ID, 10),
			})
			comment.RenderedContent, err = markdown.RenderString(rctx, comment.Content)
			if err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			// Check tag.
			role, ok = marked[comment.PosterID]
			if ok {
				comment.ShowRole = role
				continue
			}

			comment.ShowRole, err = roleDescriptor(ctx, issue.Repo, comment.Poster, permCache, issue, comment.HasOriginalAuthor())
			if err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			marked[comment.PosterID] = comment.ShowRole
			participants = addParticipant(comment.Poster, participants)
		} else if comment.Type == issues_model.CommentTypeLabel {
			if err = comment.LoadLabel(ctx); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
		} else if comment.Type == issues_model.CommentTypeMilestone {
			if err = comment.LoadMilestone(ctx); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			ghostMilestone := &issues_model.Milestone{
				ID:   -1,
				Name: ctx.Locale.TrString("repo.issues.deleted_milestone"),
			}
			if comment.OldMilestoneID > 0 && comment.OldMilestone == nil {
				comment.OldMilestone = ghostMilestone
			}
			if comment.MilestoneID > 0 && comment.Milestone == nil {
				comment.Milestone = ghostMilestone
			}
		} else if comment.Type == issues_model.CommentTypeProject {
			if err = comment.LoadProject(ctx); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}

			ghostProject := &project_model.Project{
				ID:    project_model.GhostProjectID,
				Title: ctx.Locale.TrString("repo.issues.deleted_project"),
			}

			if comment.OldProjectID > 0 && comment.OldProject == nil {
				comment.OldProject = ghostProject
			}

			if comment.ProjectID > 0 && comment.Project == nil {
				comment.Project = ghostProject
			}
		} else if comment.Type == issues_model.CommentTypeProjectColumn {
			if err = comment.LoadProject(ctx); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
		} else if comment.Type == issues_model.CommentTypeAssignees || comment.Type == issues_model.CommentTypeReviewRequest {
			if err = comment.LoadAssigneeUserAndTeam(ctx); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
		} else if comment.Type.HasContentSupport() {
			rctx := renderhelper.NewRenderContextRepoComment(ctx, issue.Repo, renderhelper.RepoCommentOptions{
				FootnoteContextID: strconv.FormatInt(comment.ID, 10),
			})
			comment.RenderedContent, err = markdown.RenderString(rctx, comment.Content)
			if err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			if err = comment.LoadReview(ctx); err != nil && !issues_model.IsErrReviewNotExist(err) {
				ctx.ServerErrorAuto(err)
				return
			}
			participants = addParticipant(comment.Poster, participants)
			if comment.Review == nil {
				continue
			}
			if comment.Poster.ID == comment.Review.ReviewerID {
				comment.Review.Reviewer = comment.Poster
			}
			if err = comment.Review.LoadAttributes(ctx); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			if err = comment.Review.LoadCodeComments(ctx); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			for _, codeComments := range comment.Review.CodeComments {
				for _, lineComments := range codeComments {
					for _, c := range lineComments {
						// Check tag.
						role, ok = marked[c.PosterID]
						if ok {
							c.ShowRole = role
							continue
						}

						c.ShowRole, err = roleDescriptor(ctx, issue.Repo, c.Poster, permCache, issue, c.HasOriginalAuthor())
						if err != nil {
							ctx.ServerErrorAuto(err)
							return
						}
						marked[c.PosterID] = c.ShowRole
						participants = addParticipant(c.Poster, participants)
					}
				}
			}
			if err = comment.LoadResolveDoer(ctx); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
		} else if comment.Type == issues_model.CommentTypePullRequestPush {
			participants = addParticipant(comment.Poster, participants)
			if err = issue_service.LoadCommentPushCommits(ctx, comment); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			git_model.SignCommitsApplyDoerPermission(ctx, ctx.Doer, comment.Commits)
		} else if comment.Type == issues_model.CommentTypeAddTimeManual ||
			comment.Type == issues_model.CommentTypeStopTracking ||
			comment.Type == issues_model.CommentTypeDeleteTimeManual {
			// drop error since times could be pruned from DB
			_ = comment.LoadTime(ctx)
			if comment.Content != "" {
				// Content before v1.21 did store the formatted string instead of seconds,
				// so "|" is used as delimiter to mark the new format
				if comment.Content[0] != '|' {
					// handle old time comments that have formatted text stored
					comment.RenderedContent = markup.Sanitize(comment.Content)
					comment.Content = ""
				} else {
					// else it's just a duration in seconds to pass on to the frontend
					comment.Content = comment.Content[1:]
				}
			}
		} else if comment.Type == issues_model.CommentTypePRScheduledToAutoMerge {
			comment.RenderedContent = trMergeStyleShortName(ctx.Locale, repo_model.MergeStyle(comment.Content))
		} else if comment.Type == issues_model.CommentTypePRUnScheduledToAutoMerge {
			comment.RenderedContent = trAutoMergeDisabledReason(ctx.Locale, comment.Content)
		}

		if comment.Type == issues_model.CommentTypeClose || comment.Type == issues_model.CommentTypeMergePull {
			// record ID of the latest closed/merged comment.
			// if PR is closed, the comments whose type is CommentTypePullRequestPush(29) after latestCloseCommentID won't be rendered.
			latestCloseCommentID = comment.ID
		}
	}

	ctx.Data["LatestCloseCommentID"] = latestCloseCommentID

	// Combine multiple label assignments into a single comment
	combineLabelComments(issue)

	var hiddenCommentTypes *big.Int
	if ctx.IsSigned {
		val, err := user_model.GetUserSetting(ctx, ctx.Doer.ID, user_model.SettingsKeyHiddenCommentTypes)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		hiddenCommentTypes, _ = new(big.Int).SetString(val, 10) // we can safely ignore the failed conversion here
	}
	ctx.Data["ShouldShowCommentType"] = func(commentType issues_model.CommentType) bool {
		return hiddenCommentTypes == nil || hiddenCommentTypes.Bit(int(commentType)) == 0
	}

	// prepare for sidebar participants
	ctx.Data["Participants"] = participants
	ctx.Data["NumParticipants"] = len(participants)
}

func lastCommentIDOfType(comments issues_model.CommentList, commentType issues_model.CommentType) int64 {
	for _, comment := range slices.Backward(comments) {
		if comment.Type == commentType {
			return comment.ID
		}
	}
	return 0
}

func (prInfo *pullRequestViewInfo) prepareMergeBox(ctx *context.Context, issue *issues_model.Issue) {
	if prInfo.issue != issue {
		panic("impossible, issue must be the same")
	}

	pull := issue.PullRequest
	data := &pullMergeBoxData{}
	prInfo.MergeBoxData = data

	canDelete := false

	pull_service.StartPullRequestCheckOnView(ctx, pull)

	if ctx.IsSigned {
		if pull.HeadRepo != nil && issue.IsClosed {
			perm, err := ctx.DoerRepoPermission(pull.HeadRepo)
			if err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			if perm.CanWrite(unit.TypeCode) {
				if err := repo_service.CanDeleteBranchWithPermission(ctx, pull.HeadRepo, pull.HeadBranch, ctx.Doer, perm); err != nil {
					if errors.Is(err, util.ErrPermissionDenied) {
						log.Trace("CanDeleteBranch: %v", err)
					} else {
						log.Error("CanDeleteBranch: %v", err)
					}
				} else {
					canDelete = true
					ctx.Data["DeleteBranchLink"] = issue.Link() + "/cleanup"
				}
				if commentID := lastCommentIDOfType(issue.Comments, issues_model.CommentTypeDeleteBranch); commentID != 0 && !pull.HeadRepo.IsArchived {
					if branches, err := git_model.GetBranches(ctx, pull.HeadRepo.ID, []string{pull.HeadBranch}, true); err != nil {
						log.Error("GetBranches: %v", err)
					} else if len(branches) == 1 && branches[0].IsDeleted && branches[0].CommitID == prInfo.CompareInfo.HeadCommitID {
						ctx.Data["RestoreBranchLink"] = fmt.Sprintf("%s/branches/restore?branch_id=%d", pull.HeadRepo.Link(), branches[0].ID)
						ctx.Data["RestoreBranchCommentID"] = commentID
					}
				}
			}
		}

		var err error
		data.hasPermToMerge, err = pull_service.IsUserAllowedToMerge(ctx, pull, ctx.Repo.Permission, ctx.Doer)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		if !data.hasPermToMerge && ctx.Repo.Permission.CanWrite(unit.TypeCode) {
			data.mergeBlockers = append(data.mergeBlockers, ctx.Locale.Tr("repo.pulls.no_merge_access"))
		}

		if ctx.Data["CanMarkConversation"], err = issues_model.CanMarkConversation(ctx, issue, ctx.Doer, ctx.Repo.Permission); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	ctx.Data["PullMergeBoxData"] = data
	if issue.IsClosed {
		prInfo.prepareMergeBoxDeleteBranch(ctx, canDelete)
		if ctx.Written() {
			return
		}
		prInfo.prepareMergeBoxRevert(ctx)
		if ctx.Written() {
			return
		}
		prInfo.prepareMergeBoxClosedSection(ctx)
		return
	}

	rule, err := git_model.GetFirstMatchProtectedBranchRule(ctx, ctx.Repo.Repository.ID, pull.BaseBranch)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	prInfo.ProtectedBranchRule = rule
	if rule != nil {
		rule.Repo = pull.BaseRepo
	}
	if rule != nil && rule.RequireMergeQueue && !pull.HasMerged {
		data.MergeQueueLink = ctx.Repo.RepoLink + "/queue/" + util.PathEscapeSegments(pull.BaseBranch)
		if prInfo.queueEntry != nil {
			prInfo.prepareQueuedMergeBox(ctx)
			return
		}
	}
	if pull.CommitsBehind > 0 && !prInfo.IsPullRequestBroken && !pull.IsChecking() && !pull.IsFilesConflicted() {
		data.ShowUpdatePullInfo = true
		prInfo.preparePullUpdateActions(ctx)
		if ctx.Written() {
			return
		}
	}
	prInfo.prepareMergeBoxStatusCheckData(ctx)
	prInfo.prepareMergeBoxProtectedRules(ctx)
	prInfo.prepareMergeBoxCommitSigning(ctx)

	prConfig := issue.Repo.MustGetUnit(ctx, unit.TypePullRequests).PullRequestsConfig()
	data.AutodetectManualMerge = prConfig.AutodetectManualMerge

	noDeps, err := issues_model.IssueNoDependenciesLeft(ctx, issue)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	data.hasOpenDependencies = !noDeps
	if data.hasOpenDependencies {
		data.mergeBlockers = append(data.mergeBlockers, ctx.Locale.Tr("repo.issues.dependency.pr_close_blocked"))
	}

	isRepoAdmin := ctx.Repo.Permission.IsAdmin()

	// admin can merge without checks, writer can merge when checks succeed
	// admin and writer both can make an auto merge schedule (not affected by overridable blockers)
	data.canBypassProtection = isRepoAdmin
	if ctx.IsSigned && rule != nil {
		data.canBypassProtection = git_model.CanBypassBranchProtection(ctx, rule, ctx.Doer, isRepoAdmin)
	}
	data.ShowPullCommands = pull.HeadRepo != nil
	data.ShowMergeInstructions = data.ShowPullCommands && ctx.Repo.Permission.CanWrite(unit.TypeCode) &&
		(data.MergeQueueLink == "" || data.canBypassProtection) && (rule == nil || rule.CanUserPush(ctx, ctx.Doer, ctx.Repo.Permission))

	if _, data.AutoMerge, err = pull_model.GetScheduledMergeByPullID(ctx, pull.ID); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if data.AutoMerge != nil {
		data.AutoMergeStyleName = trMergeStyleShortName(ctx.Locale, data.AutoMerge.MergeStyle)
		data.CanCancelAutoMerge = ctx.IsSigned && (data.hasPermToMerge || ctx.Doer.ID == data.AutoMerge.DoerID || issue.IsPoster(ctx.Doer.ID))
	}
	prInfo.prepareMergeBoxFormProps(ctx, prConfig, ctx.Repo.GitRepo)

	autoMergeImminent := data.AutoMerge != nil && pull.IsStatusMergeable() && !data.hasOverridableBlockers && !data.hasOpenDependencies
	needRefreshMergeBox := pull.IsChecking() || autoMergeImminent ||
		(data.StatusCheckData != nil && data.StatusCheckData.count(statusCheckPending, statusCheckInProgress) > 0)
	data.ReloadingInterval = util.Iif(needRefreshMergeBox, 5000, 0)

	prInfo.prepareMergeBoxSections(ctx)
}

func (prInfo *pullRequestViewInfo) preparePullUpdateActions(ctx *context.Context) {
	pull := prInfo.issue.PullRequest
	data := prInfo.MergeBoxData
	userUpdateStyles, err := pull_service.CheckUserAllowedToUpdate(ctx, pull, ctx.Doer, ctx.Repo.Permission)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if !userUpdateStyles.MergeAllowed && !userUpdateStyles.RebaseAllowed {
		return
	}

	issueLink := prInfo.issue.Link()
	mergeAction := &pullUpdateAction{
		URL:              issueLink + "/update?style=merge",
		StyleTitle:       ctx.Tr("repo.pulls.update_branch"),
		StyleDescription: ctx.Tr("repo.pulls.update_branch_desc"),
		StyleButtonText:  ctx.Tr("repo.pulls.update_branch_button"),
	}
	rebaseAction := &pullUpdateAction{
		URL:              issueLink + "/update?style=rebase",
		StyleTitle:       ctx.Tr("repo.pulls.update_branch_rebase"),
		StyleDescription: ctx.Tr("repo.pulls.update_branch_rebase_desc"),
		StyleButtonText:  ctx.Tr("repo.pulls.update_branch_rebase_button"),
	}

	if userUpdateStyles.MergeAllowed {
		data.UpdateStyleOptions = append(data.UpdateStyleOptions, mergeAction)
	}
	if userUpdateStyles.RebaseAllowed {
		data.UpdateStyleOptions = append(data.UpdateStyleOptions, rebaseAction)
	}

	if userUpdateStyles.DefaultUpdateStyle == repo_model.UpdateStyleRebase && userUpdateStyles.RebaseAllowed {
		data.UpdatePrimaryAction = rebaseAction
	} else if userUpdateStyles.DefaultUpdateStyle == repo_model.UpdateStyleMerge && userUpdateStyles.MergeAllowed {
		data.UpdatePrimaryAction = mergeAction
	} else {
		data.UpdatePrimaryAction = data.UpdateStyleOptions[0]
	}
	data.UpdatePrimaryAction.Selected = true
}

func (prInfo *pullRequestViewInfo) prepareMergeBoxProtectedRules(ctx *context.Context) {
	pb := prInfo.ProtectedBranchRule
	if pb == nil {
		return
	}

	pull := prInfo.issue.PullRequest
	data := prInfo.MergeBoxData

	var reviewBlockers []template.HTML

	isBlockedByRejection := issues_model.MergeBlockedByRejectedReview(ctx, pb, pull)
	if isBlockedByRejection {
		reviewBlockers = append(reviewBlockers, ctx.Locale.Tr("repo.pulls.blocked_by_rejection"))
	}
	if issues_model.MergeBlockedByOfficialReviewRequests(ctx, pb, pull) {
		reviewBlockers = append(reviewBlockers, ctx.Locale.Tr("repo.pulls.blocked_by_official_review_requests"))
	}
	if !issue_service.HasAllRequiredCodeownerReviews(ctx, pb, pull) {
		reviewBlockers = append(reviewBlockers, ctx.Locale.Tr("repo.pulls.blocked_by_codeowners"))
	}
	if issues_model.MergeBlockedByOutdatedBranch(pb, pull) {
		data.addOverridableBlocker(ctx.Locale.Tr("repo.pulls.blocked_by_outdated_branch"))
	}
	if len(pull.ChangedProtectedFiles) != 0 {
		data.addOverridableBlocker(ctx.Locale.TrN(len(pull.ChangedProtectedFiles), "repo.pulls.blocked_by_changed_protected_files_1", "repo.pulls.blocked_by_changed_protected_files_n"))
	}

	if len(reviewBlockers) == 0 && pb.RequiredApprovals == 0 {
		return
	}
	approvals := issues_model.GetGrantedApprovalsCount(ctx, pb, pull)
	requiredKey1, requiredKeyN := "repo.pulls.approvals_required_1", "repo.pulls.approvals_required_n"
	grantedKey1, grantedKeyN := "repo.pulls.approvals_granted_1", "repo.pulls.approvals_granted_n"
	if pb.EnableApprovalsWhitelist {
		requiredKey1, requiredKeyN = "repo.pulls.approvals_required_allowlist_1", "repo.pulls.approvals_required_allowlist_n"
		grantedKey1, grantedKeyN = "repo.pulls.approvals_granted_allowlist_1", "repo.pulls.approvals_granted_allowlist_n"
	}
	if approvals < pb.RequiredApprovals {
		reviewBlockers = append([]template.HTML{ctx.Locale.TrN(pb.RequiredApprovals, requiredKey1, requiredKeyN, pb.RequiredApprovals)}, reviewBlockers...)
	}
	review := &pullMergeBoxSection{StatusIcon: "octicon-check", StatusIconClass: "tw-bg-green", SectionTitle: ctx.Locale.Tr("repo.pulls.changes_approved"), SectionDetails: reviewBlockers}
	if approvals > 0 {
		review.SectionDetails = append(review.SectionDetails, ctx.Locale.TrN(approvals, grantedKey1, grantedKeyN, approvals))
	}
	if len(reviewBlockers) > 0 {
		data.hasOverridableBlockers = true
		review.StatusIcon, review.StatusIconClass = util.Iif(isBlockedByRejection, "octicon-file-diff", "octicon-x"), "tw-bg-red"
		review.SectionTitle = ctx.Locale.Tr(util.Iif(isBlockedByRejection, "repo.issues.review.rejected", "repo.pulls.review_required"))
	}
	data.ReviewSection = review
}

func prepareIssueViewContent(ctx *context.Context, issue *issues_model.Issue) {
	var err error
	rctx := renderhelper.NewRenderContextRepoComment(ctx, ctx.Repo.Repository, renderhelper.RepoCommentOptions{
		FootnoteContextID: "0", // Set footnote context ID to 0 for the issue content
	})
	issue.RenderedContent, err = markdown.RenderString(rctx, issue.Content)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if issue.ShowRole, err = roleDescriptor(ctx, issue.Repo, issue.Poster, nil, issue, issue.HasOriginalAuthor()); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
}
