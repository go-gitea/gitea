// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bufio"
	"context"
	"errors"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
)

// CommitFileStatus represents status of files in a commit.
type CommitFileStatus struct {
	Added    []string
	Removed  []string
	Modified []string
}

// NewCommitFileStatus creates a CommitFileStatus
func NewCommitFileStatus() *CommitFileStatus {
	return &CommitFileStatus{
		[]string{}, []string{}, []string{},
	}
}

// Shared trees can make the file list of a commit much larger than the repository.
var maxCommitFileStatusSize = 2 * 1024 * 1024

// GetCommitFileStatus returns file status of commit in given repository.
// Only the first files are returned if the commit changes too many.
func GetCommitFileStatus(ctx context.Context, repo RepositoryFacade, commitID string) (*CommitFileStatus, error) {
	cmd := gitcmd.NewCommand("log", "--name-status", "-m", "--pretty=format:", "--first-parent", "--no-renames", "-z", "-1").
		AddDynamicArguments(commitID).WithBareRepo(repo)
	fileStatus := NewCommitFileStatus()
	modifier, size := "", 0
	err := gitcmd.RunWithScannerSplit(ctx, cmd, util.BufioScannerSplit(0), func(ctx gitcmd.Context, chunk []byte) error {
		if modifier == "" {
			modifier = string(chunk)
			return nil
		}
		size += len(chunk) + 16 // with the string header
		if size > maxCommitFileStatusSize {
			return bufio.ErrTooLong
		}
		file := string(chunk)
		switch modifier[0] {
		case 'A':
			fileStatus.Added = append(fileStatus.Added, file)
		case 'D':
			fileStatus.Removed = append(fileStatus.Removed, file)
		case 'M':
			fileStatus.Modified = append(fileStatus.Modified, file)
		}
		modifier = ""
		return nil
	})
	if errors.Is(err, bufio.ErrTooLong) { // also returned for a path that is too long
		log.Warn("Only the first files of commit %s in %s are listed", commitID, repo.GitRepoLocation())
	} else if err != nil {
		return nil, err
	}
	return fileStatus, nil
}
