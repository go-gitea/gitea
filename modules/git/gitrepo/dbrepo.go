// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package gitrepo

import (
	"strings"

	"gitea.dev/modules/util"
)

// NewRepoStoragePath allocates the storage path (without the ".git" suffix) for a new repository.
// The result is persisted as repository.storage_path, it must not be recalculated for an existing repository.
func NewRepoStoragePath(ownerName, repoName string) string {
	return util.PathJoinRelX(strings.ToLower(ownerName), strings.ToLower(repoName))
}

func CodeRepoLocation(storagePath string) string {
	return storagePath + ".git"
}

func WikiRepoLocation(storagePath string) string {
	return storagePath + ".wiki.git"
}

// CodeRepoByStoragePath returns an unmanaged repository facade for the code repository of the storage path.
// Usually it is used for repository creation/rename/transfer, when the repository record is not available.
func CodeRepoByStoragePath(storagePath string) RepositoryFacade {
	return RepositoryUnmanaged(CodeRepoLocation(storagePath))
}

func WikiRepoByStoragePath(storagePath string) RepositoryFacade {
	return RepositoryUnmanaged(WikiRepoLocation(storagePath))
}
