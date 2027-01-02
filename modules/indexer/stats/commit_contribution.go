// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package stats

import (
	"bufio"
	"bytes"
	"context"
	"strconv"

	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/timeutil"
)

func indexCommitContributions(ctx context.Context, repo *repo_model.Repository, gitRepo *git.Repository, head string) error {
	status, err := repo_model.GetIndexerStatus(ctx, repo, repo_model.RepoIndexerTypeCommits)
	if err != nil || status.CommitSha == head {
		return err
	}

	// Rebuild after a history rewrite, including when the old tip was garbage collected.
	rev := head
	if status.CommitSha != "" {
		commit, err := gitRepo.GetCommit(ctx, head)
		if err != nil {
			return err
		}
		forced, err := commit.IsForcePush(ctx, gitRepo, status.CommitSha)
		if err != nil && !git.IsErrNotExist(err) {
			return err
		}
		if err == nil && !forced {
			rev = status.CommitSha + ".." + head
		}
	}

	var contributions []repo_model.CommitContribution
	var pending []repo_model.CommitContribution
	var emails []string
	resolveAuthors := func() error {
		users, err := user_model.GetUsersByEmails(ctx, emails)
		if err != nil {
			return err
		}
		for i, email := range emails {
			if user := users.GetByEmail(email); user != nil {
				pending[i].UserID = user.ID
				contributions = append(contributions, pending[i])
			}
		}
		emails = emails[:0]
		pending = pending[:0]
		return nil
	}

	cmd := gitcmd.NewCommand("log", "--format=%H%x00%at%x00%ae").
		AddDynamicArguments(rev).AddArguments("--").WithRepo(gitRepo)
	err = gitcmd.RunWithScannerSplit(ctx, cmd, bufio.ScanLines, func(_ gitcmd.Context, line []byte) error {
		id, rest, _ := bytes.Cut(line, []byte{0})
		authorTime, email, _ := bytes.Cut(rest, []byte{0})
		ts, err := strconv.ParseInt(string(authorTime), 10, 64)
		if err != nil || ts <= 0 || len(email) == 0 {
			return nil
		}
		pending = append(pending, repo_model.CommitContribution{
			RepoID: repo.ID, CommitID: string(id), AuthorUnix: timeutil.TimeStamp(ts),
		})
		emails = append(emails, string(email))
		if len(emails) == 1000 {
			return resolveAuthors()
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := resolveAuthors(); err != nil {
		return err
	}
	return repo_model.UpdateCommitContributions(ctx, repo, head, rev == head, contributions)
}
