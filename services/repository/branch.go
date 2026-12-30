// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/json"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/queue"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/reqctx"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	actions_service "gitea.dev/services/actions"
	notify_service "gitea.dev/services/notify"
	pull_service "gitea.dev/services/pull"
	release_service "gitea.dev/services/release"

	"xorm.io/builder"
)

// CreateNewBranch creates a new repository branch
func CreateNewBranch(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, gitRepo *git.Repository, oldBranchName, branchName string) (err error) {
	branch, err := git_model.GetBranchExisting(ctx, repo.ID, oldBranchName)
	if err != nil {
		return err
	}

	return CreateNewBranchFromCommit(ctx, doer, repo, gitRepo, branch.CommitID, branchName)
}

// Branch contains the branch information
type Branch struct {
	DBBranch          *git_model.Branch
	IsProtected       bool
	HasMergeQueue     bool
	CanDelete         bool
	IsIncluded        bool
	CommitsAhead      int
	CommitsBehind     int
	LatestPullRequest *issues_model.PullRequest
	MergeMovedOn      bool
}

// LoadBranches loads branches from the repository limited by page & pageSize.
func LoadBranches(ctx context.Context, repo *repo_model.Repository, gitRepo *git.Repository, doer *user_model.User, permissionInRepo access_model.Permission, isDeletedBranch optional.Option[bool], keyword string, page, pageSize int) (defaultBranchOptional *Branch, _ []*Branch, _ int64, _ error) {
	defaultDBBranchOptional, err := git_model.GetBranchExisting(ctx, repo.ID, repo.DefaultBranch)
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		return nil, nil, 0, err
	}

	branchOpts := git_model.FindBranchOptions{
		RepoID:          repo.ID,
		IsDeletedBranch: isDeletedBranch,
		ListOptions: db.ListOptions{
			Page:     page,
			PageSize: pageSize,
		},
		Keyword:            keyword,
		ExcludeBranchNames: []string{repo.DefaultBranch},
	}

	dbBranches, totalNumOfBranches, err := db.FindAndCount[git_model.Branch](ctx, branchOpts)
	if err != nil {
		return nil, nil, 0, err
	}

	if err := git_model.BranchList(dbBranches).LoadDeletedBy(ctx); err != nil {
		return nil, nil, 0, err
	}
	if err := git_model.BranchList(dbBranches).LoadPusher(ctx); err != nil {
		return nil, nil, 0, err
	}

	rules, err := git_model.FindRepoProtectedBranchRules(ctx, repo.ID)
	if err != nil {
		return nil, nil, 0, err
	}
	pullRequestTargetBranch := repo.GetPullRequestTargetBranch(ctx)

	repoIDToRepo := map[int64]*repo_model.Repository{}
	repoIDToRepo[repo.ID] = repo

	repoIDToGitRepo := map[int64]*git.Repository{}
	repoIDToGitRepo[repo.ID] = gitRepo
	canDeleteProtectedBranches := make(map[int64]bool, len(rules))

	branches := make([]*Branch, 0, len(dbBranches))
	for i := range dbBranches {
		branch, err := loadOneBranch(ctx, repo, dbBranches[i], &rules, repoIDToRepo, repoIDToGitRepo, doer, permissionInRepo, canDeleteProtectedBranches, pullRequestTargetBranch)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("loadOneBranch: %v", err)
		}
		branches = append(branches, branch)
	}

	if defaultDBBranchOptional != nil {
		// Always add the default branch
		defaultBranchOptional, err = loadOneBranch(ctx, repo, defaultDBBranchOptional, &rules, repoIDToRepo, repoIDToGitRepo, doer, permissionInRepo, canDeleteProtectedBranches, pullRequestTargetBranch)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("loadOneBranch: %v", err)
		}
	}
	return defaultBranchOptional, branches, totalNumOfBranches, nil
}

func getDivergenceCacheKey(repoID int64, branchName string) string {
	return fmt.Sprintf("%d-%s", repoID, branchName)
}

// getDivergenceFromCache gets the divergence from cache
func getDivergenceFromCache(repoID int64, branchName string) (*git.DivergeObject, bool) {
	data, ok := cache.GetCache().Get(getDivergenceCacheKey(repoID, branchName))
	res := git.DivergeObject{
		Ahead:  -1,
		Behind: -1,
	}
	if !ok || data == "" {
		return &res, false
	}
	if err := json.Unmarshal(util.UnsafeStringToBytes(data), &res); err != nil {
		log.Error("json.UnMarshal failed: %v", err)
		return &res, false
	}
	return &res, true
}

func putDivergenceFromCache(repoID int64, branchName string, divergence *git.DivergeObject) error {
	bs, err := json.Marshal(divergence)
	if err != nil {
		return err
	}
	return cache.GetCache().Put(getDivergenceCacheKey(repoID, branchName), util.UnsafeBytesToString(bs), 30*24*60*60)
}

