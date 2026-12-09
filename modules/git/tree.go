// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/util"
)

func newTree(id ObjectID) *Tree {
	return &Tree{ID: id}
}

// SubTree get a subtree by the sub dir path
func (t *Tree) SubTree(ctx context.Context, gitRepo *Repository, rpath string) (*Tree, error) {
	if len(rpath) == 0 {
		return t, nil
	}

	paths := strings.Split(rpath, "/")
	var (
		err error
		g   = t
		p   = t
		te  *TreeEntry
	)
	for _, name := range paths {
		te, err = p.GetTreeEntryByPath(ctx, gitRepo, name)
		if err != nil {
			return nil, err
		}

		g, err = gitRepo.getTree(ctx, te.ID)
		if err != nil {
			return nil, err
		}
		p = g
	}
	return g, nil
}

// LsTree checks if the given filenames are in the tree
func (repo *Repository) LsTree(ctx context.Context, ref string, filenames ...string) (files []string, _ error) {
	cmd := gitcmd.NewCommand("ls-tree", "-z", "--name-only").WithRepo(repo).
		AddDashesAndList(append([]string{ref}, filenames...)...)

	err := gitcmd.RunWithScannerSplit(ctx, cmd, util.BufioScannerSplit(0), func(ctx gitcmd.Context, chunk []byte) error {
		if len(chunk) > 0 {
			files = append(files, string(chunk))
		}
		return nil
	})
	return files, err
}

// GetTreePathLatestCommit returns the latest commit of a tree path
func (repo *Repository) GetTreePathLatestCommit(ctx context.Context, refName, treePath string) (*Commit, error) {
	stdout, _, err := gitcmd.NewCommand("rev-list", "-1").
		AddDynamicArguments(refName).AddDashesAndLiteralPaths(treePath).
		WithRepo(repo).
		RunStdString(ctx)
	if err != nil {
		return nil, err
	}
	return repo.GetCommit(ctx, strings.TrimSpace(stdout))
}

// Tree represents a flat directory listing.
type Tree struct {
	ID ObjectID

	entries       Entries
	entriesParsed bool
}

// ListEntries returns all entries of current tree.
func (t *Tree) ListEntries(_ctx context.Context, gitRepo *Repository) (Entries, error) {
	if t.entriesParsed {
		return t.entries, nil
	}

	batch, cancel, err := gitRepo.CatFileBatch()
	if err != nil {
		return nil, err
	}
	defer cancel()

	info, rd, err := batch.QueryContent(t.ID.String())
	if err != nil {
		return nil, err
	}

	if info.Type == "commit" {
		treeID, err := ReadTreeID(rd, info.Size)
		if err != nil && err != io.EOF {
			return nil, err
		}
		info, rd, err = batch.QueryContent(treeID)
		if err != nil {
			return nil, err
		}
	}
	if info.Type != "tree" { // resolve annotated tags to their tree, a blob yields ErrNotExist
		if err := DiscardFull(rd, info.Size+1); err != nil {
			return nil, err
		}
		info, rd, err = batch.QueryContent(t.ID.String() + "^{tree}")
		if err != nil {
			return nil, err
		}
	}

	t.entries, err = catBatchParseTreeEntries(t.ID.Type(), t, rd, info.Size)
	if err != nil {
		return nil, err
	}
	t.entriesParsed = true
	return t.entries, nil
}

// A tree object can be listed under many names, so a few small objects can expand to billions of paths.
const (
	maxRecursiveEntriesCount = 1000 * 1000       // about twice the firefox tree, "Go to file" and language stats need all entries
	maxRecursiveEntriesSize  = 128 * 1024 * 1024 // "ls-tree" output, a single path can be long
)

// listEntriesRecursive returns the entries of current tree recursively including all subtrees.
// extraArgs could be "-l" to get the size, which is slower
func (t *Tree) listEntriesRecursive(ctx context.Context, gitRepo *Repository, extraArgs gitcmd.TrustedCmdArgs, maxCount, maxSize int) (entries Entries, truncated bool, _ error) {
	cmd := gitcmd.NewCommand("ls-tree", "-t", "-r").
		AddArguments(extraArgs...).
		AddDynamicArguments(t.ID.String()).
		WithRepo(gitRepo)
	stdoutReader, stdoutReaderClose := cmd.MakeStdoutPipe()
	defer stdoutReaderClose()
	err := cmd.WithPipelineFunc(func(ctx gitcmd.Context) error {
		scanner := bufio.NewScanner(stdoutReader)
		scanner.Buffer(nil, maxSize)
		outputSize := 0
		for scanner.Scan() {
			outputSize += len(scanner.Bytes()) + 1
			if len(entries) >= maxCount || outputSize > maxSize {
				truncated = true
				return ctx.CancelPipeline(nil)
			}
			// FIXME: the "name" field is abused, here it is a full path
			// FIXME: this ptree is not right, fortunately it isn't really used
			entry, err := parseTreeEntryLine(scanner.Bytes(), t)
			if err != nil {
				return ctx.CancelPipeline(err)
			}
			entries = append(entries, entry)
		}
		if errors.Is(scanner.Err(), bufio.ErrTooLong) {
			truncated = true
			return ctx.CancelPipeline(nil)
		}
		return scanner.Err()
	}).RunWithStderr(ctx)
	return entries, truncated, err
}

// ListEntriesRecursiveFast returns the entries of current tree recursively including all subtrees, no size
func (t *Tree) ListEntriesRecursiveFast(ctx context.Context, gitRepo *Repository) (Entries, bool, error) {
	return t.listEntriesRecursive(ctx, gitRepo, nil, maxRecursiveEntriesCount, maxRecursiveEntriesSize)
}

// ListEntriesRecursiveWithSize returns the entries of current tree recursively including all subtrees, with size
func (t *Tree) ListEntriesRecursiveWithSize(ctx context.Context, gitRepo *Repository) (Entries, bool, error) {
	return t.ListEntriesRecursiveWithSizeLimit(ctx, gitRepo, maxRecursiveEntriesCount, maxRecursiveEntriesSize)
}

// ListEntriesRecursiveWithSizeLimit is ListEntriesRecursiveWithSize stopping at maxCount entries or maxSize bytes of output
func (t *Tree) ListEntriesRecursiveWithSizeLimit(ctx context.Context, gitRepo *Repository, maxCount, maxSize int) (Entries, bool, error) {
	return t.listEntriesRecursive(ctx, gitRepo, gitcmd.TrustedCmdArgs{"--long"}, maxCount, maxSize)
}
