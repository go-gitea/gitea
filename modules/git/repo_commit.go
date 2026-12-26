// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"

	"gitea.dev/modules/container"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/setting"
)

// GetBranchCommitID returns last commit ID string of given branch.
func (repo *Repository) GetBranchCommitID(ctx context.Context, name string) (string, error) {
	return repo.GetRefCommitID(ctx, BranchPrefix+name)
}

// GetTagCommitID returns last commit ID string of given tag.
func (repo *Repository) GetTagCommitID(ctx context.Context, name string) (string, error) {
	return repo.GetRefCommitID(ctx, TagPrefix+name)
}

// GetCommit returns a commit object of by the git ref.
func (repo *Repository) GetCommit(ctx context.Context, ref string) (*Commit, error) {
	id, err := repo.ConvertToGitID(ctx, ref)
	if err != nil {
		return nil, err
	}

	return repo.getCommit(ctx, id)
}

// GetBranchCommit returns the last commit of given branch.
func (repo *Repository) GetBranchCommit(ctx context.Context, name string) (*Commit, error) {
	return repo.GetCommit(ctx, RefNameFromBranch(name).String())
}

// GetTagCommit get the commit of the specific tag via name
func (repo *Repository) GetTagCommit(ctx context.Context, name string) (*Commit, error) {
	return repo.GetCommit(ctx, RefNameFromTag(name).String())
}

const prettyLogFormat = `--pretty=format:%H`

func (repo *Repository) ShowPrettyFormatLogToList(ctx context.Context, revisionRange string) ([]*Commit, error) {
	// avoid: ambiguous argument 'refs/a...refs/b': unknown revision or path not in the working tree. Use '--': 'git <command> [<revision>...] -- [<file>...]'
	logs, _, err := gitcmd.NewCommand("log").AddArguments(prettyLogFormat).
		AddDynamicArguments(revisionRange).AddArguments("--").WithRepo(repo).
		RunStdBytes(ctx)
	if err != nil {
		return nil, err
	}
	return repo.parsePrettyFormatLogToList(ctx, logs)
}

func (repo *Repository) parsePrettyFormatLogToList(ctx context.Context, logs []byte) ([]*Commit, error) {
	var commits []*Commit
	if len(logs) == 0 {
		return commits, nil
	}

	parts := bytes.SplitSeq(logs, []byte{'\n'})

	for commitID := range parts {
		commit, err := repo.GetCommit(ctx, string(commitID))
		if err != nil {
			return nil, err
		}
		commits = append(commits, commit)
	}

	return commits, nil
}

func (repo *Repository) getCommitByPathWithID(ctx context.Context, id ObjectID, relpath string) (*Commit, error) {
	stdout, _, runErr := gitcmd.NewCommand("log", "-1", prettyLogFormat).
		AddDynamicArguments(id.String()).
		AddDashesAndLiteralPaths(relpath).
		WithRepo(repo).
		RunStdString(ctx)
	if runErr != nil {
		return nil, runErr
	}

	id, err := NewIDFromString(stdout)
	if err != nil {
		return nil, err
	}

	return repo.getCommit(ctx, id)
}

// GetCommitByPath returns the last commit of relative path.
func (repo *Repository) GetCommitByPath(ctx context.Context, relpath string) (*Commit, error) {
	stdout, _, runErr := gitcmd.NewCommand("log", "-1", prettyLogFormat).
		AddDashesAndLiteralPaths(relpath).
		WithRepo(repo).
		RunStdBytes(ctx)
	if runErr != nil {
		return nil, runErr
	}

	commits, err := repo.parsePrettyFormatLogToList(ctx, stdout)
	if err != nil {
		return nil, err
	}
	if len(commits) == 0 {
		return nil, ErrNotExist{ID: relpath}
	}
	return commits[0], nil
}

// commitsByRangeWithTime returns the specific page commits before current revision, with not, since, until support
func (repo *Repository) commitsByRangeWithTime(ctx context.Context, id ObjectID, page, pageSize int, not, since, until string) ([]*Commit, error) {
	cmd := gitcmd.NewCommand("log").
		AddOptionFormat("--skip=%d", (page-1)*pageSize).
		AddOptionFormat("--max-count=%d", pageSize).
		AddArguments(prettyLogFormat).
		AddDynamicArguments(id.String())

	if not != "" {
		cmd.AddOptionValues("--not", not)
	}
	if since != "" {
		cmd.AddOptionFormat("--since=%s", since)
	}
	if until != "" {
		cmd.AddOptionFormat("--until=%s", until)
	}

	stdout, _, err := cmd.WithRepo(repo).RunStdBytes(ctx)
	if err != nil {
		return nil, err
	}

	return repo.parsePrettyFormatLogToList(ctx, stdout)
}

