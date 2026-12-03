// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"
	"fmt"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/util"
)

const maxConflictedDetectFiles = 10

// MergeTree performs a merge between two commits (baseRef and headRef) with an optional merge base.
// It returns the resulting tree hash, a list of conflicted files (if any), and an error if the operation fails.
// If there are no conflicts, the list of conflicted files will be nil.
func MergeTree(ctx context.Context, repo RepositoryFacade, baseRef, headRef, mergeBase string) (treeID string, hasConflicts bool, conflictFiles []string, _ error) {
	cmd := gitcmd.NewCommand("merge-tree", "--write-tree", "-z", "--name-only", "--no-messages")
	if mergeBase != "" {
		cmd.AddOptionFormat("--merge-base=%s", mergeBase)
	}
	cmd.AddDynamicArguments(baseRef, headRef)

	err := GuardStorageMutation(ctx, repo, StorageFetch, func(ctx context.Context, target RepositoryFacade, env []string) error {
		runErr := gitcmd.RunWithScannerSplit(ctx, cmd.WithRepo(target).WithEnv(env), util.BufioScannerSplit(0), func(ctx gitcmd.Context, chunk []byte) error {
			// https://git-scm.com/docs/git-merge-tree/2.38.0#OUTPUT
			// For a conflicted merge, the output is:
			// <OID of toplevel tree>NUL
			// <Conflicted file name 1>NUL
			// <Conflicted file name 2>NUL
			// ...
			line := string(chunk)
			if treeID == "" { // first line is tree ID
				treeID = line
			} else if len(conflictFiles) < maxConflictedDetectFiles {
				conflictFiles = append(conflictFiles, line)
			} else {
				return ctx.CancelPipeline(nil)
			}
			return nil
		})
		hasConflicts = len(conflictFiles) > 0 || gitcmd.IsErrorExitCode(runErr, 1)
		if hasConflicts {
			return nil
		}
		return runErr
	})

	if err == nil {
		return treeID, hasConflicts, conflictFiles, nil
	}
	return "", false, nil, fmt.Errorf("run merge-tree failed: %w", err)
}
