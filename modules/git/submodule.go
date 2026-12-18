// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bufio"
	"context"
	"errors"
	"fmt"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
)

type TemplateSubmoduleCommit struct {
	Path   string
	Commit string
}

var ErrTemplateTooLarge = util.ErrorWrap(util.ErrUnprocessableContent, "template has too many files or is too large")

// Shared trees and blobs can make a checkout much larger than the repository.
var (
	templateMaxFiles       = 100 * 1000
	TemplateMaxSize  int64 = 1024 * 1024 * 1024
)

// GetTemplateSubmoduleCommits returns a list of submodules paths and their commits from a repository
// This function is only for generating new repos based on existing template, the template couldn't be too large.
func GetTemplateSubmoduleCommits(ctx context.Context, repo RepositoryFacade) (submoduleCommits []TemplateSubmoduleCommit, _ error) {
	files, size := 0, int64(0)
	cmd := gitcmd.NewCommand("ls-tree", "-r", "--long", "--", "HEAD").WithRepo(repo)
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
			submoduleCommits = append(submoduleCommits, TemplateSubmoduleCommit{Path: entry.Name, Commit: entry.ID.String()})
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

// AddTemplateSubmoduleIndexes Adds the given submodules to the git index.
// It is only for generating new repos based on existing template, requires the .gitmodules file to be already present in the work dir.
func AddTemplateSubmoduleIndexes(ctx context.Context, tmpRepoPath string, submodules []TemplateSubmoduleCommit) error {
	for _, submodule := range submodules {
		cmd := gitcmd.NewCommand("update-index", "--add", "--cacheinfo", "160000").AddDynamicArguments(submodule.Commit, submodule.Path)
		if stdout, _, err := cmd.WithDir(tmpRepoPath).RunStdString(ctx); err != nil {
			log.Error("Unable to add %s as submodule to repo %s: stdout %s\nError: %v", submodule.Path, tmpRepoPath, stdout, err)
			return err
		}
	}
	return nil
}
