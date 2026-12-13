// Copyright 2014 The Gogs Authors. All rights reserved.
// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package context

import (
	"context"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"strings"

	asymkey_model "gitea.dev/models/asymkey"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	unit_model "gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/base"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/cachegroup"
	"gitea.dev/modules/git"
	"gitea.dev/modules/httplib"
	code_indexer "gitea.dev/modules/indexer/code"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	asymkey_service "gitea.dev/services/asymkey"
	"gitea.dev/services/issue"
	"gitea.dev/services/namespace"

	"github.com/editorconfig/editorconfig-core-go/v2"
)

// PullRequestContext contains context information for making a new pull request
type PullRequestContext struct {
	ctx *Context

	baseRepo, headRepo *repo_model.Repository

	canCreateNewPull    *bool
	defaultTargetBranch *string
}

func (prc *PullRequestContext) SameRepo() bool {
	return prc.baseRepo != nil && prc.headRepo != nil && prc.baseRepo.ID == prc.headRepo.ID
}

func (ctx *Context) DoerRepoPermission(repo *repo_model.Repository) (access_model.Permission, error) {
	return cache.GetWithContextCache(ctx, cachegroup.RepoUserPermission, access_model.RepoUserPermissionCacheKey(repo.ID, ctx.Doer),
		func(stdCtx context.Context, _key string) (access_model.Permission, error) {
			return access_model.GetDoerRepoPermission(stdCtx, repo, ctx.Doer)
		},
	)
}

func (prc *PullRequestContext) CanCreateNewPull() bool {
	if prc.canCreateNewPull != nil {
		return *prc.canCreateNewPull
	}
	ctx := prc.ctx
	can := ctx.IsSigned && prc.baseRepo.CanContentChange()
	if can {
		basePerm, err := ctx.DoerRepoPermission(prc.baseRepo)
		if err != nil {
			log.Error("CanCreateNewPull: %v", err)
			return false
		}
		headPerm, err := ctx.DoerRepoPermission(prc.headRepo)
		if err != nil {
			log.Error("CanCreateNewPull: %v", err)
			return false
		}
		restriction := prc.baseRepo.MustGetUnit(ctx, unit_model.TypePullRequests).PullRequestsConfig().CreationRestriction
		can = issue.CheckCreationRestriction(basePerm, unit_model.TypePullRequests, restriction) == nil &&
			(basePerm.CanWrite(unit_model.TypePullRequests) || headPerm.CanWrite(unit_model.TypeCode) || repo_model.HasForkedRepo(ctx, ctx.Doer.ID, prc.baseRepo.ID))
	}
	prc.canCreateNewPull = &can
	return can
}

// CompareHeadRef formats the head side of a compare link, "owner/repo:branch" is only needed when a fork can share its base repo's owner
func CompareHeadRef(baseRepo, headRepo *repo_model.Repository, headBranch string) string {
	if baseRepo.ID == headRepo.ID /* same repo */ {
		return headBranch
	} else if baseRepo.OwnerID == headRepo.OwnerID /* same owner */ {
		return headRepo.FullName() + ":" + headBranch
	}
	// not the same owner: if there can be multiple forks in one owner, we still need the full name
	if setting.Repository.AllowForkIntoSameOwner {
		return headRepo.FullName() + ":" + headBranch
	}
	// if there is only one fork in the different owner, we only need the owner's name for the head ref
	return headRepo.OwnerName + ":" + headBranch
}

func (prc *PullRequestContext) MakeDefaultCompareLink(headBranch string) string {
	return prc.baseRepo.Link() + "/compare/" +
		util.PathEscapeSegments(prc.DefaultTargetBranch()) + "..." +
		util.PathEscapeSegments(CompareHeadRef(prc.baseRepo, prc.headRepo, headBranch))
}

func (prc *PullRequestContext) DefaultTargetBranch() string {
	if prc.defaultTargetBranch != nil {
		return *prc.defaultTargetBranch
	}
	branchName := prc.baseRepo.GetPullRequestTargetBranch(prc.ctx)
	prc.defaultTargetBranch = &branchName
	return branchName
}

// Repository contains information to operate a repository
type Repository struct {
	Permission access_model.Permission

	Repository *repo_model.Repository
	Owner      *user_model.User

	RepoLink string
	GitRepo  *git.Repository

	// RefFullName is the full ref name that the user is viewing
	RefFullName git.RefName
	BranchName  string // it is the RefFullName's short name if its type is "branch"
	TreePath    string

	// Commit it is always set to the commit for the branch or tag, or just the commit that the user is viewing
	Commit       *git.Commit
	CommitID     string
	CommitsCount int64

	PullRequestCtx *PullRequestContext
}

// CanWriteToBranch checks if the branch is writable by the user
func (r *Repository) CanWriteToBranch(ctx context.Context, user *user_model.User, branch string) bool {
	return issues_model.CanMaintainerWriteToBranch(ctx, r.Permission, branch, user)
}

// CanCreateBranch returns true if repository is editable and user has proper access level.
func (r *Repository) CanCreateBranch() bool {
	return r.Permission.CanWrite(unit_model.TypeCode) && r.Repository.CanContentChange()
}

func (r *Repository) GetObjectFormat() git.ObjectFormat {
	return git.ObjectFormatFromName(r.Repository.ObjectFormatName)
}

// RepoMustNotBeArchived checks if a repo is archived
func RepoMustNotBeArchived() func(ctx *Context) {
	return func(ctx *Context) {
		if ctx.Repo.Repository.IsArchived {
			ctx.NotFound()
		}
	}
}

type CommitFormOptions struct {
	NeedFork bool

	TargetRepo       *repo_model.Repository
	TargetFormAction string

	WillSubmitToFork bool

	CanCommitToBranch        bool
	DenyCommitToBranchReason template.HTML

	WillSign              bool
	SigningKeyFormDisplay string
	WontSignReason        string

	CanCreatePullRequest     bool
	CanCreateBasePullRequest bool
}

