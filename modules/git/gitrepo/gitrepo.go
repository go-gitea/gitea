// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package gitrepo

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"gitea.dev/modules/setting"
)

type RepositoryFacade interface {
	// GitRepoManagedID returns a "managed id", which should be a cache-key-friendly string.
	// e.g.: ID with prefix&suffix or UUID
	GitRepoManagedID() string

	// GitRepoLocation identifies the Git directory, not the working tree.
	// For a bare repository this is the repository itself; for a regular checkout it is .git.
	// * relative path: will be converted to an absolute path by setting.RepoRootPath
	// * absolute path: will be used as-is
	// * in the future: maybe URI for more flexible definitions
	GitRepoLocation() string

	LogString() string
}

// RepoLocalPath returns the absolute path to the Git directory.
// TODO: most of the calls to this function should be replaced with a "Repo FS" in the future
// to handle file accesses in the git repo (e.g.: read, write, list, remove).
func RepoLocalPath(repo RepositoryFacade) string {
	repoLoc := repo.GitRepoLocation()
	if filepath.IsAbs(repoLoc) {
		return repoLoc
	}
	if setting.RepoRootPath == "" {
		panic("repo root path is not initialized")
	}
	// the repo root path and the repo loc should all have been cleaned, so we can safely join them together
	return setting.RepoRootPath + string(filepath.Separator) + filepath.FromSlash(repoLoc)
}

func UserLocalPath(userName string) string {
	if setting.RepoRootPath == "" {
		panic("repo root path is not initialized")
	}
	return filepath.Join(setting.RepoRootPath, filepath.Clean(strings.ToLower(userName)))
}

func cleanRepoLocation(loc string) string {
	if filepath.IsAbs(loc) {
		return filepath.Clean(loc)
	}
	return filepath.ToSlash(filepath.Clean(loc))
}

func LogNameByLocation(loc string) string {
	t := filepath.FromSlash(loc)
	// hide the parent paths, then the name should be safe for end users
	return ".../" + filepath.Base(filepath.Dir(t)) + "/" + filepath.Base(t)
}

type repositoryUnmanaged struct {
	loc     string
	logName atomic.Pointer[string]
}

func (r *repositoryUnmanaged) LogString() string {
	s := r.logName.Load()
	if s == nil {
		s = new(LogNameByLocation(r.loc))
		r.logName.Store(s)
	}
	return *s
}

func (r *repositoryUnmanaged) GitRepoManagedID() string {
	panic("this repo is not managed by Gitea, can't be used in this managed context")
}

func (r *repositoryUnmanaged) GitRepoLocation() string {
	return r.loc
}

// RepositoryUnmanaged returns a RepositoryFacade for a repository that might not be managed by Gitea.
// Pass the Git directory, either absolute or relative to setting.RepoRootPath.
// This function is mainly for maintaining the owner's repo when the repo is not managed yet.
// e.g.: init, clone, transfer, rename, etc., and temp repo creation and modification.
func RepositoryUnmanaged(s string) RepositoryFacade {
	return &repositoryUnmanaged{loc: cleanRepoLocation(s)}
}

type repositoryManaged struct {
	id, loc string
	logName atomic.Pointer[string]
}

func (r *repositoryManaged) LogString() string {
	s := r.logName.Load()
	if s == nil {
		s = new(LogNameByLocation(r.loc))
		r.logName.Store(s)
	}
	return *s
}

func (r *repositoryManaged) GitRepoManagedID() string {
	return r.id
}

func (r *repositoryManaged) GitRepoLocation() string {
	return r.loc
}

// RepositoryManaged identifies a managed Git directory by ID and location.
// Pass the Git directory, either absolute or relative to setting.RepoRootPath.
func RepositoryManaged(id, loc string) RepositoryFacade {
	return &repositoryManaged{id: id, loc: cleanRepoLocation(loc)}
}

func RepoLocalFS(repo RepositoryFacade) fs.FS {
	return os.DirFS(RepoLocalPath(repo))
}
