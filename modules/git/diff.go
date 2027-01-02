// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

// RawDiffType output format: diff or patch
type RawDiffType string

const (
	RawDiffNormal RawDiffType = "diff"
	RawDiffPatch  RawDiffType = "patch"
)

// GetRawDiff dumps diff results of repository in given commit ID to io.Writer.
func GetRawDiff(ctx context.Context, repo *Repository, commitID string, diffType RawDiffType, writer io.Writer) (retErr error) {
	cmd, err := getRepoRawDiffForFileCmd(ctx, repo, "", commitID, diffType, nil, nil)
	if err != nil {
		return fmt.Errorf("getRepoRawDiffForFileCmd: %w", err)
	}
	return cmd.WithStdoutCopy(writer).RunWithStderr(ctx)
}

// GetFileDiffCutAroundLine cuts the old or new part of the diff of a file around a specific line number
func GetFileDiffCutAroundLine(
	ctx context.Context, repo *Repository, startCommit, endCommit string, paths []string, whitespace gitcmd.TrustedCmdArgs,
	line int64, old bool, numbersOfLine int, startLine int64,
) (ret string, retErr error) {
	cmd, err := getRepoRawDiffForFileCmd(ctx, repo, startCommit, endCommit, RawDiffNormal, paths, whitespace)
	if err != nil {
		return "", fmt.Errorf("getRepoRawDiffForFileCmd: %w", err)
	}
	stdoutReader, stdoutClose := cmd.MakeStdoutPipe()
	defer stdoutClose()
	cmd.WithPipelineFunc(func(ctx gitcmd.Context) error {
		ret, err = CutDiffAroundLine(stdoutReader, line, old, numbersOfLine, startLine)
		return err
	})
	return ret, cmd.RunWithStderr(ctx)
}

type FileDiffHunk struct {
	OldStart, OldCount int64
	NewStart, NewCount int64
}

func parseFileDiffHunk(header string) FileDiffHunk {
	number := func(field string) int64 {
		value, _ := strconv.ParseInt(cmp.Or(field, "1"), 10, 32)
		return value
	}
	fields := globalVars().hunkRegex.FindStringSubmatch(header)
	if fields == nil {
		return FileDiffHunk{}
	}
	return FileDiffHunk{OldStart: number(fields[1]), OldCount: number(fields[2]), NewStart: number(fields[3]), NewCount: number(fields[4])}
}

func fileDiffCommand(repo *Repository, startCommit, endCommit string, paths []string, flags gitcmd.TrustedCmdArgs) *gitcmd.Command {
	return gitcmd.NewCommand("diff").WithRepo(repo).AddArguments(flags...).
		AddOptionFormat("--find-renames=%s", setting.Git.DiffRenameSimilarityThreshold).
		AddDynamicArguments(startCommit, endCommit).AddDashesAndLiteralPaths(paths...)
}

// GetFileDiffHunks returns the changes of a file without context, an addition starts at the old line that follows it
func GetFileDiffHunks(ctx context.Context, repo *Repository, startCommit, endCommit string, paths []string) ([]FileDiffHunk, error) {
	cmd := fileDiffCommand(repo, startCommit, endCommit, paths, gitcmd.TrustedCmdArgs{"--unified=0", "--text"})
	stdout, closeStdout := cmd.MakeStdoutPipe()
	defer closeStdout()
	var hunks []FileDiffHunk
	cmd.WithPipelineFunc(func(_ctx gitcmd.Context) error {
		scanner := NewGitDiffScanner(stdout)
		for scanner.Scan() {
			if !strings.HasPrefix(scanner.Text(), "@@ ") {
				continue
			}
			hunk := parseFileDiffHunk(scanner.Text())
			hunk.OldStart += util.Iif[int64](hunk.OldCount == 0, 1, 0)
			hunks = append(hunks, hunk)
		}
		return scanner.Err()
	})
	err := cmd.RunWithStderr(ctx)
	return hunks, err
}