func DelDivergenceFromCache(repoID int64, branchName string) error {
	return cache.GetCache().Delete(getDivergenceCacheKey(repoID, branchName))
}

// DelRepoDivergenceFromCache deletes all divergence caches of a repository
func DelRepoDivergenceFromCache(ctx context.Context, repoID int64) error {
	dbBranches, err := db.Find[git_model.Branch](ctx, git_model.FindBranchOptions{
		RepoID:      repoID,
		ListOptions: db.ListOptionsAll,
	})
	if err != nil {
		return err
	}
	for i := range dbBranches {
		if err := DelDivergenceFromCache(repoID, dbBranches[i].Name); err != nil {
			log.Error("DelDivergenceFromCache: %v", err)
		}
	}
	return nil
}

func loadOneBranch(ctx context.Context, repo *repo_model.Repository, dbBranch *git_model.Branch, protectedBranches *git_model.ProtectedBranchRules,
	repoIDToRepo map[int64]*repo_model.Repository,
	repoIDToGitRepo map[int64]*git.Repository,
	doer *user_model.User,
	permissionInRepo access_model.Permission,
	canDeleteProtectedBranches map[int64]bool,
	pullRequestTargetBranch string,
) (*Branch, error) {
	log.Trace("loadOneBranch: '%s'", dbBranch.Name)

	branchName := dbBranch.Name
	p := protectedBranches.GetFirstMatched(branchName)
	isProtected := p != nil
	canDelete := !dbBranch.IsDeleted && repo.DefaultBranch != branchName && pullRequestTargetBranch != branchName
	if isProtected && canDelete {
		p.Repo = repo
		canUserDelete, ok := canDeleteProtectedBranches[p.ID]
		if !ok {
			canUserDelete = p.CanUserDelete(ctx, doer, permissionInRepo)
			canDeleteProtectedBranches[p.ID] = canUserDelete
		}
		canDelete = canDelete && canUserDelete
	}

	var divergence *git.DivergeObject

	// it's not default branch
	if repo.DefaultBranch != dbBranch.Name && !dbBranch.IsDeleted {
		var cached bool
		divergence, cached = getDivergenceFromCache(repo.ID, dbBranch.Name)
		if !cached {
			var err error
			divergence, err = git.GetDivergingCommits(ctx, repo, repo.DefaultBranch, git.BranchPrefix+branchName)
			if err != nil {
				log.Error("GetDivergingCommits: %v", err)
			} else {
				if err = putDivergenceFromCache(repo.ID, dbBranch.Name, divergence); err != nil {
					log.Error("putDivergenceFromCache: %v", err)
				}
			}
		}
	}

	if divergence == nil {
		// tolerate the error that we cannot get divergence
		divergence = &git.DivergeObject{Ahead: -1, Behind: -1}
	}

	pr, err := issues_model.GetLatestPullRequestByHeadInfo(ctx, repo.ID, branchName)
	if err != nil {
		return nil, fmt.Errorf("GetLatestPullRequestByHeadInfo: %v", err)
	}
	headCommit := dbBranch.CommitID

	mergeMovedOn := false
	if pr != nil {
		pr.HeadRepo = repo
		if err := pr.LoadIssue(ctx); err != nil {
			return nil, fmt.Errorf("LoadIssue: %v", err)
		}
		if repo, ok := repoIDToRepo[pr.BaseRepoID]; ok {
			pr.BaseRepo = repo
		} else if err := pr.LoadBaseRepo(ctx); err != nil {
			return nil, fmt.Errorf("LoadBaseRepo: %v", err)
		} else {
			repoIDToRepo[pr.BaseRepoID] = pr.BaseRepo
		}
		pr.Issue.Repo = pr.BaseRepo

		if pr.HasMerged {
			baseGitRepo, ok := repoIDToGitRepo[pr.BaseRepoID]
			if !ok {
				baseGitRepo, err = git.OpenRepository(ctx, pr.BaseRepo)
				if err != nil {
					return nil, fmt.Errorf("OpenRepository: %v", err)
				}
				defer baseGitRepo.Close()
				repoIDToGitRepo[pr.BaseRepoID] = baseGitRepo
			}
			pullCommit, err := baseGitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
			if err != nil && !git.IsErrNotExist(err) {
				return nil, fmt.Errorf("GetBranchCommitID: %v", err)
			}
			if err == nil && headCommit != pullCommit {
				// the head has moved on from the merge - we shouldn't delete
				mergeMovedOn = true
			}
		}
	}

	isIncluded := divergence.Ahead == 0 && repo.DefaultBranch != branchName
	return &Branch{
		DBBranch:          dbBranch,
		IsProtected:       isProtected,
		HasMergeQueue:     isProtected && p.RequireMergeQueue,
		CanDelete:         canDelete,
		IsIncluded:        isIncluded,
		CommitsAhead:      divergence.Ahead,
		CommitsBehind:     divergence.Behind,
		LatestPullRequest: pr,
		MergeMovedOn:      mergeMovedOn,
	}, nil
}