// searchLiteralQuoter quotes a search term for "--basic-regexp".
// "--fixed-strings" is not enough: git built with PCRE puts the term between \Q and \E, so a \E in the term ends the quoting.
var searchLiteralQuoter = strings.NewReplacer(`\`, `\\`, `.`, `\.`, `[`, `\[`, `*`, `\*`, `^`, `\^`, `$`, `\$`)

func (repo *Repository) searchCommits(ctx context.Context, id ObjectID, opts SearchCommitsOptions) ([]*Commit, error) {
	// add common arguments to git command
	addCommonSearchArgs := func(c *gitcmd.Command) {
		// ignore case
		c.AddArguments("-i")

		// interpret search string keywords as string instead of regex, they are quoted by searchLiteralQuoter
		c.AddArguments("--basic-regexp")

		// add authors if present in search query
		for _, v := range opts.Authors {
			c.AddOptionFormat("--author=%s", searchLiteralQuoter.Replace(v))
		}

		// add committers if present in search query
		for _, v := range opts.Committers {
			c.AddOptionFormat("--committer=%s", searchLiteralQuoter.Replace(v))
		}

		// add time constraints if present in search query
		if len(opts.After) > 0 {
			c.AddOptionFormat("--after=%s", opts.After)
		}
		if len(opts.Before) > 0 {
			c.AddOptionFormat("--before=%s", opts.Before)
		}
	}

	// create new git log command with limit of 100 commits
	cmd := gitcmd.NewCommand("log", "-100", prettyLogFormat).AddDynamicArguments(id.String())

	// pretend that all refs along with HEAD were listed on command line as <commis>
	// https://git-scm.com/docs/git-log#Documentation/git-log.txt---all
	// note this is done only for command created above
	if opts.All {
		cmd.AddArguments("--all")
	}

	// add remaining keywords from search string
	// note this is done only for command created above
	for _, v := range opts.Keywords {
		cmd.AddOptionFormat("--grep=%s", searchLiteralQuoter.Replace(v))
	}

	// search for commits matching given constraints and keywords in commit msg
	addCommonSearchArgs(cmd)
	stdout, _, err := cmd.WithRepo(repo).RunStdBytes(ctx)
	if err != nil {
		return nil, err
	}
	if len(stdout) != 0 {
		stdout = append(stdout, '\n')
	}

	// if there are any keywords (ie not committer:, author:, time:)
	// then let's iterate over them
	for _, v := range opts.Keywords {
		// ignore anything not matching a valid sha pattern (TODO: the legacy min-length is pretty small, is it right or fine?)
		if IsStringValidObjectID(id.Type(), v, 4) {
			// create new git log command with 1 commit limit, "--no-walk" keeps it from walking the history for an older commit that matches
			hashCmd := gitcmd.NewCommand("log", "-1", "--no-walk", prettyLogFormat)
			// add previous arguments except for --grep and --all
			addCommonSearchArgs(hashCmd)
			// add keyword as <commit>
			hashCmd.AddDynamicArguments(v)

			// search with given constraints for commit matching sha hash of v
			hashMatching, _, err := hashCmd.WithRepo(repo).RunStdBytes(ctx)
			if err != nil || bytes.Contains(stdout, hashMatching) {
				continue
			}
			stdout = append(stdout, hashMatching...)
			stdout = append(stdout, '\n')
		}
	}

	return repo.parsePrettyFormatLogToList(ctx, bytes.TrimSuffix(stdout, []byte{'\n'}))
}

// FileChangedBetweenCommits Returns true if the file changed between commit IDs id1 and id2
// You must ensure that id1 and id2 are valid commit ids.
func (repo *Repository) FileChangedBetweenCommits(ctx context.Context, filename, id1, id2 string) (bool, error) {
	stdout, _, err := gitcmd.NewCommand("diff", "--name-only", "-z").
		AddDynamicArguments(id1, id2).
		AddDashesAndLiteralPaths(filename).
		WithRepo(repo).
		RunStdString(ctx)
	if err != nil {
		return false, err
	}
	return len(strings.TrimSpace(stdout)) > 0, nil
}

type CommitsByFileAndRangeOptions struct {
	Revision string
	File     string
	Not      string
	Page     int
	Since    string
	Until    string

	// when using FollowRename, there is no quick way to know the total count, so use hasMore to indicate if there are more commits to load
	FollowRename bool
}

// CommitsByFileAndRange return the commits according revision file and the page
func (repo *Repository) CommitsByFileAndRange(ctx context.Context, opts CommitsByFileAndRangeOptions) (commits []*Commit, hasMore bool, _ error) {
	limit := setting.Git.CommitsRangeSize
	gitCmd := gitcmd.NewCommand("--no-pager", "log").
		AddArguments("--pretty=tformat:%H").
		AddOptionFormat("--max-count=%d", limit+1).
		AddOptionFormat("--skip=%d", (opts.Page-1)*setting.Git.CommitsRangeSize)
	if opts.FollowRename {
		gitCmd.AddArguments("--follow")
	}
	if opts.Since != "" {
		gitCmd.AddOptionFormat("--since=%s", opts.Since)
	}
	if opts.Until != "" {
		gitCmd.AddOptionFormat("--until=%s", opts.Until)
	}
	gitCmd.AddDynamicArguments(opts.Revision)
	if opts.Not != "" {
		gitCmd.AddOptionValues("--not", opts.Not)
	}
	gitCmd.AddDashesAndLiteralPaths(opts.File)

	stdoutReader, stdoutReaderClose := gitCmd.MakeStdoutPipe()
	defer stdoutReaderClose()
	err := gitCmd.WithRepo(repo).
		WithPipelineFunc(func(context gitcmd.Context) error {
			objectFormat, err := repo.GetObjectFormat(ctx)
			if err != nil {
				return err
			}

			length := objectFormat.FullLength()
			shaline := make([]byte, length+1)
			for {
				n, err := io.ReadFull(stdoutReader, shaline)
				if err != nil || n < length {
					if err == io.EOF {
						err = nil
					}
					return err
				}
				objectID, err := NewIDFromString(string(shaline[0:length]))
				if err != nil {
					return err
				}
				commit, err := repo.getCommit(ctx, objectID)
				if err != nil {
					return err
				}
				commits = append(commits, commit)
			}
		}).
		RunWithStderr(ctx)

	hasMore = len(commits) > limit
	if hasMore {
		commits = commits[:limit]
	}
	return commits, hasMore, err
}

// CommitsBetween returns a list that contains commits between [after, before). After is the first item in the slice.
// If "before" and "after" are not related, it returns the all commits for the "after" commit.
func (repo *Repository) CommitsBetween(ctx context.Context, afterRef, beforeRef RefName, limit int, optSkip ...int) ([]*Commit, error) {
	cmd := gitcmd.NewCommand("rev-list").WithRepo(repo)
	if limit >= 0 {
		cmd.AddOptionValues("--max-count", strconv.Itoa(limit))
	}
	if len(optSkip) > 0 {
		cmd.AddOptionValues("--skip", strconv.Itoa(optSkip[0]))
	}
	if beforeRef == "" {
		cmd.AddDynamicArguments(afterRef.String())
	} else {
		cmd.AddDynamicArguments(beforeRef.String() + ".." + afterRef.String())
	}
	stdout, _, err := cmd.RunStdBytes(ctx)
	if err != nil {
		return nil, err
	}
	return repo.parsePrettyFormatLogToList(ctx, bytes.TrimSpace(stdout))
}

// commitsBefore the limit is depth, not total number of returned commits.
func (repo *Repository) commitsBefore(ctx context.Context, id ObjectID, limit int) ([]*Commit, error) {
	cmd := gitcmd.NewCommand("log", prettyLogFormat)
	if limit > 0 {
		cmd.AddOptionFormat("-%d", limit)
	}
	cmd.AddDynamicArguments(id.String())

	stdout, _, runErr := cmd.WithRepo(repo).RunStdBytes(ctx)
	if runErr != nil {
		return nil, runErr
	}

	formattedLog, err := repo.parsePrettyFormatLogToList(ctx, bytes.TrimSpace(stdout))
	if err != nil {
		return nil, err
	}

	commits := make([]*Commit, 0, len(formattedLog))
	for _, commit := range formattedLog {
		branches, err := getCommitRefNames(ctx, repo, commit.ID.String(), 2, BranchPrefix)
		if err != nil {
			return nil, err
		}

		if len(branches) > 1 {
			break
		}

		commits = append(commits, commit)
	}

	return commits, nil
}

func (repo *Repository) getCommitsBefore(ctx context.Context, id ObjectID) ([]*Commit, error) {
	return repo.commitsBefore(ctx, id, 0)
}

func (repo *Repository) getCommitsBeforeLimit(ctx context.Context, id ObjectID, num int) ([]*Commit, error) {
	return repo.commitsBefore(ctx, id, num)
}

func getCommitRefNames(ctx context.Context, repo RepositoryFacade, commitID string, limit int, refPrefixes ...string) ([]string, error) {
	stdout, _, err := gitcmd.NewCommand("for-each-ref", "--format=%(refname:strip=2)").
		AddOptionFormat("--count=%d", limit).
		AddOptionValues("--contains", commitID).
		AddDynamicArguments(refPrefixes...).
		WithRepo(repo).
		RunStdString(ctx)
	if err != nil {
		return nil, err
	}
	return strings.Fields(stdout), nil
}

// GetCommitsFromIDs get commits from commit IDs
func (repo *Repository) GetCommitsFromIDs(ctx context.Context, commitIDs []string) []*Commit {
	commits := make([]*Commit, 0, len(commitIDs))

	for _, commitID := range commitIDs {
		commit, err := repo.GetCommit(ctx, commitID)
		if err == nil && commit != nil {
			commits = append(commits, commit)
		}
	}

	return commits
}

// IsCommitInRepo checks if the commit exists in the repository.
func IsCommitInRepo(ctx context.Context, repo gitrepo.RepositoryFacade, commitID string) (bool, error) {
	// "--quiet" makes it exit with 1 and no output if the commit doesn't exist
	_, _, err := gitcmd.NewCommand("rev-parse", "--verify", "--quiet").
		AddDynamicArguments(commitID + "^{commit}").
		WithRepo(repo).
		RunStdString(ctx)
	if gitcmd.IsErrorExitCode(err, 1) {
		return false, nil
	}
	return err == nil, err
}

// IsCommitInBranch checks if the commit is on the branch.
// It returns false (no error) if the commit doesn't exist or isn't on the branch.
func IsCommitInBranch(ctx context.Context, repo gitrepo.RepositoryFacade, commitID, branch string) (r bool, err error) {
	if exist, err := IsCommitInRepo(ctx, repo, commitID); err != nil || !exist {
		return false, err
	}

	stdout, _, err := gitcmd.NewCommand("branch", "--contains").
		AddDynamicArguments(commitID, branch).
		WithRepo(repo).
		RunStdString(ctx)
	if err != nil {
		return false, err
	}
	return len(stdout) > 0, nil
}

// FindMergeCommit returns a merge commit that newRev adds to oldRev, or to all existing refs if oldRev is the empty commit ID
func FindMergeCommit(ctx context.Context, repo gitrepo.RepositoryFacade, oldRev, newRev string, env []string) (string, error) {
	cmd := gitcmd.NewCommand("rev-list", "--merges", "--max-count=1").AddDynamicArguments(newRev)
	if IsEmptyObjectID(oldRev) {
		cmd.AddArguments("--not", "--all")
	} else {
		cmd.AddDynamicArguments("^" + oldRev)
	}
	stdout, _, err := cmd.WithEnv(env).WithRepo(repo).RunStdString(ctx)
	return strings.TrimSpace(stdout), err
}

// IsCommitInBranchOrTag checks if any branch or tag contains the commit.
func IsCommitInBranchOrTag(ctx context.Context, repo gitrepo.RepositoryFacade, commitID string) (bool, error) {
	refNames, err := getCommitRefNames(ctx, repo, commitID, 1, BranchPrefix, TagPrefix)
	return len(refNames) > 0, err
}

// getCommitBranchStart returns the commit where the branch diverged
func getCommitBranchStart(ctx context.Context, repo RepositoryFacade, branch, endCommitID string, env []string) (string, error) {
	stdout, _, err := gitcmd.NewCommand("rev-list").
		AddDynamicArguments(endCommitID).
		AddArguments("--not").
		AddOptionFormat("--exclude=%s", branch).
		AddArguments("--branches").
		WithRepo(repo).WithEnv(env).RunStdString(ctx)
	if err != nil {
		return "", err
	}
	branchOnlyCommitIDs := container.SetOf(strings.Fields(stdout)...)

	if len(branchOnlyCommitIDs) > 0 {
		// git stops walking early when commit dates are skewed, so commits of other branches may be listed too
		stdout, _, err = gitcmd.NewCommand("rev-list").
			AddOptionFormat("--exclude=%s", branch).
			AddArguments("--branches").
			WithRepo(repo).WithEnv(env).RunStdString(ctx)
		if err != nil {
			return "", err
		}
		branchOnlyCommitIDs.RemoveFromSlice(strings.Fields(stdout))
	}

	// any shared history shows up within one more commit than the branch has on its own
	stdout, _, err = gitcmd.NewCommand("rev-list").
		AddOptionFormat("--max-count=%d", len(branchOnlyCommitIDs)+1).
		AddDynamicArguments(endCommitID).
		WithRepo(repo).WithEnv(env).RunStdString(ctx)
	if err != nil {
		return "", err
	}

	// the first commit contained by another branch is considered as the divergence point
	for commitID := range strings.FieldsSeq(stdout) {
		if !branchOnlyCommitIDs.Contains(commitID) {
			return commitID, nil
		}
	}

	return "", nil
}

// GetRefCommitID returns the last commit ID string of given reference (branch or tag).
func (repo *Repository) GetRefCommitID(ctx context.Context, name string) (string, error) {
	if !IsValidRevision(name) {
		return "", ErrNotExist{name, ""}
	}
	batch, cancel, err := repo.CatFileBatch()
	if err != nil {
		return "", err
	}
	defer cancel()
	info, err := batch.QueryInfo(name)
	if IsErrNotExist(err) {
		return "", ErrNotExist{name, ""}
	} else if err != nil {
		return "", err
	}
	return info.ID, nil
}

func (repo *Repository) getCommit(_ context.Context, id ObjectID) (*Commit, error) {
	batch, cancel, err := repo.CatFileBatch()
	if err != nil {
		return nil, err
	}
	defer cancel()
	return repo.getCommitWithBatch(batch, id)
}

// ReadBatchCommit reads a commit from CatFileBatch.QueryContent, content above MaxGitObjectSize is dropped.
func ReadBatchCommit(id ObjectID, rd BufferedReader, size int64) (*Commit, error) {
	commit, err := CommitFromReader(id, io.LimitReader(rd, min(size, MaxGitObjectSize)))
	if err != nil {
		return nil, err
	}
	return commit, DiscardFull(rd, max(size-MaxGitObjectSize, 0)+1)
}

func readBatchObject(rd BufferedReader, size, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(rd, min(size, limit)))
	if err != nil {
		return nil, err
	}
	return data, DiscardFull(rd, max(size-limit, 0)+1)
}

func (repo *Repository) getCommitWithBatch(batch CatFileBatch, id ObjectID) (*Commit, error) {
	info, rd, err := batch.QueryContent(id.String())
	if err != nil {
		if errors.Is(err, io.EOF) || IsErrNotExist(err) {
			return nil, ErrNotExist{ID: id.String()}
		}
		return nil, err
	}

	switch info.Type {
	case "missing":
		return nil, ErrNotExist{ID: id.String()}
	case "tag":
		data, err := readBatchObject(rd, info.Size, MaxGitObjectSize)
		if err != nil {
			return nil, err
		}
		tag, err := parseTagData(id.Type(), data)
		if err != nil {
			return nil, err
		}
		return repo.getCommitWithBatch(batch, tag.Object)
	case "commit":
		return ReadBatchCommit(id, rd, info.Size)
	default:
		if info.Type != "blob" && info.Type != "tree" {
			setting.PanicInDevOrTesting("Unknown cat-file object type %s for object %s in repo %s", info.Type, id.String(), repo.LogString())
		}
		if err := DiscardFull(rd, info.Size+1); err != nil {
			return nil, err
		}
		return nil, ErrNotExist{
			ID: id.String(),
		}
	}
}

// ConvertToGitID returns a git object ID from the git ref, it doesn't guarantee the returned ID really exists
func (repo *Repository) ConvertToGitID(ctx context.Context, ref string) (ObjectID, error) {
	objectFormat, err := repo.GetObjectFormat(ctx)
	if err != nil {
		return nil, err
	}
	if IsStringValidObjectID(objectFormat, ref) {
		return NewIDFromString(ref)
	}
	id, err := repo.GetRefCommitID(ctx, ref)
	if err != nil {
		return nil, err
	}
	return MustIDFromString(id), nil
}
