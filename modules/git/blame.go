// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/setting"
)

var BlameTimeout = 55 * time.Second // below the 60 s default read timeout of reverse proxies

func LineBlameCommitID(ctx context.Context, repo RepositoryFacade, revision, file string, line uint) (string, error) {
	stdout, _, err := gitcmd.NewCommand("blame", "--no-ignore-revs-file").WithBareRepo(repo).
		AddOptionFormat("-L %d,%d", line, line).
		AddOptionValues("-p", revision).
		AddDashesAndList(file).
		WithTimeout(BlameTimeout).
		RunStdString(ctx)
	if err != nil {
		return "", err
	}
	commitID, _, _ := strings.Cut(stdout, " ")
	if !IsStringValidObjectID(nil, commitID) {
		return "", fmt.Errorf("LineBlameCommitID: invalid commit ID %q", commitID)
	}
	return commitID, nil
}

// BlamePart represents block of blame - continuous lines with one sha
type BlamePart struct {
	Sha          string
	Lines        []string
	PreviousSha  string
	PreviousPath string
}

// BlameReader returns part of file blame one by one
type BlameReader struct {
	bufferedReader *bufio.Reader
	done           chan error
	lastSha        *string
	ignoreRevsFile string
	objectFormat   ObjectFormat
	cleanupFuncs   []func()
}

func (r *BlameReader) UsesIgnoreRevs() bool {
	return r.ignoreRevsFile != ""
}

// NextPart returns next part of blame (sequential code lines with the same commit)
func (r *BlameReader) NextPart() (*BlamePart, error) {
	var blamePart *BlamePart

	if r.lastSha != nil {
		blamePart = &BlamePart{
			Sha:   *r.lastSha,
			Lines: make([]string, 0),
		}
	}

	const previousHeader = "previous "
	var lineBytes []byte
	var isPrefix bool
	var err error

	for err != io.EOF {
		lineBytes, isPrefix, err = r.bufferedReader.ReadLine()
		if err != nil && err != io.EOF {
			return blamePart, err
		}

		if len(lineBytes) == 0 {
			// isPrefix will be false
			continue
		}

		var objectID string
		if lineField1, _, ok := bytes.Cut(lineBytes, []byte(" ")); ok {
			lineFieldStr := string(lineField1)
			if IsStringValidObjectID(r.objectFormat, lineFieldStr) {
				objectID = lineFieldStr
			}
		}

		if objectID != "" {
			if blamePart == nil {
				blamePart = &BlamePart{
					Sha:   objectID,
					Lines: make([]string, 0),
				}
			}

			if blamePart.Sha != objectID {
				r.lastSha = &objectID
				// need to munch to end of line...
				for isPrefix {
					_, isPrefix, err = r.bufferedReader.ReadLine()
					if err != nil && err != io.EOF {
						return blamePart, err
					}
				}
				return blamePart, nil
			}
		} else if lineBytes[0] == '\t' {
			blamePart.Lines = append(blamePart.Lines, string(lineBytes[1:]))
		} else if bytes.HasPrefix(lineBytes, []byte(previousHeader)) {
			objectFormatLength := r.objectFormat.FullLength()
			offset := len(previousHeader) // already includes a space
			if len(lineBytes) < offset+objectFormatLength+1 {
				return nil, io.ErrUnexpectedEOF
			}
			blamePart.PreviousSha = string(lineBytes[offset : offset+objectFormatLength])
			offset += objectFormatLength + 1 // +1 for space
			blamePart.PreviousPath = string(lineBytes[offset:])
		}

		// need to munch to end of line...
		for isPrefix {
			_, isPrefix, err = r.bufferedReader.ReadLine()
			if err != nil && err != io.EOF {
				return blamePart, err
			}
		}
	}

	r.lastSha = nil

	return blamePart, nil
}

// Close BlameReader - don't run NextPart after invoking that
func (r *BlameReader) Close() error {
	if r.bufferedReader == nil {
		return nil
	}

	err := <-r.done
	r.bufferedReader = nil
	r.cleanup()
	return err
}

func (r *BlameReader) cleanup() {
	for _, cleanup := range r.cleanupFuncs {
		cleanup()
	}
}

// CreateBlameReader creates reader for given git.RepositoryFacade, commit and file
func CreateBlameReader(ctx context.Context, objectFormat ObjectFormat, repo RepositoryFacade, gitRepo *Repository, commit *Commit, file string, bypassBlameIgnore bool) (*BlameReader, error) {
	rd := &BlameReader{
		done:         make(chan error, 1),
		objectFormat: objectFormat,
	}
	cmd := gitcmd.NewCommand("blame", "--porcelain", "--no-ignore-revs-file") // git 2.98 applies HEAD's .git-blame-ignore-revs by default

	if !bypassBlameIgnore {
		ignoreRevsFileName, ignoreRevsFileCleanup, err := tryCreateBlameIgnoreRevsFile(ctx, gitRepo, commit)
		if err != nil && !IsErrNotExist(err) {
			return nil, err
		} else if ignoreRevsFileName != "" {
			rd.ignoreRevsFile = ignoreRevsFileName
			rd.cleanupFuncs = append(rd.cleanupFuncs, ignoreRevsFileCleanup)
			// Possible improvement: use --ignore-revs-file /dev/stdin on unix
			// There is no equivalent on Windows. May be implemented if Gitea uses an external git backend.
			cmd.AddOptionValues("--ignore-revs-file", ignoreRevsFileName)
		}
	}

	cmd.AddDynamicArguments(commit.ID.String()).AddDashesAndList(file)

	stdoutReader, stdoutReaderClose := cmd.MakeStdoutPipe() // after the last step that can fail, nothing closes the pipe of a command that never starts
	rd.bufferedReader = bufio.NewReader(stdoutReader)
	rd.cleanupFuncs = append(rd.cleanupFuncs, stdoutReaderClose)

	go func() {
		// TODO: it doesn't work for directories (the directories shouldn't be "blamed"), and the "err" should be returned by "Read" but not by "Close"
		rd.done <- cmd.WithBareRepo(repo).WithTimeout(BlameTimeout).RunWithStderr(ctx)
	}()

	return rd, nil
}

var maxBlameIgnoreRevsFileSize int64 = 1024 * 1024 // fits over 16000 SHA-256 IDs, one per line with LF

func tryCreateBlameIgnoreRevsFile(ctx context.Context, gitRepo *Repository, commit *Commit) (string, func(), error) {
	blob, err := commit.GetBlobByPath(ctx, gitRepo, ".git-blame-ignore-revs")
	if err != nil {
		return "", nil, err
	}

	if blob.Size(ctx) > maxBlameIgnoreRevsFileSize {
		return "", nil, nil
	}

	r, err := blob.DataAsync(ctx)
	if err != nil {
		return "", nil, err
	}
	defer r.Close()

	f, cleanup, err := setting.AppDataTempDir("git-repo-content").CreateTempFileRandom("git-blame-ignore-revs")
	if err != nil {
		return "", nil, err
	}
	filename := f.Name()
	_, err = io.Copy(f, r)
	_ = f.Close()
	if err != nil {
		cleanup()
		return "", nil, err
	}

	return filename, cleanup, nil
}
