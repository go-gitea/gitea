// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bufio"
	"context"
	"errors"
	"fmt"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/util"
)

var ErrTemplateTooLarge = util.ErrorWrap(util.ErrUnprocessableContent, "template has too many files or is too large")

// Shared trees and blobs can make a checkout much larger than the repository.
var (
	templateMaxFiles       = 100 * 1000
	TemplateMaxSize  int64 = 1024 * 1024 * 1024
)

// GetTemplateSubmoduleCommits returns the submodule index entries from a repository
// This function is only for generating new repos based on existing template, the template couldn't be too large.
func GetTemplateSubmoduleCommits(ctx context.Context, repo RepositoryFacade) (submoduleCommits []IndexObjectInfo, _ error) {
	files, size := 0, int64(0)
	cmd := gitcmd.NewCommand("ls-tree", "-r", "--long", "--", "HEAD").WithBareRepo(repo)
	err := gitcmd.RunWithScannerSplit(ctx, cmd, bufio.ScanLines, func(ctx gitcmd.Context, line []byte) error {
		entry, err := parseLsTreeLine(line)
		if err != nil {
			return err
		}
		files++
		size += entry.Size.Value()
		if files > templateMaxFiles || size > TemplateMaxSize {
			return ctx.CancelPipeline(ErrTemplateTooLarge)
		}
		if entry.EntryMode == EntryModeCommit {
			submoduleCommits = append(submoduleCommits, IndexObjectInfo{Mode: EntryModeCommit.String(), Object: entry.ID, Filename: entry.Name})
		}
		return nil
	})
	if errors.Is(err, ErrTemplateTooLarge) {
		return nil, ErrTemplateTooLarge // without the git command details, users see this message
	} else if err != nil {
		return nil, fmt.Errorf("GetTemplateSubmoduleCommits: error running git ls-tree: %w", err)
	}
	return submoduleCommits, nil
}