// isReservedMergeQueueBranchName reports whether name would conflict with the
// internal refs/heads namespace used by the merge queue.
func isReservedMergeQueueBranchName(name string) bool {
	prefix := setting.Repository.PullRequest.MergeQueueBranchPrefix
	if prefix == "" {
		return false
	}
	return name == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(name, prefix)
}

// checkBranchName validates branch name with existing repository branches
func checkBranchName(ctx context.Context, repo git.RepositoryFacade, name, renameFrom string) error {
	if name != renameFrom && isReservedMergeQueueBranchName(name) {
		return git_model.ErrBranchNameConflict{BranchName: strings.TrimSuffix(setting.Repository.PullRequest.MergeQueueBranchPrefix, "/")}
	}
	_, err := git.WalkShowRef(ctx, repo, gitcmd.TrustedCmdArgs{git.BranchPrefix}, 0, 0, func(_, refName string) error {
		branchRefName := strings.TrimPrefix(refName, git.BranchPrefix)
		switch {
		case branchRefName == renameFrom:
			return nil
		case branchRefName == name:
			return git_model.ErrBranchAlreadyExists{
				BranchName: name,
			}
		// If branchRefName like "a/b" but we want to create a branch named a then we have a conflict
		case strings.HasPrefix(branchRefName, name+"/"):
			return git_model.ErrBranchNameConflict{
				BranchName: branchRefName,
			}
			// Conversely if branchRefName like "a" but we want to create a branch named "a/b" then we also have a conflict
		case strings.HasPrefix(name, branchRefName+"/"):
			return git_model.ErrBranchNameConflict{
				BranchName: branchRefName,
			}
		}
		return nil
	})
	return err
}

// SyncBranchesToDB sync the branch information in the database.
// It will check whether the branches of the repository have never been synced before.
// If so, it will sync all branches of the repository.
// Otherwise, it will sync the branches that need to be updated.
// It also initializes an empty repository and repairs a default branch missing in git.
func SyncBranchesToDB(ctx context.Context, repo *repo_model.Repository, pusherID int64, gitRepo *git.Repository, branchNames []string) error {
	// Some designs that make the code look strange but are made for performance optimization purposes:
	// 1. Sync branches in a batch to reduce the number of DB queries.
	// 2. Lazy load commit information since it may be not necessary.
	// 3. Exit early if synced all branches of git repo when there's no branch in DB.
	// 4. Check the branches in DB if they are already synced.
	//
	// If the user pushes many branches at once, the Git hook will call the internal API in batches, rather than all at once.
	// See https://github.com/go-gitea/gitea/blob/cb52b17f92e2d2293f7c003649743464492bca48/cmd/hook.go#L27
	// For the first batch, it will hit optimization 3.
	// For other batches, it will hit optimization 4.

	// In case there are concurrent pushes, we need to lock the sync operation for the same repository
	// and always use the latest branch information in the database.
	releaser, err := globallock.Lock(ctx, fmt.Sprintf("repo_branch_sync_%d", repo.ID))
	if err != nil {
		return err
	}
	defer releaser()

	wasEmpty, oldDefaultBranch := repo.IsEmpty, repo.DefaultBranch
	err = db.WithTx(ctx, func(ctx context.Context) error {
		if err := SyncDefaultBranch(ctx, repo, gitRepo); err != nil {
			return err
		}
		dbBranches, err := git_model.GetBranches(ctx, repo.ID, branchNames, true)
		if err != nil {
			return fmt.Errorf("git_model.GetBranches: %v", err)
		}

		if len(dbBranches) == 0 {
			// if user haven't visited UI but directly push to a branch after upgrading from 1.20 -> 1.21,
			// we cannot simply insert the branch but need to check we have branches or not
			hasAnyActiveBranch, err := db.Exist[git_model.Branch](ctx, git_model.FindBranchOptions{
				RepoID:          repo.ID,
				IsDeletedBranch: optional.Some(false),
			}.ToConds())
			if err != nil {
				return err
			}
			if !hasAnyActiveBranch {
				if _, _, err = repo_module.SyncRepoBranchesWithRepo(ctx, repo, gitRepo, pusherID); err != nil {
					return fmt.Errorf("repo_module.SyncRepoBranchesWithRepo %d failed: %v", repo.ID, err)
				}
				return nil
			}
		}

		dbBranchMap := make(map[string]*git_model.Branch, len(dbBranches))
		for _, branch := range dbBranches {
			dbBranchMap[branch.Name] = branch
		}

		newBranches := make([]*git_model.Branch, 0, len(branchNames))

		for _, branchName := range branchNames {
			branch, existInDb := dbBranchMap[branchName]
			commit, err := gitRepo.GetCommit(ctx, git.RefNameFromBranch(branchName).String())
			if git.IsErrNotExist(err) {
				if existInDb && !branch.IsDeleted {
					if err := git_model.MarkBranchAsDeleted(ctx, repo.ID, branchName, pusherID); err != nil {
						log.Error("SyncBranchesToDB: mark branch %d:%s deleted: %v", repo.ID, branchName, err)
					}
				}
				continue
			} else if err != nil {
				log.Error("SyncBranchesToDB: get commit id of %s: %v", branchName, err)
				continue
			}
			if existInDb && branch.CommitID == commit.ID.String() && !branch.IsDeleted {
				continue
			}

			if existInDb {
				if _, err := git_model.UpdateBranch(ctx, repo.ID, pusherID, branchName, commit); err != nil {
					return fmt.Errorf("git_model.UpdateBranch %d:%s failed: %v", repo.ID, branchName, err)
				}
				continue
			}

			// if database have branches but not this branch, it means this is a new branch
			newBranches = append(newBranches, &git_model.Branch{
				RepoID:        repo.ID,
				Name:          branchName,
				CommitID:      commit.ID.String(),
				CommitMessage: commit.MessageTitle(),
				PusherID:      pusherID,
				CommitTime:    timeutil.TimeStamp(commit.Committer.When.Unix()),
			})
		}

		if len(newBranches) > 0 {
			return db.Insert(ctx, newBranches)
		}
		return nil
	})
	if err != nil {
		repo.IsEmpty, repo.DefaultBranch = wasEmpty, oldDefaultBranch
		return err
	}
	if !wasEmpty && repo.DefaultBranch == oldDefaultBranch && slices.Contains(branchNames, repo.DefaultBranch) {
		if err := git.SetDefaultBranch(ctx, repo, repo.DefaultBranch); err != nil {
			log.Error("SyncBranchesToDB: set HEAD of %s: %v", repo.FullName(), err)
		}
	}
	return nil
}

