// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bufio"
	"context"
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

		if te.IsDir() {
			g = newTree(te.ID)
		} else if g, err = gitRepo.getTree(ctx, te.ID); err != nil {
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

	info, rd, err := batch.QueryContent(t.ID.String() + "^{tree}") // resolve commits and annotated tags to their tree, a blob yields ErrNotExist
	if err != nil {
		return nil, err
	}

	t.entries, err = catBatchParseTreeEntries(t.ID.Type(), t, rd, info.Size)
	if err != nil {
		return nil, err
	}
	t.entriesParsed = true
	return t.entries, nil
}

// Default limits of a recursive listing, about twice the Chromium repository
const (
	MaxRecursiveEntriesCount = 1000 * 1000
	MaxRecursiveEntriesSize  = 128 * 1024 * 1024
)

// listEntriesRecursive returns the entries of current tree recursively including all subtrees, truncated
// at maxCount entries or maxSize bytes of git output because shared subtrees can expand into billions of paths
// extraArgs could be "-l" to get the size, which is slower
func (t *Tree) listEntriesRecursive(ctx context.Context, gitRepo *Repository, extraArgs gitcmd.TrustedCmdArgs, maxCount, maxSize int) (entries Entries, truncated bool, _ error) {
	cmd := gitcmd.NewCommand("ls-tree", "-t", "-r").
		AddArguments(extraArgs...).
		AddDynamicArguments(t.ID.String()).
		WithRepo(gitRepo)
	outputSize := 0
	err := gitcmd.RunWithScannerSplit(ctx, cmd, bufio.ScanLines, func(ctx gitcmd.Context, line []byte) error {
		outputSize += len(line) + 1
		if len(entries) >= maxCount || outputSize > maxSize {
			truncated = true
			return ctx.CancelPipeline(nil)
		}
		// FIXME: the "name" field is abused, here it is a full path
		// FIXME: this ptree is not right, fortunately it isn't really used
		entry, err := parseTreeEntryLine(line, t)
		if err != nil {
			return err
		}
		entries = append(entries, entry)
		return nil
	})
	return entries, truncated, err
}

// ListEntriesRecursiveFast returns the entries of current tree recursively including all subtrees, no size, truncated at the default limits
func (t *Tree) ListEntriesRecursiveFast(ctx context.Context, gitRepo *Repository) (_ Entries, truncated bool, _ error) {
	return t.listEntriesRecursive(ctx, gitRepo, nil, MaxRecursiveEntriesCount, MaxRecursiveEntriesSize)
}

// ListEntriesRecursiveWithSizeLimit returns the entries of current tree recursively including all subtrees, with size, truncated at the given limits
func (t *Tree) ListEntriesRecursiveWithSizeLimit(ctx context.Context, gitRepo *Repository, maxCount, maxSize int) (_ Entries, truncated bool, _ error) {
	return t.listEntriesRecursive(ctx, gitRepo, gitcmd.TrustedCmdArgs{"--long"}, maxCount, maxSize)
}
