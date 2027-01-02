// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitea.dev/modules/cache"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

type RepositoryFacade = gitrepo.RepositoryFacade

type Repository struct {
	LastCommitCache *LastCommitCache

	repoFacade        RepositoryFacade
	tagCache          *ObjectCache[*Tag]
	objectFormatCache ObjectFormat
	closeHijacked     bool

	mu sync.Mutex
	// Unfortunately, we can't completely remove the ctx, because CatFileBatch still heavily depends on a parent context.
	// If we remove the ctx, then CatFileBatch's process management will become a mess and create a lot of unnecessary git processes.
	// ref: http://localhost:3000/-/admin/monitor/perftrace
	// The root problem is that some functions like "GetCommit" need to use CatFileBatch,
	// if CatFileBatch accepts its own ctx, then every sub-context needs a git process.
	// e.g.: open a repo home, dozens of git processes (duplicate cat-file)
	// ATTENTION: this ctx is for cached cat-file process only, don't use it for other purposes.
	catFileBatchCtx    context.Context
	catFileBatchCloser CatFileBatchCloser
	catFileBatchInUse  bool
}

var _ RepositoryFacade = (*Repository)(nil)

func (repo *Repository) GitRepoManagedID() string {
	return repo.repoFacade.GitRepoManagedID()
}

func (repo *Repository) GitRepoLocation() string {
	return repo.repoFacade.GitRepoLocation()
}

func (repo *Repository) LogString() string {
	return repo.repoFacade.LogString()
}

// OpenRepository expects repo to identify the Git directory, not the working tree.
func OpenRepository(catFileBatchCtx context.Context, repo RepositoryFacade) (*Repository, error) {
	repoPath := gitrepo.RepoLocalPath(repo)
	exist, err := util.IsDir(repoPath)
	if err != nil {
		return nil, err
	}
	if !exist {
		return nil, util.NewNotExistErrorf("no such file or directory")
	}
	gitRepo := &Repository{
		tagCache: newObjectCache[*Tag](), repoFacade: repo, catFileBatchCtx: catFileBatchCtx,
	}
	gitRepo.LastCommitCache = &LastCommitCache{
		repo:  gitRepo,
		ttlFn: setting.LastCommitCacheTTLSeconds,
		cache: cache.GetCache(),
	}
	return gitRepo, nil
}

// OpenRepositoryLocal opens a Git directory (repo.git or repo/.git).
// For a working tree root, use OpenRepositoryWorktree instead.
// Relative paths are resolved against the current working directory, not setting.RepoRootPath.
func OpenRepositoryLocal(catFileBatchCtx context.Context, localPath string) (_ *Repository, err error) {
	if !filepath.IsAbs(localPath) {
		localPath, err = filepath.Abs(localPath)
		if err != nil {
			return nil, err
		}
	}
	return OpenRepository(catFileBatchCtx, gitrepo.RepositoryUnmanaged(localPath))
}

// OpenRepositoryWorktree opens a regular checkout by its working tree root.
// Linked worktrees with a .git file are not supported.
func OpenRepositoryWorktree(catFileBatchCtx context.Context, worktreePath string) (*Repository, error) {
	return OpenRepositoryLocal(catFileBatchCtx, filepath.Join(worktreePath, ".git"))
}

func (repo *Repository) closeInternal() {
	repo.LastCommitCache = nil
	repo.tagCache = nil

	repo.mu.Lock()
	defer repo.mu.Unlock()
	if repo.catFileBatchCloser != nil {
		repo.catFileBatchCloser.Close()
		repo.catFileBatchCloser = nil
		repo.catFileBatchInUse = false
	}
}

func (repo *Repository) Close() error {
	if repo == nil {
		setting.PanicInDevOrTesting("don't close a nil repository")
		return nil
	}
	if !repo.closeHijacked {
		repo.closeInternal()
	}
	return nil
}

func (repo *Repository) hijackClose() func() {
	repo.closeHijacked = true
	return repo.closeInternal
}

// MustClose is used to make sure the repository is closed and its processes are released.
// Otherwise, on Windows, the repository may not be able to be renamed or deleted due to the process still holding the working directory.
func (repo *Repository) MustClose() {
	if repo == nil {
		return
	}
	repo.closeInternal()
}

// IsRepoURLAccessible checks if given repository URL is accessible.
func IsRepoURLAccessible(ctx context.Context, url string, envs []string) bool {
	_, _, err := gitcmd.NewCommand("ls-remote", "-q", "-h").AddDynamicArguments(url, "HEAD").WithEnv(envs).RunStdString(ctx)
	return err == nil
}

// InitRepositoryLocal initializes a bare repository at localRepoPath if bare is true.
// Otherwise localRepoPath is the working tree root and Git creates .git inside it.
func InitRepositoryLocal(ctx context.Context, localRepoPath string, bare bool, objectFormatName, initialBranch string) error {
	err := os.MkdirAll(localRepoPath, os.ModePerm)
	if err != nil {
		return err
	}

	cmd := gitcmd.NewCommand("init")

	if !IsValidObjectFormat(objectFormatName) {
		return fmt.Errorf("invalid object format: %s", objectFormatName)
	}
	cmd.AddOptionValues("--object-format", objectFormatName)
	if initialBranch != "" {
		cmd.AddOptionValues("--initial-branch", initialBranch)
	}

	if bare {
		cmd.AddArguments("--bare")
	}
	_, _, err = cmd.WithDir(localRepoPath).RunStdString(ctx)
	return err
}