func getRepoRawDiffForFileCmd(ctx context.Context, repo *Repository, startCommit, endCommit string, diffType RawDiffType, files []string, whitespace gitcmd.TrustedCmdArgs) (*gitcmd.Command, error) {
	files = util.SliceRemoveAll(files, "")
	if diffType == RawDiffNormal && startCommit != "" {
		return fileDiffCommand(repo, startCommit, endCommit, files, whitespace), nil
	}
	commit, err := repo.GetCommit(ctx, endCommit)
	if err != nil {
		return nil, err
	}

	cmd := gitcmd.NewCommand().WithRepo(repo)
	switch diffType {
	case RawDiffNormal:
		if parent, err := commit.ParentID(0); err == nil {
			return fileDiffCommand(repo, parent.String(), endCommit, files, whitespace), nil
		}
		cmd.AddArguments("show").AddDynamicArguments(endCommit).AddDashesAndLiteralPaths(files...)
	case RawDiffPatch:
		if len(startCommit) != 0 {
			query := fmt.Sprintf("%s...%s", endCommit, startCommit)
			cmd.AddArguments("format-patch", "--no-signature", "--stdout", "--root").AddDynamicArguments(query).AddDashesAndLiteralPaths(files...)
		} else if commit.ParentCount() == 0 {
			cmd.AddArguments("format-patch", "--no-signature", "--stdout", "--root").AddDynamicArguments(endCommit).AddDashesAndLiteralPaths(files...)
		} else {
			c, err := commit.Parent(ctx, repo, 0)
			if err != nil {
				return nil, err
			}
			query := fmt.Sprintf("%s...%s", endCommit, c.ID.String())
			cmd.AddArguments("format-patch", "--no-signature", "--stdout").AddDynamicArguments(query).AddDashesAndLiteralPaths(files...)
		}
	default:
		return nil, util.NewInvalidArgumentErrorf("invalid diff type: %s", diffType)
	}
	return cmd, nil
}

// ParseDiffHunkString parse the diff hunk content and return
func ParseDiffHunkString(diffHunk string) (leftLine, leftHunk, rightLine, rightHunk int) {
	hunk := parseFileDiffHunk(diffHunk)
	// patches stored before 28.3 can start at right line 0
	return int(hunk.OldStart), int(hunk.OldCount), max(int(hunk.NewStart), 1), int(hunk.NewCount)
}

const cmdDiffHead = "diff --git "

func isHeader(lof string, inHunk bool) bool {
	return strings.HasPrefix(lof, cmdDiffHead) || (!inHunk && (strings.HasPrefix(lof, "---") || strings.HasPrefix(lof, "+++")))
}

// NewGitDiffScanner cuts lines that don't fit into its buffer, see GIT-DIFF-PARSE-LONG-LINE
func NewGitDiffScanner(r io.Reader) *bufio.Scanner {
	maxLineSize := max(512*1024, int(setting.UI.MaxDisplayFileSize/16))
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, maxLineSize)
	inCutLine := false
	scanner.Split(func(data []byte, atEOF bool) (advance int, line []byte, err error) {
		advance, line, err = bufio.ScanLines(data, atEOF)
		skip := inCutLine // the start of this line was already returned
		if advance == 0 && len(data) >= maxLineSize {
			advance, line, inCutLine = len(data), data, true
		} else if advance > 0 {
			inCutLine = false
		}
		return advance, util.Iif(skip, nil, line), err
	})
	return scanner
}