// SyncDefaultBranch picks a new default branch when the current one no longer exists in git.
// The caller must keep other branch syncs of the repository out, like SyncBranchesToDB does with its lock.
func SyncDefaultBranch(ctx context.Context, repo *repo_model.Repository, gitRepo *git.Repository) error {
	freshRepo, err := repo_model.GetRepositoryByID(ctx, repo.ID) // read under the caller's lock, the passed repo may be stale
	if err != nil {
		return err
	}
	repo.IsEmpty, repo.DefaultBranch = freshRepo.IsEmpty, freshRepo.DefaultBranch
	defaultBranch, err := findDefaultBranch(ctx, repo, gitRepo)
	if err != nil || defaultBranch == "" || (!repo.IsEmpty && defaultBranch == repo.DefaultBranch) {
		return err
	}
	if err = git.SetDefaultBranch(ctx, repo, defaultBranch); err != nil {
		return err
	}
	repo.IsEmpty, repo.DefaultBranch = false, defaultBranch
	return repo_model.UpdateRepositoryColsWithAutoTime(ctx, repo, "is_empty", "default_branch")
}

// findDefaultBranch matches GitLab's Gitaly GetDefaultBranch
func findDefaultBranch(ctx context.Context, repo *repo_model.Repository, gitRepo *git.Repository) (string, error) {
	for _, branch := range []string{repo.DefaultBranch, "main", "master"} {
		if _, err := gitRepo.GetBranchCommitID(ctx, branch); err == nil {
			return branch, nil
		} else if !errors.Is(err, util.ErrNotExist) {
			return "", err
		}
	}
	stdout, _, err := gitcmd.NewCommand("for-each-ref", "--count=1", "--format=%(refname:strip=2)", git.BranchPrefix).WithRepo(repo).RunStdString(ctx)
	return strings.TrimSuffix(stdout, "\n"), err
}

// CreateNewBranchFromCommit creates a new repository branch
func CreateNewBranchFromCommit(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, gitRepo *git.Repository, commitID, branchName string) (err error) {
	err = repo.MustNotBeArchived()
	if err != nil {
		return err
	}

	// Check if branch name can be used
	if err := checkBranchName(ctx, gitRepo, branchName, ""); err != nil {
		return err
	}
	if gitRepo.IsTagExist(ctx, branchName) {
		return release_service.ErrTagAlreadyExists{TagName: branchName}
	}

	if err := git.PushManaged(ctx, repo, repo, git.PushOptions{
		FromCommit: commitID,
		ToRefName:  git.BranchPrefix + branchName,
		Env:        repo_module.PushingEnvironment(doer, repo),
	}); err != nil {
		if git.IsErrPushOutOfDate(err) || git.IsErrPushRejected(err) {
			return err
		}
		return fmt.Errorf("push: %w", err)
	}
	return nil
}