// IsEmpty Check if repository is empty.
func (repo *Repository) IsEmpty(ctx context.Context) (bool, error) {
	stdout, _, err := gitcmd.NewCommand("rev-list", "-n", "1", "--all").
		WithRepo(repo).
		RunStdString(ctx)
	if err != nil {
		return true, fmt.Errorf("check empty: %w", err)
	}
	return strings.TrimSpace(stdout) == "", nil
}

// CloneRepoOptions options when clone a repository
type CloneRepoOptions struct {
	Timeout       time.Duration
	Mirror        bool
	Bare          bool
	Quiet         bool
	Branch        string
	Shared        bool
	NoCheckout    bool
	Depth         int
	Filter        string
	SkipTLSVerify bool
	SingleBranch  bool
	Env           []string
}

// Clone uses to as the Git directory for bare and mirror clones, or the working tree root otherwise.
func Clone(ctx context.Context, from, to string, opts CloneRepoOptions) error {
	toDir := path.Dir(to)
	if err := os.MkdirAll(toDir, os.ModePerm); err != nil {
		return err
	}

	cmd := gitcmd.NewCommand().AddArguments("clone")
	if opts.SkipTLSVerify {
		cmd.AddArguments("-c", "http.sslVerify=false")
	}
	if opts.Mirror {
		cmd.AddArguments("--mirror")
	}
	if opts.Bare {
		cmd.AddArguments("--bare")
	}
	if opts.Quiet {
		cmd.AddArguments("--quiet")
	}
	if opts.Shared {
		cmd.AddArguments("-s")
	}
	if opts.NoCheckout {
		cmd.AddArguments("--no-checkout")
	}
	if opts.Depth > 0 {
		cmd.AddArguments("--depth").AddDynamicArguments(strconv.Itoa(opts.Depth))
	}
	if opts.Filter != "" {
		cmd.AddArguments("--filter").AddDynamicArguments(opts.Filter)
	}
	if opts.SingleBranch {
		cmd.AddArguments("--single-branch")
	}
	if len(opts.Branch) > 0 {
		cmd.AddArguments("-b").AddDynamicArguments(opts.Branch)
	}
	cmd.AddDashesAndList(from, to)

	if opts.Timeout <= 0 {
		opts.Timeout = -1
	}

	return cmd.WithTimeout(opts.Timeout).WithEnv(opts.Env).RunWithStderr(ctx)
}

// PushOptions options when push to remote
type PushOptions struct {
	Remote         string
	FromCommit     string // a commit ID or a full ref name, pushed to ToRefName
	ToRefName      string
	Force          bool
	ForceWithLease string
	Mirror         bool
	MirrorExclude  []string
	Env            []string
	Timeout        time.Duration
}

// Push pushes commits of the given repository to given remote branch.
func Push(ctx context.Context, repo RepositoryFacade, opts PushOptions) error {
	cmd := gitcmd.NewCommand("push")
	if opts.ForceWithLease != "" {
		cmd.AddOptionFormat("--force-with-lease=%s", opts.ForceWithLease)
	} else if opts.Force {
		cmd.AddArguments("-f")
	}
	if opts.Mirror {
		cmd.AddArguments("--mirror")
		for _, ref := range opts.MirrorExclude {
			cmd.AddConfig("remote."+opts.Remote+".push", "^"+ref)
		}
	}
	remoteBranchArgs := []string{opts.Remote}
	if opts.FromCommit != "" {
		// git matches a bare commit ID against ref names first, so a same-named branch or tag would be pushed instead
		remoteBranchArgs = append(remoteBranchArgs, opts.FromCommit+"^{commit}:"+opts.ToRefName)
	}
	cmd.AddDashesAndList(remoteBranchArgs...)

	stdout, stderr, err := cmd.WithEnv(opts.Env).WithTimeout(opts.Timeout).WithRepo(repo).RunStdString(ctx)
	if err != nil {
		if strings.Contains(stderr, "non-fast-forward") {
			return &ErrPushOutOfDate{StdOut: stdout, StdErr: stderr, Err: err}
		} else if strings.Contains(stderr, "! [remote rejected]") || strings.Contains(stderr, "! [rejected]") {
			err := &ErrPushRejected{StdOut: stdout, StdErr: stderr, Err: err}
			err.GenerateMessage()
			return err
		}
		return fmt.Errorf("push failed: %w - %s\n%s", err, stderr, stdout)
	}

	return nil
}

// CatFileBatch obtains a "batch object provider" for this repository.
// It reuses an existing one if available, otherwise creates a new one.
func (repo *Repository) CatFileBatch() (_ CatFileBatch, closeFunc func(), err error) {
	repo.mu.Lock()
	defer repo.mu.Unlock()

	// if no cached batcher, make a new managed one, and cache it
	if repo.catFileBatchCloser == nil {
		repo.catFileBatchCloser, err = NewBatch(repo.catFileBatchCtx, repo, nil)
		if err != nil {
			repo.catFileBatchCloser = nil // otherwise it is "interface(nil)" and will cause wrong logic
			return nil, nil, err
		}
	}

	// if the cached batcher is not in use, return it
	if !repo.catFileBatchInUse {
		repo.catFileBatchInUse = true
		return CatFileBatch(repo.catFileBatchCloser), func() {
			repo.mu.Lock()
			defer repo.mu.Unlock()
			repo.catFileBatchInUse = false
		}, nil
	}

	// return a temp one (won't be cached or shared)
	tempBatch, err := NewBatch(repo.catFileBatchCtx, repo, nil)
	if err != nil {
		return nil, nil, err
	}
	return tempBatch, tempBatch.Close, nil
}
