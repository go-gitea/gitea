// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/log"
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

func parseCommitFileStatus(fileStatus *CommitFileStatus, stdout io.Reader) {
	rd := bufio.NewReader(stdout)
	peek, err := rd.Peek(1)
	if err != nil {
		if err != io.EOF {
			log.Error("Unexpected error whilst reading from git log --name-status. Error: %v", err)
		}
		return
	}
	if peek[0] == '\n' || peek[0] == '\x00' {
		_, _ = rd.Discard(1)
	}
	for {
		modifier, err := rd.ReadString('\x00')
		if err != nil {
			if err != io.EOF {
				log.Error("Unexpected error whilst reading from git log --name-status. Error: %v", err)
			}
			return
		}
		file, err := rd.ReadString('\x00')
		if err != nil {
			if err != io.EOF {
				log.Error("Unexpected error whilst reading from git log --name-status. Error: %v", err)
			}
			return
		}
		file = file[:len(file)-1]
		switch modifier[0] {
		case 'A':
			fileStatus.Added = append(fileStatus.Added, file)
		case 'D':
			fileStatus.Removed = append(fileStatus.Removed, file)
		case 'M':
			fileStatus.Modified = append(fileStatus.Modified, file)
		}
	}
}

// GetCommitFileStatus returns file status of commit in given repository.
func GetCommitFileStatus(ctx context.Context, repo RepositoryFacade, commitID string) (*CommitFileStatus, error) {
	cmd := gitcmd.NewCommand("log", "--name-status", "-m", "--pretty=format:", "--first-parent", "--no-renames", "-z", "-1")
	stdout, stdoutClose := cmd.MakeStdoutPipe()
	defer stdoutClose()
	done := make(chan struct{})
	fileStatus := NewCommitFileStatus()
	go func() {
		parseCommitFileStatus(fileStatus, stdout)
		close(done)
	}()
	err := cmd.AddDynamicArguments(commitID).
		WithRepo(repo).
		RunWithStderr(ctx)
	if err != nil {
		return nil, err
	}

	<-done
	return fileStatus, nil
}

// GetCommitFileStatuses batches the same first-parent name-status queries for
// already-resolved commits. NUL delimiters preserve unusual file names.
func GetCommitFileStatuses(ctx context.Context, repo RepositoryFacade, commits []*Commit) (map[string]*CommitFileStatus, error) {
	result := make(map[string]*CommitFileStatus, len(commits))
	if len(commits) == 0 {
		return result, nil
	}
	ids := make([]string, 0, len(commits))
	expected := make(map[string]bool, len(commits))
	for _, commit := range commits {
		id := commit.ID.String()
		if !expected[id] {
			ids = append(ids, id)
			expected[id] = true
		}
	}
	cmd := gitcmd.NewCommand("log", "--no-walk=unsorted", "--name-status", "-m", "--first-parent", "--no-renames", "-z", "--format=%x00%H", "--stdin")
	stdout, closeStdout := cmd.MakeStdoutPipe()
	defer closeStdout()
	cmd.WithStdinBytes(strings.Join(ids, "\n") + "\n").WithRepo(repo).WithPipelineFunc(func(gitcmd.Context) error { return parseCommitFileStatuses(stdout, expected, result) })
	if err := cmd.RunWithStderr(ctx); err != nil {
		return nil, err
	}
	if len(result) != len(expected) {
		return nil, fmt.Errorf("expected file statuses for %d commits, got %d", len(expected), len(result))
	}
	return result, nil
}

func parseCommitFileStatuses(stdout io.Reader, expected map[string]bool, result map[string]*CommitFileStatus) error {
	rd := bufio.NewReader(stdout)
	readToken := func() (string, error) {
		s, err := rd.ReadString('\x00')
		if err != nil {
			if errors.Is(err, io.EOF) && s != "" {
				return "", io.ErrUnexpectedEOF
			}
			return "", err
		}
		return s[:len(s)-1], nil
	}
	var status *CommitFileStatus
	for {
		token, err := readToken()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if token == "" {
			id, err := readToken()
			if err != nil {
				return err
			}
			if !expected[id] || result[id] != nil {
				return errors.New("unexpected commit in name-status output")
			}
			status = NewCommitFileStatus()
			result[id] = status
			continue
		}
		modifier := strings.TrimPrefix(token, "\n")
		if status == nil || modifier == "" {
			return errors.New("invalid batched commit name-status output")
		}
		file, err := readToken()
		if err != nil {
			return err
		}
		if file == "" {
			return errors.New("empty path in commit name-status output")
		}
		switch modifier[0] {
		case 'A':
			status.Added = append(status.Added, file)
		case 'D':
			status.Removed = append(status.Removed, file)
		case 'M':
			status.Modified = append(status.Modified, file)
		}
	}
}