// RenameBranch rename a branch
func RenameBranch(ctx context.Context, repo *repo_model.Repository, doer *user_model.User, from, to string) (string, error) {
	err := repo.MustNotBeArchived()
	if err != nil {
		return "", err
	}

	if from == to {
		return "target_exist", nil
	}
	if err := issues_model.CheckBranchNotQueuedForMerge(ctx, repo.ID, from); err != nil {
		return "", err
	}

	for _, branch := range []string{from, to} {
		if owned, err := pull_model.IsMergeQueueRef(ctx, repo.ID, git.RefNameFromBranch(branch)); err != nil || owned {
			return "", util.Iif(owned, git_model.ErrBranchIsProtected, err)
		}
	}

	if exist, _ := git_model.IsBranchExist(ctx, repo.ID, to); exist {
		return "target_exist", nil
	}
	if err := repo_model.CheckTagMutable(ctx, repo.ID, to); err != nil {
		return "", err
	}

	fromBranch, err := git_model.GetBranchExisting(ctx, repo.ID, from)
	if err != nil {
		if git_model.IsErrBranchNotExist(err) {
			return "from_not_exist", nil
		}
		return "", err
	}

	perm, err := access_model.GetDoerRepoPermission(ctx, repo, doer)
	if err != nil {
		return "", err
	}

	isDefault := from == repo.DefaultBranch
	if isDefault && !perm.IsAdmin() {
		return "", repo_model.ErrUserDoesNotHaveAccessToRepo{
			UserID:   doer.ID,
			RepoName: repo.LowerName,
		}
	}

	// If from == rule name, admins are allowed to modify them.
	if protectedBranch, err := git_model.GetProtectedBranchRuleByName(ctx, repo.ID, from); err != nil {
		return "", err
	} else if protectedBranch != nil && !perm.IsAdmin() {
		return "", repo_model.ErrUserDoesNotHaveAccessToRepo{
			UserID:   doer.ID,
			RepoName: repo.LowerName,
		}
	}

	// We also need to check if "to" matches with a protected branch rule.
	rule, err := git_model.GetFirstMatchProtectedBranchRule(ctx, repo.ID, to)
	if err != nil {
		return "", err
	}
	if rule != nil && !rule.CanUserPush(ctx, doer, perm) {
		return "", git_model.ErrBranchIsProtected
	}

	if err := checkBranchName(ctx, repo, to, from); err != nil {
		return "", err
	}

	release, err := globallock.Lock(ctx, pull_model.MergeQueueLockKey(repo.ID, from)) // a running queue pass of the old branch must not see it half renamed
	if err != nil {
		return "", err
	}
	defer release()

	if err := git_model.RenameBranch(ctx, repo, from, to, func(ctx context.Context, isDefault bool) error {
		err2 := git.RenameBranch(ctx, repo, from, to)
		if err2 != nil {
			return err2
		}

		if isDefault {
			err2 = git.SetDefaultBranch(ctx, repo, to)
			if err2 != nil {
				return err2
			}
		}

		return nil
	}); err != nil {
		return "", err
	}

	if isDefault {
		actions_service.SwitchSchedulesToDefaultBranch(ctx, repo, from)
	}

	notify_service.DeleteRef(ctx, doer, repo, git.RefNameFromBranch(from))
	notify_service.CreateRef(ctx, doer, repo, git.RefNameFromBranch(to), fromBranch.CommitID)

	return "", nil
}

// UpdateBranch moves a branch reference to the provided commit. permission check should be done before calling this function.
func UpdateBranch(ctx context.Context, repo *repo_model.Repository, gitRepo *git.Repository, doer *user_model.User, branchName, newCommitID, expectedOldCommitID string, force bool) error {
	branch, err := git_model.GetBranchExisting(ctx, repo.ID, branchName)
	if err != nil {
		return err
	}

	if expectedOldCommitID != "" {
		expectedID, err := gitRepo.ConvertToGitID(ctx, expectedOldCommitID)
		if err != nil {
			return fmt.Errorf("ConvertToGitID(old): %w", err)
		}
		if expectedID.String() != branch.CommitID {
			return util.NewInvalidArgumentErrorf("branch commit does not match [expected: %s, given: %s]", expectedID.String(), branch.CommitID)
		}
	}

	newID, err := gitRepo.ConvertToGitID(ctx, newCommitID)
	if err != nil {
		return fmt.Errorf("ConvertToGitID(new): %w", err)
	}
	newCommit, err := gitRepo.GetCommit(ctx, newID.String())
	if err != nil {
		return err
	}

	if newCommit.ID.String() == branch.CommitID {
		return nil
	}

	isForcePush, err := newCommit.IsForcePush(ctx, gitRepo, branch.CommitID)
	if err != nil {
		return err
	}
	if isForcePush && !force {
		return util.NewInvalidArgumentErrorf("Force push %s need a confirm force parameter", branchName)
	}

	pushOpts := git.PushOptions{
		FromCommit: newCommit.ID.String(),
		ToRefName:  git.BranchPrefix + branchName,
		Env:        repo_module.PushingEnvironment(doer, repo),
		Force:      isForcePush || force,
	}

	if expectedOldCommitID != "" {
		pushOpts.ForceWithLease = fmt.Sprintf("%s:%s", git.BranchPrefix+branchName, branch.CommitID)
	}

	// branch protection will be checked in the pre received hook, so that we don't need any check here
	return git.PushManaged(ctx, repo, repo, pushOpts)
}