// CutDiffAroundLine cuts a diff of a file in way that only the given line + numberOfLine above it will be shown
// it also recalculates hunks and adds the appropriate headers to the new diff.
// Warning: Only one-file diffs are allowed.
func CutDiffAroundLine(originalDiff io.Reader, line int64, old bool, numbersOfLine int, startLines ...int64) (string, error) {
	startLine := util.OptionalArg(startLines)
	if line == 0 || numbersOfLine == 0 {
		// no line or num of lines => no diff
		return "", nil
	}

	scanner := NewGitDiffScanner(originalDiff)
	hunk := make([]string, 0)

	// begin is the start of the hunk containing searched line
	// end is the end of the hunk ...
	// currentLine is the line number on the side of the searched line (differentiated by old)
	// otherLine is the line number on the opposite side of the searched line (differentiated by old)
	var begin, end, currentLine, otherLine, offset int64
	var headerLines int

	inHunk := false

	for scanner.Scan() {
		lof := scanner.Text()
		// Add header to enable parsing

		if isHeader(lof, inHunk) {
			if strings.HasPrefix(lof, cmdDiffHead) {
				inHunk = false
			}
			hunk = append(hunk, lof)
			headerLines++
		}
		if currentLine > line {
			break
		}
		// Detect "hunk" with contains commented lof
		if strings.HasPrefix(lof, "@@") {
			inHunk = true
			// Already got our hunk. End of hunk detected!
			if len(hunk) > headerLines {
				break
			}
			section := parseFileDiffHunk(lof)
			if old {
				begin, end, otherLine = section.OldStart, section.OldCount, section.NewStart
			} else {
				begin, end, otherLine = section.NewStart, section.NewCount, section.OldStart
			}
			if begin > line {
				break
			}
			if line < begin+end {
				hunk = append(hunk, lof)
				currentLine = begin
			} else {
				offset += section.NewCount - section.OldCount
			}
		} else if len(hunk) > headerLines {
			hunk = append(hunk, lof)
			// Count lines in context
			switch lof[0] {
			case '+':
				if !old {
					currentLine++
				} else {
					otherLine++
				}
			case '-':
				if old {
					currentLine++
				} else {
					otherLine++
				}
			case '\\':
				// FIXME: handle `\ No newline at end of file`
			default:
				currentLine++
				otherLine++
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("CutDiffAroundLine: scan: %w", err)
	}

	if currentLine == 0 { // expanded context between hunks
		otherLine = line + 1 + util.Iif(old, offset, -offset)
	}
	// otherLine is the next line on the opposite side.
	if startLine != 0 && (old && startLine >= otherLine || !old && -startLine >= otherLine) {
		return "", util.ErrorWrap(util.ErrUnprocessableContent, "invalid code comment range")
	}
	if currentLine == 0 {
		return "", nil
	}
	// headerLines + hunkLine (1) = totalNonCodeLines
	if startLine == 0 && len(hunk)-headerLines-1 <= numbersOfLine {
		// No need to cut the hunk => return existing hunk
		return strings.Join(hunk, "\n"), nil
	}
	var oldBegin, oldNumOfLines, newBegin, newNumOfLines int64
	if old {
		oldBegin = currentLine
		newBegin = otherLine
	} else {
		oldBegin = otherLine
		newBegin = currentLine
	}
	// calculate newBegin, ... by counting lines
	start := len(hunk)
	for count := 0; count < numbersOfLine && start > headerLines+1; {
		start--
		marker := hunk[start][0]
		switch marker {
		case '+':
			newBegin--
			newNumOfLines++
		case '-':
			oldBegin--
			oldNumOfLines++
		case '\\':
			continue
		default:
			oldBegin--
			newBegin--
			newNumOfLines++
			oldNumOfLines++
		}
		if (startLine < 0 && marker != '+' && -oldBegin == startLine) || (startLine > 0 && marker != '-' && newBegin == startLine) {
			break
		}
		count++
	}

	// construct the new hunk header
	hunk[headerLines] = fmt.Sprintf("@@ -%d,%d +%d,%d @@",
		oldBegin, oldNumOfLines, newBegin, newNumOfLines)
	return strings.Join(append(hunk[:headerLines+1], hunk[start:]...), "\n"), nil
}

// GetAffectedFiles returns the affected files between two commits
func GetAffectedFiles(ctx context.Context, repo *Repository, branchName, oldCommitID, newCommitID string, env []string) ([]string, error) {
	// env contains GIT_QUARANTINE_PATH/GIT_OBJECT_DIRECTORY/GIT_ALTERNATE_OBJECT_DIRECTORIES from git push pre-receive hook
	if IsEmptyObjectID(oldCommitID) {
		startCommitID, err := getCommitBranchStart(ctx, repo, branchName, newCommitID, env)
		if err != nil {
			return nil, err
		}
		if startCommitID == "" {
			// the new branch shares no history with other branches, so all its files are new
			newObjectID, err := NewIDFromString(newCommitID)
			if err != nil {
				setting.PanicInDevOrTesting("invalid commit id %q for repo %q: %v", newCommitID, repo.LogString(), err)
				return nil, err
			}
			startCommitID = newObjectID.Type().EmptyTree().String()
		}
		oldCommitID = startCommitID
	}
	return getFilesChangedBetweenWithEnv(ctx, repo, oldCommitID, newCommitID, env)
}