func PrepareCommitFormOptions(ctx *Context, doer *user_model.User, targetRepo *repo_model.Repository, doerRepoPerm access_model.Permission, refName git.RefName) (*CommitFormOptions, error) {
	if !refName.IsBranch() {
		// it shouldn't happen because middleware already checks
		return nil, util.NewInvalidArgumentErrorf("ref %q is not a branch", refName)
	}

	originRepo := targetRepo
	branchName := refName.ShortName()
	// TODO: CanMaintainerWriteToBranch is a bad name, but it really does what "CanWriteToBranch" does
	if !issues_model.CanMaintainerWriteToBranch(ctx, doerRepoPerm, branchName, doer) {
		targetRepo = repo_model.GetForkedRepo(ctx, doer.ID, targetRepo.ID)
		if targetRepo == nil {
			return &CommitFormOptions{NeedFork: true}, nil
		}
		// now, we get our own forked repo; it must be writable by us.
	}

	err := targetRepo.GetBaseRepo(ctx)
	if err != nil {
		return nil, err
	}

	protectedBranch, err := git_model.GetFirstMatchProtectedBranchRule(ctx, targetRepo.ID, branchName)
	if err != nil {
		return nil, err
	}
	canPushWithProtection := true
	protectionRequireSigned := false
	if protectedBranch != nil {
		protectedBranch.Repo = targetRepo
		canPushWithProtection = protectedBranch.CanUserPush(ctx, doer, doerRepoPerm)
		protectionRequireSigned = protectedBranch.RequireSignedCommits
		// If branch-wide push is restricted, allow direct commit when the
		// URL-derived tree path matches an unprotected file pattern. The
		// pre-receive hook re-checks every path the commit actually touches
		// (e.g. rename source and destination).
		if !canPushWithProtection && ctx.Repo.TreePath != "" && protectedBranch.UnprotectedFilePatterns != "" {
			globs := protectedBranch.GetUnprotectedFilePatterns()
			if protectedBranch.IsUnprotectedFile(globs, ctx.Repo.TreePath) {
				canPushWithProtection = true
			}
		}
	}

	targetGitRepo, closer, err := git.RepositoryFromContextOrOpen(ctx, targetRepo)
	if err != nil {
		return nil, err
	}
	defer closer.Close()

	willSign, signKey, _, err := asymkey_service.SignCRUDAction(ctx, doer, targetGitRepo, refName.String())
	wontSignReason := ""
	if errWontSign, ok := err.(*asymkey_service.ErrWontSign); ok {
		wontSignReason = string(errWontSign.Reason)
	} else if err != nil {
		return nil, err
	}

	canCreateBasePullRequest := targetRepo.BaseRepo != nil && targetRepo.BaseRepo.UnitEnabled(ctx, unit_model.TypePullRequests)
	canCreatePullRequest := targetRepo.UnitEnabled(ctx, unit_model.TypePullRequests) || canCreateBasePullRequest

	opts := &CommitFormOptions{
		TargetRepo: targetRepo,

		WillSubmitToFork: targetRepo.ID != originRepo.ID,

		WillSign:              willSign,
		SigningKeyFormDisplay: asymkey_model.GetDisplaySigningKey(signKey),
		WontSignReason:        wontSignReason,

		CanCreatePullRequest:     canCreatePullRequest,
		CanCreateBasePullRequest: canCreateBasePullRequest,
	}

	editorAction := ctx.PathParam("editor_action")
	editorPathParamRemaining := util.PathEscapeSegments(branchName) + "/" + util.PathEscapeSegments(ctx.Repo.TreePath)

	opts.CanCommitToBranch = false
	if opts.WillSubmitToFork {
		opts.DenyCommitToBranchReason = ctx.Locale.Tr("repo.editor.no_write_permission")
		// there is only "default branch" in forked repo, we will use "from_base_branch" to get a new branch from base repo
		editorPathParamRemaining = util.PathEscapeSegments(targetRepo.DefaultBranch) + "/" + util.PathEscapeSegments(ctx.Repo.TreePath) + "?from_base_branch=" + url.QueryEscape(branchName)
	} else {
		// if the user is committing to the same repo, we need to check if the branch is protected and if the user can push to it
		if !targetRepo.CanContentChange() {
			opts.DenyCommitToBranchReason = ctx.Locale.Tr("repo.editor.repo_not_editable")
		} else if !canPushWithProtection {
			opts.DenyCommitToBranchReason = ctx.Locale.Tr("repo.editor.branch_is_protected")
		} else if protectionRequireSigned && !willSign {
			opts.DenyCommitToBranchReason = ctx.Locale.Tr("repo.editor.require_signed_commit")
		} else {
			opts.CanCommitToBranch = true
		}
	}

	if editorAction == "_cherrypick" {
		opts.TargetFormAction = targetRepo.Link() + "/" + editorAction + "/" + ctx.PathParam("sha") + "/" + editorPathParamRemaining
	} else {
		opts.TargetFormAction = targetRepo.Link() + "/" + editorAction + "/" + editorPathParamRemaining
	}
	if ctx.Req.URL.RawQuery != "" {
		opts.TargetFormAction += util.Iif(strings.Contains(opts.TargetFormAction, "?"), "&", "?") + ctx.Req.URL.RawQuery
	}
	return opts, nil
}

// CanUseTimetracker returns whether a user can use the timetracker.
func (r *Repository) CanUseTimetracker(ctx context.Context, issue *issues_model.Issue, user *user_model.User) bool {
	// Checking for following:
	// 1. Is timetracker enabled
	// 2. Is the user a contributor, admin, poster or assignee and do the repository policies require this?
	isAssigned, _ := issues_model.IsUserAssignedToIssue(ctx, issue, user.ID)
	return r.Repository.IsTimetrackerEnabled(ctx) && (!r.Repository.AllowOnlyContributorsToTrackTime(ctx) ||
		r.Permission.CanWriteIssuesOrPulls(issue.IsPull) || issue.IsPoster(user.ID) || isAssigned)
}

// CanCreateIssueDependencies returns whether or not a user can create dependencies.
func (r *Repository) CanCreateIssueDependencies(ctx context.Context, user *user_model.User, isPull bool) bool {
	return r.Repository.IsDependenciesEnabled(ctx) && r.Permission.CanWriteIssuesOrPulls(isPull)
}