var ErrBranchIsDefault = util.ErrorWrap(util.ErrPermissionDenied, "branch is default or pull request target")

func CanDeleteBranch(ctx context.Context, repo *repo_model.Repository, branchName string, doer *user_model.User) error {
	perm, err := access_model.GetDoerRepoPermission(ctx, repo, doer)
	if err != nil {
		return err
	}
	return CanDeleteBranchWithPermission(ctx, repo, branchName, doer, perm)
}

// CanDeleteBranchWithPermission checks whether a branch can be deleted using an already loaded repository permission.
func CanDeleteBranchWithPermission(ctx context.Context, repo *repo_model.Repository, branchName string, doer *user_model.User, permissionInRepo access_model.Permission) error {
	if branchName == repo.DefaultBranch || branchName == repo.GetPullRequestTargetBranch(ctx) {
		return ErrBranchIsDefault
	}
	if owned, err := pull_model.IsMergeQueueRef(ctx, repo.ID, git.RefNameFromBranch(branchName)); err != nil || owned {
		return util.Iif(owned, git_model.ErrBranchIsProtected, err)
	}
	if !permissionInRepo.CanWrite(unit.TypeCode) {
		return util.NewPermissionDeniedErrorf("permission denied to access repo %d unit %s", repo.ID, unit.TypeCode.LogString())
	}
	if err := issues_model.CheckBranchNotQueuedForMerge(ctx, repo.ID, branchName); err != nil {
		return err
	}

	protectedBranch, err := git_model.GetFirstMatchProtectedBranchRule(ctx, repo.ID, branchName)
	if err != nil {
		return err
	}
	if protectedBranch != nil {
		protectedBranch.Repo = repo
		if protectedBranch.CanUserDelete(ctx, doer, permissionInRepo) {
			return nil
		}
		return git_model.ErrBranchIsProtected
	}
	return nil
}

func deleteBranchInternal(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, branchName string, branchCommit *git.Commit) (branchExisted bool, err error) {
	activeInDB, err := git_model.IsBranchExist(ctx, repo.ID, branchName)
	if err != nil {
		return false, fmt.Errorf("IsBranchExist: %w", err)
	}

	// process the branch in db
	if activeInDB {
		if err := git_model.MarkBranchAsDeleted(ctx, repo.ID, branchName, doer.ID); err != nil {
			return false, err
		}
	}

	// process the branch in git
	if branchCommit != nil {
		err := git.DeleteBranch(ctx, repo, branchName, true)
		if err != nil {
			return false, fmt.Errorf("DeleteBranch: %w", err)
		}
		// since the branch existed in git, return branchExisted=true
		branchExisted = true
	} else {
		// the branch didn't exist in git, return activeInDB to indicate whether the branch was active in DB,
		// for consistency with that the user had seen on the web ui or in the branch list API response.
		branchExisted = activeInDB
	}

	return branchExisted, nil
}

// DeleteBranch delete branch
func DeleteBranch(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, gitRepo *git.Repository, branchName string) error {
	err := repo.MustNotBeArchived()
	if err != nil {
		return err
	}

	if err := CanDeleteBranch(ctx, repo, branchName, doer); err != nil {
		return err
	}

	branchCommit, err := gitRepo.GetBranchCommit(ctx, branchName)
	// branchCommit can be nil if the branch doesn't exist in git
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		return err
	}

	branchExisted, err := db.WithTx2(ctx, func(ctx context.Context) (bool, error) {
		return deleteBranchInternal(ctx, doer, repo, branchName, branchCommit)
	})
	if err != nil {
		return err
	}

	if !branchExisted {
		return git.ErrBranchNotExist{Name: branchName}
	}

	// Don't return error below this since the deletion has succeeded
	if branchCommit != nil {
		deleteBranchSuccessPostProcess(doer, repo, branchName, branchCommit)
	}
	return nil
}

func deleteBranchSuccessPostProcess(doer *user_model.User, repo *repo_model.Repository, branchName string, branchCommit *git.Commit) {
	objectFormat := git.ObjectFormatFromName(repo.ObjectFormatName)
	if err := PushUpdates(repo,
		&repo_module.PushUpdateOptions{
			RefFullName: git.RefNameFromBranch(branchName),
			OldCommitID: branchCommit.ID.String(),
			NewCommitID: objectFormat.EmptyObjectID().String(),
			PusherID:    doer.ID,
			PusherName:  doer.Name,
		}); err != nil {
		log.Error("PushUpdateOptions: %v", err)
	}
}

type BranchSyncOptions struct {
	RepoID int64
}

