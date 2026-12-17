// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	system_model "gitea.dev/models/system"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/util"
	attachment_service "gitea.dev/services/attachment"
)

const artifactNameMaxLength = 231 // same as GitHub

// IsValidArtifactName follows GitHub's rules: letters, digits, combining marks, spaces, ".", "-" and "_",
// starting with a letter or digit and ending with a letter, digit or combining mark
func IsValidArtifactName(name string) bool {
	if name == "" || utf8.RuneCountInString(name) > artifactNameMaxLength {
		return false
	}
	first, _ := utf8.DecodeRuneInString(name)
	last, _ := utf8.DecodeLastRuneInString(name)
	if !unicode.IsLetter(first) && !unicode.IsDigit(first) {
		return false
	}
	if !unicode.IsLetter(last) && !unicode.IsDigit(last) && !unicode.IsMark(last) {
		return false
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) && !strings.ContainsRune(" .-_", r) {
			return false
		}
	}
	return true
}

// ParseArtifactNumber reports whether an identifier is an artifact number, all other identifiers are names
func ParseArtifactNumber(identifier string) (int64, bool) {
	if identifier == "" || strings.Trim(identifier, "0123456789") != "" {
		return 0, false
	}
	number, err := strconv.ParseInt(identifier, 10, 64)
	return number, err == nil
}

// GetArtifactByIdentifier finds an artifact by number, or by name among the doer's own artifacts
func GetArtifactByIdentifier(ctx context.Context, issueID int64, doer *user_model.User, identifier string) (*pull_model.Artifact, error) {
	if number, ok := ParseArtifactNumber(identifier); ok {
		return pull_model.GetArtifactByNumber(ctx, issueID, number)
	}
	return pull_model.GetArtifactByCreatorAndName(ctx, issueID, doer.ID, identifier)
}

func validateArtifactBody(body string) error {
	if int64(len(body)) > setting.Repository.PullRequest.ArtifactMaxBodySize {
		return util.ErrorWrap(util.ErrContentTooLarge, "artifact body exceeds %d bytes", setting.Repository.PullRequest.ArtifactMaxBodySize)
	}
	return nil
}

// normalizeArtifactCommit returns the commit ID in lowercase, as stored and compared with head
func normalizeArtifactCommit(ctx context.Context, gitRepo *git.Repository, commitOID string) (string, error) {
	if commitOID == "" {
		return "", nil
	}
	if _, err := git.NewIDFromString(commitOID); err != nil {
		return "", util.ErrorWrap(util.ErrUnprocessableContent, "commit_oid must be a full commit ID")
	}
	commit, err := gitRepo.GetCommit(ctx, commitOID)
	if git.IsErrNotExist(err) {
		return "", util.ErrorWrap(util.ErrUnprocessableContent, "commit %s does not exist", commitOID)
	} else if err != nil {
		return "", err
	}
	// git also resolves abbreviated IDs (a SHA-1 length ID in a SHA-256 repo) and peels tags, neither is this commit's full ID
	if !strings.EqualFold(commit.ID.String(), commitOID) {
		return "", util.ErrorWrap(util.ErrUnprocessableContent, "commit_oid must be a full commit ID")
	}
	return commit.ID.String(), nil
}

type PublishArtifactOptions struct {
	Type      pull_model.ArtifactType // empty means generic, like GitHub
	Body      string
	CommitOID string
}

// PublishArtifact creates the doer's artifact with this name, or adds a version to it
func PublishArtifact(ctx context.Context, gitRepo *git.Repository, issue *issues_model.Issue, doer *user_model.User, name string, opts PublishArtifactOptions) (art *pull_model.Artifact, created bool, err error) {
	if _, isNumber := ParseArtifactNumber(name); isNumber || !IsValidArtifactName(name) {
		return nil, false, util.ErrorWrap(util.ErrUnprocessableContent, "invalid artifact name %q", name)
	}
	opts.Type = util.IfZero(opts.Type, pull_model.ArtifactTypeGeneric)
	if !opts.Type.IsValid() {
		return nil, false, util.ErrorWrap(util.ErrUnprocessableContent, "invalid artifact type %q", opts.Type)
	}
	if err := validateArtifactBody(opts.Body); err != nil {
		return nil, false, err
	}
	if opts.CommitOID, err = normalizeArtifactCommit(ctx, gitRepo, opts.CommitOID); err != nil {
		return nil, false, err
	}

	ver := &pull_model.ArtifactVersion{Body: opts.Body, CommitOID: opts.CommitOID, ActorID: doer.ID}
	art, err = pull_model.GetArtifactByCreatorAndName(ctx, issue.ID, doer.ID, name)
	if errors.Is(err, util.ErrNotExist) {
		art = &pull_model.Artifact{
			RepoID:    issue.RepoID,
			IssueID:   issue.ID,
			CreatorID: doer.ID,
			Name:      name,
			LowerName: strings.ToLower(name),
			Type:      opts.Type,
		}
		createErr := pull_model.CreateArtifact(ctx, art, ver)
		if createErr == nil {
			return art, true, nil
		}
		// a concurrent publish of the same name won the unique index, publish a new version of its artifact instead
		if art, err = pull_model.GetArtifactByCreatorAndName(ctx, issue.ID, doer.ID, name); err != nil {
			return nil, false, createErr
		}
		ver.ID, ver.Version = 0, 0
	} else if err != nil {
		return nil, false, err
	}
	if art.Type != opts.Type {
		return nil, false, util.ErrorWrap(util.ErrAlreadyExist, "artifact %q has type %s, which cannot be changed", art.Name, art.Type)
	}
	return art, false, pull_model.AddArtifactVersion(ctx, art, setting.Repository.PullRequest.ArtifactMaxVersions, func(context.Context, int64) (*pull_model.ArtifactVersion, error) {
		return ver, nil
	})
}

