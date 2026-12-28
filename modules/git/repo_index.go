// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bytes"
	"context"
	"strings"

	"gitea.dev/modules/git/gitcmd"
)

// ReadTreeToIndex reads a treeish to the index
func (repo *Repository) ReadTreeToIndex(ctx context.Context, treeish string) error {
	return gitcmd.NewCommand("read-tree").AddDynamicArguments(treeish).WithBareRepo(repo).RunWithStderr(ctx)
}

// LsFiles checks if the given filenames are in the index
func (repo *Repository) LsFiles(ctx context.Context, filenames ...string) ([]string, error) {
	cmd := gitcmd.NewCommand("ls-files", "-z").AddDashesAndLiteralPaths(filenames...)
	res, _, err := cmd.WithBareRepo(repo).RunStdBytes(ctx)
	if err != nil {
		return nil, err
	}
	filelist := make([]string, 0, len(filenames))
	for line := range bytes.SplitSeq(res, []byte{'\000'}) {
		filelist = append(filelist, string(line))
	}

	return filelist, err
}

// RemoveFilesFromIndex removes given filenames from the index - it does not check whether they are present.
func (repo *Repository) RemoveFilesFromIndex(ctx context.Context, filenames ...string) error {
	objectFormat, err := repo.GetObjectFormat(ctx)
	if err != nil {
		return err
	}
	cmd := gitcmd.NewCommand("update-index", "--remove", "-z", "--index-info")
	input := new(bytes.Buffer)
	for _, file := range filenames {
		if file != "" {
			// using format: mode SP type SP sha1 TAB path
			input.WriteString("0 blob " + objectFormat.EmptyObjectID().String() + "\t" + file + "\000")
		}
	}
	return cmd.
		WithBareRepo(repo).
		WithStdinBytes(input.Bytes()).
		RunWithStderr(ctx)
}

type IndexObjectInfo struct {
	Mode     string
	Object   ObjectID
	Filename string
}

// AddObjectsToIndex adds the provided object hashes to the index at the provided filenames
func AddObjectsToIndex(ctx context.Context, repo RepositoryFacade, objects ...IndexObjectInfo) error {
	if len(objects) == 0 {
		return nil
	}
	cmd := gitcmd.NewCommand("update-index", "--add", "--replace", "-z", "--index-info")
	input := new(bytes.Buffer)
	for _, object := range objects {
		// using format: mode SP type SP sha1 TAB path
		input.WriteString(object.Mode + " blob " + object.Object.String() + "\t" + object.Filename + "\000")
	}
	return cmd.
		WithBareRepo(repo).
		WithStdinBytes(input.Bytes()).
		RunWithStderr(ctx)
}

// AddObjectToIndex adds the provided object hash to the index at the provided filename
func (repo *Repository) AddObjectToIndex(ctx context.Context, mode string, object ObjectID, filename string) error {
	return AddObjectsToIndex(ctx, repo, IndexObjectInfo{Mode: mode, Object: object, Filename: filename})
}

// WriteTree writes the current index as a tree to the object db and returns its hash
func (repo *Repository) WriteTree(ctx context.Context) (*Tree, error) {
	stdout, _, runErr := gitcmd.NewCommand("write-tree").WithBareRepo(repo).RunStdString(ctx)
	if runErr != nil {
		return nil, runErr
	}
	id, err := NewIDFromString(strings.TrimSpace(stdout))
	if err != nil {
		return nil, err
	}
	return newTree(id), nil
}