// branchSyncQueue represents a queue to handle branch sync jobs.
var branchSyncQueue *queue.WorkerPoolQueue[*BranchSyncOptions]

func handlerBranchSync(items ...*BranchSyncOptions) []*BranchSyncOptions {
	for _, opts := range items {
		_, err := repo_module.SyncRepoBranches(graceful.GetManager().ShutdownContext(), opts.RepoID, 0)
		if err != nil {
			log.Error("syncRepoBranches [%d] failed: %v", opts.RepoID, err)
		}
	}
	return nil
}

func addRepoToBranchSyncQueue(repoID int64) error {
	return branchSyncQueue.Push(&BranchSyncOptions{
		RepoID: repoID,
	})
}

func initBranchSyncQueue(ctx context.Context) error {
	branchSyncQueue = queue.CreateUniqueQueue(ctx, "branch_sync", handlerBranchSync)
	if branchSyncQueue == nil {
		return errors.New("unable to create branch_sync queue")
	}
	go graceful.GetManager().RunWithCancel(branchSyncQueue)

	return nil
}

func AddAllRepoBranchesToSyncQueue(ctx context.Context) error {
	if err := db.Iterate(ctx, builder.Eq{"is_empty": false}, func(ctx context.Context, repo *repo_model.Repository) error {
		return addRepoToBranchSyncQueue(repo.ID)
	}); err != nil {
		return fmt.Errorf("run sync all branches failed: %v", err)
	}
	return nil
}

func SetRepoDefaultBranch(ctx context.Context, repo *repo_model.Repository, newBranchName string) error {
	if repo.DefaultBranch == newBranchName {
		return nil
	}

	if exist, _ := git_model.IsBranchExist(ctx, repo.ID, newBranchName); !exist {
		return git_model.ErrBranchNotExist{
			BranchName: newBranchName,
		}
	}

	oldDefaultBranchName := repo.DefaultBranch
	repo.DefaultBranch = newBranchName
	if err := db.WithTx(ctx, func(ctx context.Context) error {
		if err := repo_model.UpdateDefaultBranch(ctx, repo); err != nil {
			return err
		}

		return git.SetDefaultBranch(ctx, repo, newBranchName)
	}); err != nil {
		return err
	}

	actions_service.SwitchSchedulesToDefaultBranch(ctx, repo, oldDefaultBranchName)

	if !repo.IsEmpty {
		if err := AddRepoToLicenseUpdaterQueue(&LicenseUpdaterOptions{
			RepoID: repo.ID,
		}); err != nil {
			log.Error("AddRepoToLicenseUpdaterQueue: %v", err)
		}
	}

	// clear divergence cache
	if err := DelRepoDivergenceFromCache(ctx, repo.ID); err != nil {
		log.Error("DelRepoDivergenceFromCache: %v", err)
	}

	notify_service.ChangeDefaultBranch(ctx, repo)

	return nil
}

// BranchDivergingInfo contains the information about the divergence of a head branch to the base branch.
type BranchDivergingInfo struct {
	// whether the base branch contains new commits which are not in the head branch
	BaseHasNewCommits bool

	// behind/after are number of commits that the head branch is behind/after the base branch, it's 0 if it's unable to calculate.
	// there could be a case that BaseHasNewCommits=true while the behind/after are both 0 (unable to calculate).
	HeadCommitsBehind int
	HeadCommitsAhead  int
}

// GetBranchDivergingInfo returns the information about the divergence of a patch branch to the base branch.
func GetBranchDivergingInfo(ctx reqctx.RequestContext, baseRepo *repo_model.Repository, baseBranch string, headRepo *repo_model.Repository, headBranch string) (*BranchDivergingInfo, error) {
	headGitBranch, err := git_model.GetBranchExisting(ctx, headRepo.ID, headBranch)
	if err != nil {
		return nil, err
	}
	baseGitBranch, err := git_model.GetBranchExisting(ctx, baseRepo.ID, baseBranch)
	if err != nil {
		return nil, err
	}

	info := &BranchDivergingInfo{}
	if headGitBranch.CommitID == baseGitBranch.CommitID {
		return info, nil
	}

	// if the fork repo has new commits, this call will fail because they are not in the base repo
	// exit status 128 - fatal: Invalid symmetric difference expression aaaaaaaaaaaa...bbbbbbbbbbbb
	// so at the moment, we first check the update time, then check whether the fork branch has base's head
	diff, err := git.GetDivergingCommits(ctx, baseRepo, baseGitBranch.CommitID, headGitBranch.CommitID)
	if err != nil {
		info.BaseHasNewCommits = baseGitBranch.UpdatedUnix > headGitBranch.UpdatedUnix
		if headRepo.IsFork && info.BaseHasNewCommits {
			return info, nil
		}
		// if the base's update time is before the fork, check whether the base's head is in the fork
		headGitRepo, err := git.RepositoryFromRequestContext(ctx, headRepo)
		if err != nil {
			return nil, err
		}
		headCommit, err := headGitRepo.GetCommit(ctx, headGitBranch.CommitID)
		if err != nil {
			return nil, err
		}
		baseCommitID, err := git.NewIDFromString(baseGitBranch.CommitID)
		if err != nil {
			return nil, err
		}
		hasPreviousCommit, _ := headCommit.HasPreviousCommit(ctx, headGitRepo, baseCommitID)
		info.BaseHasNewCommits = !hasPreviousCommit
		return info, nil
	}

	info.HeadCommitsBehind, info.HeadCommitsAhead = diff.Behind, diff.Ahead
	info.BaseHasNewCommits = info.HeadCommitsBehind > 0
	return info, nil
}

