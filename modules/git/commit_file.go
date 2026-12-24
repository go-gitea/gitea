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

// errCommitFileStatusLimit stops the scanner when the list exceeds maxCommitFileStatusSize,
// distinct from the bufio.ErrTooLong the scanner itself returns for a single too-long path.
var errCommitFileStatusLimit = errors.New("commit file list exceeds the size limit")

// GetCommitFileStatus returns file status of commit in given repository.
// If the list cannot be completed, the files read so far are returned together with ErrTooManyChangedFiles.
func GetCommitFileStatus(ctx context.Context, repo RepositoryFacade, commitID string) (*CommitFileStatus, error) {
	cmd := gitcmd.NewCommand("log", "--name-status", "-m", "--pretty=format:", "--first-parent", "--no-renames", "-z", "-1").
		AddDynamicArguments(commitID).WithRepo(repo)
	fileStatus := NewCommitFileStatus()
	modifier, size := "", 0
	err := gitcmd.RunWithScannerSplit(ctx, cmd, util.BufioScannerSplit(0), func(ctx gitcmd.Context, chunk []byte) error {
		if modifier == "" {
			modifier = string(chunk)
			return nil
		}
		size += len(chunk) + 16 // with the string header
		if size > maxCommitFileStatusSize {
			return errCommitFileStatusLimit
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
	if errors.Is(err, errCommitFileStatusLimit) || errors.Is(err, bufio.ErrTooLong) {
		// the size limit was exceeded, or a single path is longer than the scanner buffer: the list is incomplete
		log.Warn("Only the first files of commit %s in %s are listed", commitID, repo.GitRepoLocation())
		return fileStatus, ErrTooManyChangedFiles
	} else if err != nil {
		return nil, err
	}
	return fileStatus, nil
}