// GetCommitGraphsCount returns cached commit count for current view
func (r *Repository) GetCommitGraphsCount(ctx context.Context, hidePRRefs bool, refs, files []string) (int64, error) {
	refFileKey := strings.Join(refs, "\x00") + "\x00\x00" + strings.Join(files, "\x00")
	refFileKey = base.EncodeSha256(refFileKey)
	cacheKey := cache.SafeCacheKey(fmt.Sprintf("git-commits-graph-count:%d:%v", r.Repository.ID, hidePRRefs), refFileKey)
	return cache.GetInt64(cacheKey, func() (int64, error) {
		if len(refs) == 0 {
			return git.AllCommitsCount(ctx, r.Repository, hidePRRefs, files...)
		}
		return git.CommitsCount(ctx, r.Repository,
			git.CommitsCountOptions{
				Revision: refs,
				RelPath:  files,
			})
	})
}

// RefTypeNameSubURL makes a sub-url for the current ref (branch/tag/commit) field, for example:
// * "branch/master"
// * "tag/v1.0.0"
// * "commit/123456"
// It is usually used to construct a link like ".../src/{{RefTypeNameSubURL}}/{{PathEscapeSegments TreePath}}"
func (r *Repository) RefTypeNameSubURL() string {
	return r.RefFullName.RefWebLinkPath()
}