func DeleteBranchAfterMergeIfNeeded(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, pr *issues_model.PullRequest, userOption *bool) {
	if shouldDelete, err := pull_service.ShouldDeleteBranchAfterMerge(ctx, doer, userOption, repo, pr); err != nil {
		log.Error("ShouldDeleteBranchAfterMerge: %v", err)
	} else if shouldDelete {
		if err := DeleteBranchAfterMerge(ctx, doer, pr.ID, nil); err != nil {
			log.Error("DeleteBranchAfterMerge: %v", err)
		}
	}
}

func DeleteBranchAfterMerge(ctx context.Context, doer *user_model.User, prID int64, outFullBranchName *string) error {
	pr, err := issues_model.GetPullRequestByID(ctx, prID)
	if err != nil {
		return err
	}
	if err = pr.LoadIssue(ctx); err != nil {
		return err
	}
	if err = pr.LoadBaseRepo(ctx); err != nil {
		return err
	}
	if err := pr.LoadHeadRepo(ctx); err != nil {
		return err
	}
	if pr.HeadRepo == nil {
		// Forked repository has already been deleted
		return util.ErrorWrapTranslatable(util.ErrNotExist, "repo.branch.deletion_failed", "(deleted-repo):"+pr.HeadBranch)
	}
	if err = pr.HeadRepo.LoadOwner(ctx); err != nil {
		return err
	}

	fullBranchName := pr.HeadRepo.FullName() + ":" + pr.HeadBranch
	if outFullBranchName != nil {
		*outFullBranchName = fullBranchName
	}

	errFailedToDelete := func(err error) error {
		return util.ErrorWrapTranslatable(err, "repo.branch.deletion_failed", fullBranchName)
	}

	// Don't clean up unmerged and unclosed PRs and agit PRs
	if !pr.HasMerged && !pr.Issue.IsClosed && pr.Flow != issues_model.PullRequestFlowGithub {
		return errFailedToDelete(util.ErrUnprocessableContent)
	}

	// Don't clean up when there are other PR's that use this branch as head branch.
	exist, err := issues_model.HasUnmergedPullRequestsByHeadInfo(ctx, pr.HeadRepoID, pr.HeadBranch)
	if err != nil {
		return err
	}
	if exist {
		return errFailedToDelete(util.ErrUnprocessableContent)
	}

	if err := CanDeleteBranch(ctx, pr.HeadRepo, pr.HeadBranch, doer); err != nil {
		if errors.Is(err, util.ErrPermissionDenied) {
			return errFailedToDelete(err)
		}
		return err
	}

	gitBaseRepo, err := git.OpenRepositoryFromContext(ctx, pr.BaseRepo)
	if err != nil {
		return err
	}
	defer gitBaseRepo.Close()

	gitHeadRepo, err := git.OpenRepositoryFromContext(ctx, pr.HeadRepo)
	if err != nil {
		return err
	}
	defer gitHeadRepo.Close()

	// Check if branch has no new commits
	headCommitID, err := gitBaseRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
	if err != nil {
		log.Error("GetRefCommitID: %v", err)
		return errFailedToDelete(err)
	}
	branchCommitID, err := gitHeadRepo.GetBranchCommitID(ctx, pr.HeadBranch)
	if err != nil {
		log.Error("GetBranchCommitID: %v", err)
		return errFailedToDelete(err)
	}
	if headCommitID != branchCommitID {
		return util.ErrorWrapTranslatable(util.ErrUnprocessableContent, "repo.branch.delete_branch_has_new_commits", fullBranchName)
	}

	err = DeleteBranch(ctx, doer, pr.HeadRepo, gitHeadRepo, pr.HeadBranch)
	if errors.Is(err, util.ErrPermissionDenied) || errors.Is(err, util.ErrNotExist) {
		return errFailedToDelete(err)
	}
	if err != nil {
		return err
	}

	// intentionally ignore the following error, since the branch has already been deleted successfully
	if err := issues_model.AddDeletePRBranchComment(ctx, doer, pr.BaseRepo, pr.Issue.ID, pr.HeadBranch); err != nil {
		log.Error("AddDeletePRBranchComment: %v", err)
	}
	return nil
}