type UpdateArtifactOptions struct {
	Body      *string // nil keeps the previous version's value
	CommitOID *string
}

func UpdateArtifact(ctx context.Context, gitRepo *git.Repository, art *pull_model.Artifact, doer *user_model.User, opts UpdateArtifactOptions) error {
	if opts.Body == nil && opts.CommitOID == nil {
		return nil // an identical version would only push real history out
	}
	if opts.Body != nil {
		if err := validateArtifactBody(*opts.Body); err != nil {
			return err
		}
	}
	if opts.CommitOID != nil {
		commitOID, err := normalizeArtifactCommit(ctx, gitRepo, *opts.CommitOID)
		if err != nil {
			return err
		}
		opts.CommitOID = &commitOID
	}
	return pull_model.AddArtifactVersion(ctx, art, setting.Repository.PullRequest.ArtifactMaxVersions, func(ctx context.Context, prevVersion int64) (*pull_model.ArtifactVersion, error) {
		prev, err := pull_model.GetArtifactVersion(ctx, art.ID, prevVersion)
		if err != nil {
			return nil, err
		}
		ver := &pull_model.ArtifactVersion{Body: prev.Body, CommitOID: prev.CommitOID, ActorID: doer.ID}
		if opts.Body != nil {
			ver.Body = *opts.Body
		}
		if opts.CommitOID != nil {
			ver.CommitOID = *opts.CommitOID
		}
		return ver, nil
	})
}

func DeleteArtifact(ctx context.Context, art *pull_model.Artifact) error {
	paths, err := pull_model.DeleteArtifacts(ctx, art)
	if err != nil {
		return err
	}
	for _, p := range paths {
		system_model.RemoveStorageWithNotice(ctx, storage.Attachments, "Delete pull request artifact file", p)
	}
	return nil
}

func isValidArtifactFileName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}

// UploadArtifactFile stores a file that the artifact's body references by name, replacing a file with the same name
func UploadArtifactFile(ctx context.Context, art *pull_model.Artifact, doer *user_model.User, name string, file *attachment_service.UploaderFile) (*repo_model.Attachment, error) {
	if !isValidArtifactFileName(name) {
		return nil, util.ErrorWrap(util.ErrUnprocessableContent, "invalid file name %q", name)
	}
	attach, err := attachment_service.UploadAttachmentForPullArtifact(ctx, file, &repo_model.Attachment{
		Name:           name,
		UploaderID:     doer.ID,
		RepoID:         art.RepoID,
		PullArtifactID: art.ID,
	})
	if err != nil {
		return nil, err
	}
	// only older files are replaced, so concurrent uploads of one name settle on the newest instead of deleting each other
	olds, err := repo_model.GetAttachmentsByPullArtifactID(ctx, art.ID)
	if err != nil {
		return nil, err
	}
	for _, old := range olds {
		if old.Name == name && old.ID < attach.ID {
			if err := repo_model.DeleteAttachment(ctx, old, true); err != nil {
				log.Error("DeleteAttachment of replaced artifact file %d: %v", old.ID, err) // the upload succeeded, the newest file is served
			}
		}
	}
	return attach, nil
}

// DeleteArtifactFile deletes every file of that name, so an older copy left by a failed replace cannot reappear
func DeleteArtifactFile(ctx context.Context, art *pull_model.Artifact, name string) error {
	files, err := repo_model.GetAttachmentsByPullArtifactID(ctx, art.ID)
	if err != nil {
		return err
	}
	files = slices.DeleteFunc(files, func(a *repo_model.Attachment) bool { return a.Name != name })
	if len(files) == 0 {
		return util.ErrorWrap(util.ErrNotExist, "artifact file %q does not exist", name)
	}
	_, err = repo_model.DeleteAttachments(ctx, files, true)
	return err
}

// ArtifactCommitStatus tells how an artifact's commit relates to the pull request's head
type ArtifactCommitStatus struct {
	IsHead        bool
	CommitsBehind int64
	NotInHistory  bool // e.g. after a force-push
}

func GetArtifactCommitStatus(ctx context.Context, repo *repo_model.Repository, headCommitID, commitOID string) (ArtifactCommitStatus, error) {
	if commitOID == headCommitID {
		return ArtifactCommitStatus{IsHead: true}, nil
	}
	err := gitcmd.NewCommand("merge-base", "--is-ancestor").AddDynamicArguments(commitOID, headCommitID).WithRepo(repo).RunWithStderr(ctx)
	if gitcmd.IsErrorExitCode(err, 1) || gitcmd.IsStderr(err, gitcmd.StderrPrefix("fatal: not a valid commit name "+commitOID)) { // the commit was garbage-collected after a force-push
		return ArtifactCommitStatus{NotInHistory: true}, nil
	} else if err != nil {
		return ArtifactCommitStatus{}, err
	}
	behind, countErr := git.CommitsCount(ctx, repo, git.CommitsCountOptions{Revision: []string{headCommitID}, Not: commitOID})
	return ArtifactCommitStatus{CommitsBehind: behind}, countErr
}

// CountArtifacts returns 0 when artifacts are disabled, so callers can use it to decide whether to show them
func CountArtifacts(ctx context.Context, issueID int64) (int64, error) {
	if !setting.Repository.PullRequest.EnableArtifacts {
		return 0, nil
	}
	return pull_model.CountArtifactsByIssueID(ctx, issueID)
}

func GetPullHeadCommitID(ctx context.Context, gitRepo *git.Repository, issue *issues_model.Issue) (string, error) {
	if err := issue.LoadPullRequest(ctx); err != nil {
		return "", err
	}
	return gitRepo.GetRefCommitID(ctx, issue.PullRequest.GetGitHeadRefName())
}