// GetEditorconfig returns the .editorconfig of the current commit, falling back to the default branch
func (r *Repository) GetEditorconfig(ctx context.Context) (cfg *editorconfig.Editorconfig, warning, err error) {
	if r.GitRepo == nil {
		return nil, nil, nil
	}

	commit := r.Commit
	if commit == nil {
		commit, err = r.GitRepo.GetBranchCommit(ctx, r.Repository.DefaultBranch)
		if err != nil {
			return nil, nil, err
		}
	}
	treeEntry, err := commit.GetTreeEntryByPath(ctx, r.GitRepo, ".editorconfig")
	if err != nil {
		return nil, nil, err
	}
	if treeEntry.Blob(r.GitRepo).Size(ctx) >= setting.UI.MaxDisplayFileSize {
		return nil, nil, git.ErrNotExist{ID: "", RelPath: ".editorconfig"}
	}
	reader, err := treeEntry.Blob(r.GitRepo).DataAsync(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer reader.Close()
	return editorconfig.ParseGraceful(reader)
}

// RetrieveBaseRepo retrieves base repository
func RetrieveBaseRepo(ctx *Context, repo *repo_model.Repository) {
	// Non-fork repository will not return error in this method.
	if err := repo.GetBaseRepo(ctx); err != nil {
		if repo_model.IsErrRepoNotExist(err) {
			repo.IsFork = false
			repo.ForkID = 0
			return
		}
		ctx.ServerErrorAuto(err)
		return
	} else if err = repo.BaseRepo.LoadOwner(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
}

// RetrieveTemplateRepo retrieves template repository used to generate this repository
func RetrieveTemplateRepo(ctx *Context, repo *repo_model.Repository) {
	// Non-generated repository will not return error in this method.
	templateRepo, err := repo_model.GetTemplateRepo(ctx, repo)
	if err != nil {
		if repo_model.IsErrRepoNotExist(err) {
			repo.TemplateID = 0
			return
		}
		ctx.ServerErrorAuto(err)
		return
	} else if err = templateRepo.LoadOwner(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	perm, err := access_model.GetDoerRepoPermission(ctx, templateRepo, ctx.Doer)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if !perm.CanRead(unit_model.TypeCode) {
		repo.TemplateID = 0
	}
}

// ComposeGoGetImport returns go-get-import meta content.
func ComposeGoGetImport(ctx context.Context, owner, repo string) string {
	curAppURL, _ := url.Parse(httplib.GuessCurrentAppURL(ctx))
	return path.Join(curAppURL.Host, setting.AppSubURL, url.PathEscape(owner), url.PathEscape(repo))
}

// ComposeGoGetCloneURL returns the clone URL for the go-import meta content.
func ComposeGoGetCloneURL(ctx *Context, owner, repo string) string {
	useSSH := setting.Repository.GoGetCloneURLProtocol == "ssh" || (setting.Repository.DisableHTTPGit && !setting.SSH.Disabled)
	if useSSH {
		return repo_model.ComposeSSHCloneURI(ctx.Doer, owner, repo)
	}
	return repo_model.ComposeHTTPSCloneURL(ctx, owner, repo)
}

// EarlyResponseForGoGetMeta responses appropriate go-get meta with status 200
// if user does not have actual access to the requested repository,
// or the owner or repository does not exist at all.
// This is particular a workaround for "go get" command which does not respect
// .netrc file.
func EarlyResponseForGoGetMeta(ctx *Context) {
	username := ctx.PathParam("username")
	reponame := strings.TrimSuffix(ctx.PathParam("reponame"), ".git")
	if username == "" || reponame == "" {
		ctx.PlainText(http.StatusBadRequest, "invalid repository path")
		return
	}

	goImportContent := fmt.Sprintf("%s git %s", ComposeGoGetImport(ctx, username, reponame), ComposeGoGetCloneURL(ctx, username, reponame))
	htmlMeta := fmt.Sprintf(`<meta name="go-import" content="%s">`, html.EscapeString(goImportContent))
	ctx.PlainText(http.StatusOK, htmlMeta)
}

// repoRequestPrefix returns the escaped "/owner/name" part of the request path, or "/owner/group/.../name" if it went through groups
func repoRequestPrefix(ctx *Base) string {
	if m := namespace.MatchFromContext(ctx.Req.Context()); m != nil && !m.IsGroup {
		return m.Prefix
	}
	return "/" + url.PathEscape(ctx.PathParam("username")) + "/" + url.PathEscape(ctx.PathParam("reponame"))
}

// RedirectToRepo redirect to a differently-named repository
func RedirectToRepo(ctx *Base, redirectRepoID int64) {
	repo, err := repo_model.GetRepositoryByID(ctx, redirectRepoID)
	if err != nil {
		log.Error("GetRepositoryByID: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "GetRepositoryByID")
		return
	}

	// the flat alias does not reveal the group names of a repository the requester may not be able to read
	redirectPath := strings.Replace(
		ctx.Req.URL.EscapedPath(),
		repoRequestPrefix(ctx),
		"/"+url.PathEscape(repo.OwnerName)+"/"+url.PathEscape(repo.Name),
		1,
	)
	if ctx.Req.URL.RawQuery != "" {
		redirectPath += "?" + ctx.Req.URL.RawQuery
	}
	// Git client needs a 301 redirect by default to follow the new location
	// It's not documentated in git documentation, but it's the behavior of git client
	ctx.Redirect(path.Join(setting.AppSubURL, redirectPath), http.StatusMovedPermanently)
}

func repoAssignmentLegacy(ctx *Context, data *repoAssignmentPrepareDataStruct) {
	var err error
	repo := data.repo
	if err = repo.LoadOwner(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if ctx.DoerNeedTwoFactorAuth() {
		ctx.Repo.Permission = access_model.PermissionNoAccess()
	} else {
		ctx.Repo.Permission, err = access_model.GetDoerRepoPermission(ctx, repo, ctx.Doer)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}
	// publish them so code resolving the same repository or permission later in this request reuses them
	if c := cache.GetContextCache(ctx); c != nil {
		c.Put(cachegroup.Repository, repo.ID, repo)
		c.Put(cachegroup.RepoUserPermission, access_model.RepoUserPermissionCacheKey(repo.ID, ctx.Doer), ctx.Repo.Permission)
	}

	if !ctx.Repo.Permission.HasAnyUnitAccessOrPublicAccess() && !canWriteAsMaintainer(ctx) {
		if ctx.FormString("go-get") == "1" {
			EarlyResponseForGoGetMeta(ctx)
			return
		}
		ctx.NotFound()
		return
	}
	ctx.Data["Permission"] = &ctx.Repo.Permission

	if repo.IsMirror {
		pullMirror, err := repo_model.GetMirrorByRepoID(ctx, repo.ID)
		if err == nil {
			ctx.Data["PullMirror"] = pullMirror
		} else if err != repo_model.ErrMirrorNotExist {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	ctx.Repo.Repository = repo
	ctx.Data["RepoName"] = ctx.Repo.Repository.Name
	ctx.Data["IsEmptyRepo"] = ctx.Repo.Repository.IsEmpty
}

func InitRepoPullRequestCtx(ctx *Context, base, head *repo_model.Repository) {
	ctx.Repo.PullRequestCtx = &PullRequestContext{ctx: ctx}
	ctx.Repo.PullRequestCtx.baseRepo, ctx.Repo.PullRequestCtx.headRepo = base, head
	ctx.Data["PullRequestCtx"] = ctx.Repo.PullRequestCtx
}

type repoAssignmentPrepareDataStruct struct {
	ownerName string
	repoName  string
	repo      *repo_model.Repository
}

func repoAssignmentPreCheck(ctx *Context) {
	if ctx.Data["Repository"] != nil {
		setting.PanicInDevOrTesting("RepoAssignment should not be executed twice")
	}
	if ctx.Repo.GitRepo != nil {
		setting.PanicInDevOrTesting("RepoAssignment: GitRepo should be nil")
		_ = ctx.Repo.GitRepo.Close()
		ctx.Repo.GitRepo = nil
	}
}

func repoAssignmentPrepareData(ctx *Context) *repoAssignmentPrepareDataStruct {
	// HINT: here it doesn't handle ".wiki" extension, it is handled in repoAssignmentAutoRedirectWiki, need to be refactored in the future
	userName := ctx.PathParam("username")
	repoName := ctx.PathParam("reponame")
	repoName = strings.TrimSuffix(repoName, ".git")
	if setting.Other.EnableFeed {
		ctx.Data["EnableFeed"] = true
		repoName = strings.TrimSuffix(repoName, ".rss")
		repoName = strings.TrimSuffix(repoName, ".atom")
	}
	return &repoAssignmentPrepareDataStruct{ownerName: userName, repoName: repoName}
}

func repoAssignmentPrepareOwner(ctx *Context, data *repoAssignmentPrepareDataStruct) {
	var err error
	userName := data.ownerName
	// Check if the user is the same as the repository owner
	if ctx.IsSigned && strings.EqualFold(ctx.Doer.LowerName, userName) {
		ctx.Repo.Owner = ctx.Doer
	} else {
		ctx.Repo.Owner, err = user_model.GetUserByName(ctx, userName)
		if err != nil {
			if user_model.IsErrUserNotExist(err) {
				// go-get does not support redirects
				// https://github.com/golang/go/issues/19760
				if ctx.FormString("go-get") == "1" {
					EarlyResponseForGoGetMeta(ctx)
					return
				}

				if redirectUserID, err := user_model.LookupUserRedirect(ctx, userName); err == nil {
					RedirectToUser(ctx.Base, ctx.Doer, userName, redirectUserID)
				} else {
					ctx.ServerErrorAuto(err)
				}
			} else {
				ctx.ServerErrorAuto(err)
			}
			return
		}
	}
	ctx.ContextUser = ctx.Repo.Owner
	ctx.Data["ContextUser"] = ctx.ContextUser
}

func canSeeRepo(ctx *Context, repoName string) bool {
	repo, err := repo_model.GetRepositoryByOwnerAndName(ctx, ctx.Repo.Owner.Name, repoName)
	if err != nil {
		return false
	}
	perm, err := access_model.GetDoerRepoPermission(ctx, repo, ctx.Doer)
	return err == nil && perm.HasAnyUnitAccessOrPublicAccess()
}

func repoAssignmentAutoRedirectWiki(ctx *Context, data *repoAssignmentPrepareDataStruct) {
	repoName := data.repoName
	// redirect link to wiki
	if strings.HasSuffix(repoName, ".wiki") {
		// ctx.Req.URL.Path does not have the preceding appSubURL - any redirect must have this added
		// Now we happen to know that all of our paths are: /:username/:reponame/whatever_else
		originalRepoName := ctx.PathParam("reponame")
		redirectRepoName := strings.TrimSuffix(repoName, ".wiki")
		if m := namespace.MatchFromContext(ctx.Req.Context()); m != nil && m.Private && !canSeeRepo(ctx, redirectRepoName) {
			ctx.NotFound() // as for a missing group, else the redirect would tell that the repository is in the private group
			return
		}
		redirectRepoName += originalRepoName[len(redirectRepoName)+5:]
		prefix := repoRequestPrefix(ctx.Base)
		parentPrefix := prefix[:strings.LastIndexByte(prefix, '/')]
		redirectPath := strings.Replace(
			ctx.Req.URL.EscapedPath(),
			prefix,
			parentPrefix+"/"+url.PathEscape(redirectRepoName)+"/wiki",
			1,
		)
		if ctx.Req.URL.RawQuery != "" {
			redirectPath += "?" + ctx.Req.URL.RawQuery
		}
		ctx.Redirect(path.Join(setting.AppSubURL, redirectPath))
		return
	}
}

func repoAssignmentPrepareRepo(ctx *Context, data *repoAssignmentPrepareDataStruct) {
	repoName := data.repoName
	// Get repository.
	repo, err := repo_model.GetRepositoryByName(ctx, ctx.Repo.Owner.ID, repoName)
	if err != nil {
		if repo_model.IsErrRepoNotExist(err) {
			redirectRepoID, err := repo_model.LookupRedirect(ctx, ctx.Repo.Owner.ID, repoName)
			if err == nil {
				RedirectToRepo(ctx.Base, redirectRepoID)
			} else if repo_model.IsErrRedirectNotExist(err) {
				if ctx.FormString("go-get") == "1" {
					EarlyResponseForGoGetMeta(ctx)
					return
				}
				ctx.NotFound()
			} else {
				ctx.ServerErrorAuto(err)
			}
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}
	repo.Owner = ctx.Repo.Owner
	data.repo = repo
}

// repoAssignmentRedirectToCanonical answers a web GET through a stale group path, or through groups the repository is not in,
// with a redirect to the canonical path. It runs after the permission check, so the canonical path is not revealed to others.
func repoAssignmentRedirectToCanonical(ctx *Context, data *repoAssignmentPrepareDataStruct) {
	m := namespace.MatchFromContext(ctx.Req.Context())
	if m == nil || !m.ViaRedirect && m.GroupID == data.repo.GroupID || ctx.Req.Method != http.MethodGet && ctx.Req.Method != http.MethodHead {
		return
	}
	redirect := data.repo.Link()
	if ext := path.Ext(m.Prefix); ext == ".rss" || ext == ".atom" { // the prefix ends with the repository name and its feed suffix
		redirect += ext
	}
	redirect += strings.TrimPrefix(ctx.Req.URL.EscapedPath(), m.Prefix)
	if ctx.Req.URL.RawQuery != "" {
		redirect += "?" + ctx.Req.URL.RawQuery
	}
	ctx.Redirect(redirect, http.StatusTemporaryRedirect)
}

// repoLinkForRequest returns the canonical link for requests through the canonical path or the flat alias,
// and the requested path otherwise, so that links relative to the current page keep working
func repoLinkForRequest(ctx *Context, repo *repo_model.Repository) string {
	m := namespace.MatchFromContext(ctx.Req.Context())
	switch {
	case m == nil:
		return setting.AppSubURL + "/" + url.PathEscape(repo.OwnerName) + "/" + url.PathEscape(repo.Name)
	case !m.ViaRedirect && m.GroupID == repo.GroupID:
		return repo.Link()
	default:
		return setting.AppSubURL + m.Prefix
	}
}

func repoAssignmentPrepareTemplateData(ctx *Context, data *repoAssignmentPrepareDataStruct) {
	repo := data.repo
	ctx.Repo.RepoLink = repoLinkForRequest(ctx, repo)
	ctx.Data["RepoLink"] = ctx.Repo.RepoLink
	ctx.Data["FeedURL"] = ctx.Repo.RepoLink
	ctx.Data["CloneButtonOriginLink"] = repo.CloneLink(ctx, ctx.Doer) // CloneButtonOriginLink may be rewritten to the WikiCloneLink by the router middleware

	unit, err := ctx.Repo.Repository.GetUnit(ctx, unit_model.TypeExternalTracker)
	if err == nil {
		ctx.Data["RepoExternalIssuesLink"] = unit.ExternalTrackerConfig().ExternalTrackerURL
	}

	ctx.Data["NumTags"], err = db.Count[repo_model.Release](ctx, repo_model.FindReleasesOptions{
		IncludeDrafts: true,
		IncludeTags:   true,
		HasSha1:       optional.Some(true), // only draft releases which are created with existing tags
		RepoID:        ctx.Repo.Repository.ID,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["NumReleases"], err = db.Count[repo_model.Release](ctx, repo_model.FindReleasesOptions{
		// only show draft releases for users who can write, read-only users shouldn't see draft releases.
		IncludeDrafts: ctx.Repo.Permission.CanWrite(unit_model.TypeReleases),
		RepoID:        ctx.Repo.Repository.ID,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.Data["Title"] = repo.Owner.Name + "/" + repo.Name
	ctx.Data["PageTitleCommon"] = repo.Name + " - " + setting.AppName
	ctx.Data["Repository"] = repo
	ctx.Data["Owner"] = ctx.Repo.Repository.Owner
	ctx.Data["CanWriteCode"] = ctx.Repo.Permission.CanWrite(unit_model.TypeCode)
	ctx.Data["CanWriteIssues"] = ctx.Repo.Permission.CanWrite(unit_model.TypeIssues)
	ctx.Data["CanWritePulls"] = ctx.Repo.Permission.CanWrite(unit_model.TypePullRequests)
	ctx.Data["CanWriteActions"] = ctx.Repo.Permission.CanWrite(unit_model.TypeActions)

	canSignedUserFork, err := repo_module.CanUserForkRepo(ctx, ctx.Doer, ctx.Repo.Repository)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["CanSignedUserFork"] = canSignedUserFork

	userAndOrgForks, err := repo_model.GetForksByUserAndOrgs(ctx, ctx.Doer, ctx.Repo.Repository)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["UserAndOrgForks"] = userAndOrgForks

	// canSignedUserFork is true if the current user doesn't have a fork of this repo yet or
	// if he owns an org that doesn't have a fork of this repo yet
	// If multiple forks are available or if the user can fork to another account, but there is already a fork: open selection dialog
	ctx.Data["ShowForkModal"] = len(userAndOrgForks) > 1 || (canSignedUserFork && len(userAndOrgForks) > 0)

	ctx.Data["RepoSearchEnabled"] = setting.Indexer.RepoIndexerEnabled
	if setting.Indexer.RepoIndexerEnabled {
		ctx.Data["CodeIndexerUnavailable"] = !code_indexer.IsAvailable(ctx)
	}

	if ctx.IsSigned {
		watch, err := repo_model.GetWatch(ctx, ctx.Doer.ID, repo.ID)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		ctx.Data["RepoWatch"] = watch
		ctx.Data["IsStaringRepo"] = repo_model.IsStaring(ctx, ctx.Doer.ID, repo.ID)
	}

	if repo.IsFork {
		RetrieveBaseRepo(ctx, repo)
		if ctx.Written() {
			return
		}
	}

	if repo.IsGenerated() {
		RetrieveTemplateRepo(ctx, repo)
		if ctx.Written() {
			return
		}
	}
}

func repoAssignmentIsHomeOrSettings(ctx *Context, _ *repoAssignmentPrepareDataStruct) bool {
	repoLink := ctx.Repo.RepoLink
	return ctx.Link == repoLink ||
		strings.HasPrefix(ctx.Link+"/", repoLink+"/settings/") ||
		ctx.Link == repoLink+"/-/migrate/status"
}

func repoAssignmentAutoRedirectNotReady(ctx *Context, data *repoAssignmentPrepareDataStruct) {
	// Disable everything when the repo is being created
	if ctx.Repo.Repository.IsBeingCreated() || ctx.Repo.Repository.IsBroken() {
		if !repoAssignmentIsHomeOrSettings(ctx, data) {
			ctx.Redirect(ctx.Repo.RepoLink)
		}
		return
	}
}

func repoAssignmentPrepareGitRepo(ctx *Context, data *repoAssignmentPrepareDataStruct) {
	var err error
	repo := data.repo
	ctx.Repo.GitRepo, err = git.RepositoryFromRequestContextOrOpen(ctx, repo)
	if err != nil {
		if strings.Contains(err.Error(), "repository does not exist") || strings.Contains(err.Error(), "no such file or directory") {
			// A repository that is still being created (migrated or forked) does not have its
			// git data on disk yet, so opening it fails. This is expected and must not be
			// treated as a permanently broken repository.
			if ctx.Repo.Repository.IsBeingCreated() {
				return
			}
			log.Error("Repository %-v has a broken repository on the file system: %s Error: %v", ctx.Repo.Repository, ctx.Repo.Repository.FullName(), err)
			ctx.Repo.Repository.MarkAsBrokenEmpty()
			// Only allow access to base of repo or settings
			if !repoAssignmentIsHomeOrSettings(ctx, data) {
				ctx.Redirect(ctx.Repo.RepoLink)
			}
			return
		}
		ctx.ServerErrorAuto(err)
		return
	}
}

func repoAssignmentPrepareBranches(ctx *Context, data *repoAssignmentPrepareDataStruct) {
	if data.repo.IsEmpty {
		return
	}
	branchOpts := git_model.FindBranchOptions{
		RepoID:          ctx.Repo.Repository.ID,
		IsDeletedBranch: optional.Some(false),
		ListOptions:     db.ListOptionsAll,
	}
	branchesTotal, err := db.Count[git_model.Branch](ctx, branchOpts)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// non-empty repo should have at least 1 branch, so this repository's branches haven't been synced yet
	if branchesTotal == 0 { // fallback to do a sync immediately
		branchesTotal, err = repo_module.SyncRepoBranches(ctx, ctx.Repo.Repository.ID, 0)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	ctx.Data["BranchesCount"] = branchesTotal
}

func repoAssignmentPreparePullRequests(ctx *Context, data *repoAssignmentPrepareDataStruct) {
	repo := data.repo
	if repo.IsEmpty {
		return
	}
	// Pull request is allowed if this is a fork repository, and base repository accepts pull requests.
	if repo.BaseRepo != nil && repo.BaseRepo.AllowsPulls(ctx) {
		// TODO: this (and below) "BaseRepo" var is not clear and should be removed in the future
		ctx.Data["BaseRepo"] = repo.BaseRepo
		InitRepoPullRequestCtx(ctx, repo.BaseRepo, repo)
	} else if repo.AllowsPulls(ctx) {
		// Or, this is repository accepts pull requests between branches.
		ctx.Data["BaseRepo"] = repo
		InitRepoPullRequestCtx(ctx, repo, repo)
	}
}

func repoAssignmentPrepareRepoTransfer(ctx *Context, data *repoAssignmentPrepareDataStruct) {
	if ctx.Repo.Repository.Status == repo_model.RepositoryPendingTransfer {
		repoTransfer, err := repo_model.GetPendingRepositoryTransfer(ctx, ctx.Repo.Repository)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}

		if err := repoTransfer.LoadAttributes(ctx); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}

		ctx.Data["RepoTransfer"] = repoTransfer
		ctx.Data["CanUserAcceptOrRejectTransfer"] = ctx.Doer != nil && repoTransfer.CanUserAcceptOrRejectTransfer(ctx, ctx.Doer)
	}
}

// RepoAssignment returns a middleware to handle repository assignment
func RepoAssignment(ctx *Context) {
	repoAssignmentPreCheck(ctx)

	prepareData := repoAssignmentPrepareData(ctx)
	funcs := []func(ctx *Context, data *repoAssignmentPrepareDataStruct){
		repoAssignmentPrepareOwner,
		repoAssignmentAutoRedirectWiki,
		repoAssignmentPrepareRepo,
		repoAssignmentLegacy,
		repoAssignmentRedirectToCanonical,
		repoAssignmentPrepareTemplateData,
		repoAssignmentAutoRedirectNotReady,
		repoAssignmentPrepareGitRepo,
		repoAssignmentPrepareRepoTransfer,
		repoAssignmentPrepareBranches,
		repoAssignmentPreparePullRequests,
	}
	for _, f := range funcs {
		f(ctx, prepareData)
		if ctx.Written() {
			return
		}
	}
}

const headRefName = "HEAD"

func getRefNameFromPath(repo *Repository, path string, isExist func(string) bool) string {
	refName := ""
	parts := strings.Split(path, "/")
	for i, part := range parts {
		refName = strings.TrimPrefix(refName+"/"+part, "/")
		if isExist(refName) {
			repo.TreePath = strings.Join(parts[i+1:], "/")
			return refName
		}
	}
	return ""
}

func getRefNameLegacy(ctx *Base, repo *Repository, reqPath, extraRef string) (refName string, refType git.RefType, fallbackDefaultBranch bool) {
	reqRefPath := path.Join(extraRef, reqPath)
	reqRefPathParts := strings.Split(reqRefPath, "/")
	if refName := getRefName(ctx, repo, reqRefPath, git.RefTypeBranch); refName != "" {
		return refName, git.RefTypeBranch, false
	}
	if refName := getRefName(ctx, repo, reqRefPath, git.RefTypeTag); refName != "" {
		return refName, git.RefTypeTag, false
	}
	if git.IsStringValidObjectID(git.ObjectFormatFromName(repo.Repository.ObjectFormatName), reqRefPathParts[0]) {
		// FIXME: this logic is different from other types. Ideally, it should also try to GetCommit to check if it exists
		repo.TreePath = strings.Join(reqRefPathParts[1:], "/")
		return reqRefPathParts[0], git.RefTypeCommit, false
	}
	// FIXME: the old code falls back to default branch if "ref" doesn't exist, there could be an edge case:
	// "README?ref=no-such" would read the README file from the default branch, but the user might expect a 404
	repo.TreePath = reqPath
	return repo.Repository.DefaultBranch, git.RefTypeBranch, true
}

func getRefName(ctx *Base, repo *Repository, path string, refType git.RefType) string {
	switch refType {
	case git.RefTypeBranch:
		ref := getRefNameFromPath(repo, path, func(s string) bool {
			return repo.GitRepo.IsBranchExist(ctx, s)
		})
		if len(ref) == 0 {
			// check if ref is HEAD
			parts := strings.Split(path, "/")
			if parts[0] == headRefName {
				repo.TreePath = strings.Join(parts[1:], "/")
				return repo.Repository.DefaultBranch
			}

			// maybe it's a renamed branch
			return getRefNameFromPath(repo, path, func(s string) bool {
				b, exist, err := git_model.FindRenamedBranch(ctx, repo.Repository.ID, s)
				if err != nil {
					log.Error("FindRenamedBranch: %v", err)
					return false
				}

				if !exist {
					return false
				}

				ctx.Data["IsRenamedBranch"] = true
				ctx.Data["RenamedBranchName"] = b.To

				return true
			})
		}

		return ref
	case git.RefTypeTag:
		return getRefNameFromPath(repo, path, func(s string) bool {
			return repo.GitRepo.IsTagExist(ctx, s)
		})
	case git.RefTypeCommit:
		parts := strings.Split(path, "/")
		if git.IsStringValidObjectID(repo.GetObjectFormat(), parts[0], 7) {
			// FIXME: this logic is different from other types. Ideally, it should also try to GetCommit to check if it exists
			repo.TreePath = strings.Join(parts[1:], "/")
			return parts[0]
		}

		if parts[0] == headRefName {
			// HEAD ref points to last default branch commit
			commit, err := repo.GitRepo.GetBranchCommit(ctx, repo.Repository.DefaultBranch)
			if err != nil {
				return ""
			}
			repo.TreePath = strings.Join(parts[1:], "/")
			return commit.ID.String()
		}
	default:
		panic(fmt.Sprintf("Unrecognized ref type: %v", refType))
	}
	return ""
}

func repoRefFullName(typ git.RefType, shortName string) git.RefName {
	switch typ {
	case git.RefTypeBranch:
		return git.RefNameFromBranch(shortName)
	case git.RefTypeTag:
		return git.RefNameFromTag(shortName)
	case git.RefTypeCommit:
		return git.RefNameFromCommit(shortName)
	default:
		setting.PanicInDevOrTesting("Unknown RepoRefType: %v", typ)
		return git.RefNameFromBranch("main") // just a dummy result, it shouldn't happen
	}
}

func RepoRefByDefaultBranch() func(*Context) {
	return func(ctx *Context) {
		ctx.Repo.RefFullName = git.RefNameFromBranch(ctx.Repo.Repository.DefaultBranch)
		ctx.Repo.BranchName = ctx.Repo.Repository.DefaultBranch
		ctx.Repo.Commit, _ = ctx.Repo.GitRepo.GetBranchCommit(ctx, ctx.Repo.BranchName)
		ctx.Repo.CommitsCount, _ = git.GetCommitsCountCache(ctx, ctx.Repo.Repository, ctx.Repo.RefFullName, ctx.Repo.Commit)
		ctx.Data["RefFullName"] = ctx.Repo.RefFullName
		ctx.Data["BranchName"] = ctx.Repo.BranchName
		ctx.Data["CommitsCount"] = ctx.Repo.CommitsCount
	}
}

// RepoRefByType handles repository reference name for a specific type
// of repository reference
func RepoRefByType(detectRefType git.RefType) func(*Context) {
	return func(ctx *Context) {
		var err error
		refType := detectRefType
		if ctx.Repo.Repository.IsBeingCreated() || ctx.Repo.Repository.IsBroken() {
			return // no git repo, so do nothing, users will see a "migrating" UI provided by "migrate/migrating.tmpl", or empty repo guide
		}
		// Empty repository does not have reference information.
		if ctx.Repo.Repository.IsEmpty {
			// assume the user is viewing the (non-existent) default branch
			ctx.Repo.BranchName = ctx.Repo.Repository.DefaultBranch
			ctx.Repo.RefFullName = git.RefNameFromBranch(ctx.Repo.BranchName)
			// these variables are used by the template to "add/upload" new files
			ctx.Data["BranchName"] = ctx.Repo.BranchName
			ctx.Data["TreePath"] = ""
			return
		}

		// Get default branch.
		var refShortName string
		reqPath := ctx.PathParam("*")
		if reqPath == "" {
			refShortName = ctx.Repo.Repository.DefaultBranch
			if !git.IsBranchExist(ctx, ctx.Repo.Repository, refShortName) {
				brs, _, err := ctx.Repo.GitRepo.GetBranchNames(ctx, 0, 1)
				if err == nil && len(brs) != 0 {
					refShortName = brs[0]
				} else if len(brs) == 0 {
					log.Error("No branches in non-empty repository %s", ctx.Repo.Repository.FullName())
				} else {
					log.Error("GetBranches error: %v", err)
				}
			}
			ctx.Repo.RefFullName = git.RefNameFromBranch(refShortName)
			ctx.Repo.BranchName = refShortName
			ctx.Repo.Commit, err = ctx.Repo.GitRepo.GetBranchCommit(ctx, refShortName)
			if err == nil {
				ctx.Repo.CommitID = ctx.Repo.Commit.ID.String()
			} else {
				// if the repository is broken, we can continue to the handler code, to show "Settings -> Delete Repository" for end users
				log.Error("GetBranchCommit: %v", err)
			}
		} else { // there is a path in request
			guessLegacyPath := refType == ""
			fallbackDefaultBranch := false
			if guessLegacyPath {
				refShortName, refType, fallbackDefaultBranch = getRefNameLegacy(ctx.Base, ctx.Repo, reqPath, "")
			} else {
				refShortName = getRefName(ctx.Base, ctx.Repo, reqPath, refType)
			}
			ctx.Repo.RefFullName = repoRefFullName(refType, refShortName)
			isRenamedBranch, has := ctx.Data["IsRenamedBranch"].(bool)
			if isRenamedBranch && has {
				renamedBranchName := ctx.Data["RenamedBranchName"].(string) //nolint:forcetypeassert // must exist
				ctx.Flash.Info(ctx.Tr("repo.branch.renamed", refShortName, renamedBranchName))
				link := setting.AppSubURL + strings.Replace(ctx.Req.URL.EscapedPath(), util.PathEscapeSegments(refShortName), util.PathEscapeSegments(renamedBranchName), 1)
				ctx.Redirect(link)
				return
			}

			if refType == git.RefTypeBranch && git.IsBranchExist(ctx, ctx.Repo.Repository, refShortName) {
				ctx.Repo.BranchName = refShortName
				ctx.Repo.RefFullName = git.RefNameFromBranch(refShortName)

				ctx.Repo.Commit, err = ctx.Repo.GitRepo.GetBranchCommit(ctx, refShortName)
				if err != nil {
					ctx.ServerErrorAuto(err)
					return
				}
				ctx.Repo.CommitID = ctx.Repo.Commit.ID.String()
			} else if refType == git.RefTypeTag && git.IsTagExist(ctx, ctx.Repo.Repository, refShortName) {
				ctx.Repo.RefFullName = git.RefNameFromTag(refShortName)

				ctx.Repo.Commit, err = ctx.Repo.GitRepo.GetTagCommit(ctx, refShortName)
				if err != nil {
					ctx.ServerErrorAuto(err)
					return
				}
				ctx.Repo.CommitID = ctx.Repo.Commit.ID.String()
			} else if git.IsStringValidObjectID(ctx.Repo.GetObjectFormat(), refShortName, 7) {
				ctx.Repo.RefFullName = git.RefNameFromCommit(refShortName)
				ctx.Repo.CommitID = refShortName

				ctx.Repo.Commit, err = ctx.Repo.GitRepo.GetCommit(ctx, refShortName)
				if err != nil {
					ctx.ServerErrorAuto(err)
					return
				}
				// If short commit ID add canonical link header
				if len(refShortName) < ctx.Repo.GetObjectFormat().FullLength() {
					// FIXME: the dirty hack of "strings.Replace" should be fixed
					canonicalURL := strings.TrimSuffix(httplib.GuessCurrentAppURL(ctx), "/") + strings.Replace(ctx.Req.URL.RequestURI(), util.PathEscapeSegments(refShortName), url.PathEscape(ctx.Repo.Commit.ID.String()), 1)
					ctx.RespHeader().Set("Link", fmt.Sprintf(`<%s>; rel="canonical"`, canonicalURL))
				}
			} else {
				ctx.NotFound()
				return
			}

			if guessLegacyPath {
				// redirect from old URL scheme to new URL scheme
				// * /user2/repo1/commits/master => /user2/repo1/commits/branch/master
				// * /user2/repo1/src/master => /user2/repo1/src/branch/master
				// * /user2/repo1/src/README.md => /user2/repo1/src/branch/master/README.md (fallback to default branch)
				var redirect string
				refSubPath := "src"
				// remove the "/subpath/owner/repo/" prefix, the names are case-insensitive
				remainingLowerPath, cut := strings.CutPrefix(setting.AppSubURL+strings.ToLower(ctx.Req.URL.Path), strings.ToLower(ctx.Repo.RepoLink)+"/")
				if cut {
					refSubPath, _, _ = strings.Cut(remainingLowerPath, "/") // it could be "src" or "commits"
				}
				if fallbackDefaultBranch {
					redirect = fmt.Sprintf("%s/%s/%s/%s/%s", ctx.Repo.RepoLink, refSubPath, refType, util.PathEscapeSegments(refShortName), ctx.PathParamRaw("*"))
				} else {
					redirect = fmt.Sprintf("%s/%s/%s/%s", ctx.Repo.RepoLink, refSubPath, refType, ctx.PathParamRaw("*"))
				}
				if ctx.Req.URL.RawQuery != "" {
					redirect += "?" + ctx.Req.URL.RawQuery
				}
				ctx.Redirect(redirect)
				return
			}
		}

		ctx.Data["RefFullName"] = ctx.Repo.RefFullName
		ctx.Data["RefTypeNameSubURL"] = ctx.Repo.RefTypeNameSubURL()
		ctx.Data["TreePath"] = ctx.Repo.TreePath

		ctx.Data["BranchName"] = ctx.Repo.BranchName

		ctx.Data["CommitID"] = ctx.Repo.CommitID

		ctx.Data["CanCreateBranch"] = ctx.Repo.CanCreateBranch() // only used by the branch selector dropdown: AllowCreateNewRef

		ctx.Repo.CommitsCount, err = git.GetCommitsCountCache(ctx, ctx.Repo.Repository, ctx.Repo.RefFullName, ctx.Repo.Commit)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		if ctx.Repo.RefFullName.IsTag() {
			rel, err := repo_model.GetRelease(ctx, ctx.Repo.Repository.ID, ctx.Repo.RefFullName.TagName())
			if err == nil && rel.NumCommits <= 0 {
				rel.NumCommits = ctx.Repo.CommitsCount
				if err := repo_model.UpdateReleaseNumCommits(ctx, rel); err != nil {
					log.Error("UpdateReleaseNumCommits", err)
				}
			}
		}
		ctx.Data["CommitsCount"] = ctx.Repo.CommitsCount
	}
}

// GitHookService checks if repository Git hooks service has been enabled.
func GitHookService() func(ctx *Context) {
	return func(ctx *Context) {
		if !ctx.Doer.CanEditGitHook() {
			ctx.NotFound()
			return
		}
	}
}

// canWriteAsMaintainer check if the doer can write to a branch as a maintainer
func canWriteAsMaintainer(ctx *Context) bool {
	branchName := getRefNameFromPath(ctx.Repo, ctx.PathParam("*"), func(branchName string) bool {
		return issues_model.CanMaintainerWriteToBranch(ctx, ctx.Repo.Permission, branchName, ctx.Doer)
	})
	return len(branchName) > 0
}
