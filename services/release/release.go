// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package release

import (
	"context"
	"errors"
	"fmt"
	"strings"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	"gitea.dev/services/context/upload"
	notify_service "gitea.dev/services/notify"
)

// ErrInvalidTagName represents a "InvalidTagName" kind of error.
type ErrInvalidTagName struct {
	TagName string
}

// IsErrInvalidTagName checks if an error is a ErrInvalidTagName.
func IsErrInvalidTagName(err error) bool {
	_, ok := err.(ErrInvalidTagName)
	return ok
}

func (err ErrInvalidTagName) Error() string {
	return fmt.Sprintf("release tag name is not valid [tag_name: %s]", err.TagName)
}

func (err ErrInvalidTagName) Unwrap() error {
	return util.ErrInvalidArgument
}

// ErrProtectedTagName represents a "ProtectedTagName" kind of error.
type ErrProtectedTagName struct {
	TagName string
}

// IsErrProtectedTagName checks if an error is a ErrProtectedTagName.
func IsErrProtectedTagName(err error) bool {
	_, ok := err.(ErrProtectedTagName)
	return ok
}

func (err ErrProtectedTagName) Error() string {
	return fmt.Sprintf("release tag name is protected [tag_name: %s]", err.TagName)
}

func (err ErrProtectedTagName) Unwrap() error {
	return util.ErrPermissionDenied
}

var ErrImmutableRelease = util.ErrorWrap(util.ErrUnprocessableContent, "release is immutable")

func assertReleaseMutable(old, rel *repo_model.Release, assetsChanged bool) error {
	var field string
	switch {
	case !old.IsImmutable:
		return nil
	case old.IsTag:
		return repo_model.ErrImmutableTag
	case rel.TagName != old.TagName:
		field = "tag_name"
	case rel.Target != old.Target:
		field = "target_commitish"
	case rel.IsDraft:
		field = "state"
	case assetsChanged:
		field = "assets"
	default:
		return nil
	}
	return util.ErrorWrap(ErrImmutableRelease, "%s cannot be changed when release is immutable", field)
}

func createTag(ctx context.Context, gitRepo *git.Repository, doer *user_model.User, rel *repo_model.Release, msg string) error {
	if !rel.IsImmutable {
		if err := repo_model.CheckTagMutable(ctx, rel.RepoID, rel.TagName); err != nil {
			return err
		}
	}

	err := rel.LoadAttributes(ctx)
	if err != nil {
		return err
	}

	err = rel.Repo.MustNotBeArchived()
	if err != nil {
		return err
	}

	// Only actual create when a release is published.
	if !rel.IsDraft {
		if !git.IsTagExist(ctx, rel.Repo, rel.TagName) {
			if err := rel.LoadAttributes(ctx); err != nil {
				log.Error("LoadAttributes: %v", err)
				return err
			}

			protectedTags, err := git_model.GetProtectedTags(ctx, rel.Repo.ID)
			if err != nil {
				return fmt.Errorf("GetProtectedTags: %w", err)
			}

			isAllowed, err := git_model.IsUserAllowedToControlTag(ctx, protectedTags, rel.TagName, doer.ID)
			if err != nil {
				return err
			}
			if !isAllowed {
				return ErrProtectedTagName{
					TagName: rel.TagName,
				}
			}

			target := util.IfZero(rel.Target, rel.Repo.DefaultBranch)
			commit, err := gitRepo.GetCommit(ctx, target)
			if err != nil {
				return err
			}
			if !rel.IsTag { // unlike tags, releases can be created without code write access
				if contained, err := git.IsCommitInBranchOrTag(ctx, rel.Repo, commit.ID.String()); err != nil {
					return err
				} else if !contained {
					return util.NewNotExistErrorf("target %q is not in any branch or tag", target)
				}
			}

			if len(msg) > 0 {
				if err = gitRepo.CreateAnnotatedTag(ctx, rel.TagName, msg, commit.ID.String()); err != nil {
					if strings.Contains(err.Error(), "is not a valid tag name") {
						return ErrInvalidTagName{
							TagName: rel.TagName,
						}
					}
					return err
				}
			} else if err = gitRepo.CreateTag(ctx, rel.TagName, commit.ID.String()); err != nil {
				if strings.Contains(err.Error(), "is not a valid tag name") {
					return ErrInvalidTagName{
						TagName: rel.TagName,
					}
				}
				return err
			}

			objectFormat := git.ObjectFormatFromName(rel.Repo.ObjectFormatName)
			commits := repository.NewPushCommits()
			commits.HeadCommit = repository.CommitToPushCommit(commit)
			commits.CompareURL = rel.Repo.ComposeCompareURL(objectFormat.EmptyObjectID().String(), commit.ID.String())

			refFullName := git.RefNameFromTag(rel.TagName)
			notify_service.PushCommits(
				ctx, doer, rel.Repo,
				&repository.PushUpdateOptions{
					RefFullName: refFullName,
					OldCommitID: objectFormat.EmptyObjectID().String(),
					NewCommitID: commit.ID.String(),
				}, commits)
			notify_service.CreateRef(ctx, doer, rel.Repo, refFullName, commit.ID.String())
		}
		if rel.PublishedUnix.IsZero() {
			rel.PublishedUnix = timeutil.TimeStampNow()
		}
		commit, err := gitRepo.GetTagCommit(ctx, rel.TagName)
		if err != nil {
			return fmt.Errorf("GetTagCommit: %w", err)
		}

		rel.Sha1 = commit.ID.String()
		rel.CreatedUnix = timeutil.TimeStamp(commit.Committer.When.Unix()) // dated by its commit, so an old commit does not become the latest release
		rel.NumCommits, err = git.CommitsCountOfCommit(ctx, rel.Repo, commit.ID.String())
		if err != nil {
			return fmt.Errorf("CommitsCount: %w", err)
		}

		if rel.PublisherID <= 0 {
			u, err := user_model.GetUserByEmail(ctx, commit.Author.Email)
			if err == nil {
				rel.PublisherID = u.ID
			}
		}
	} else {
		rel.CreatedUnix = timeutil.TimeStampNow()
	}
	return nil
}

// UpdateLatestRelease follows GitHub's make_latest, except that omitting it lets a newly published release become the latest only if it is the newest by date
func UpdateLatestRelease(ctx context.Context, repo *repo_model.Repository, rel *repo_model.Release, wasEligible bool, makeLatest api.MakeLatest) error {
	latestReleaseID := repo_model.GetLatestReleaseID(ctx, repo)
	switch {
	case makeLatest == api.MakeLatestTrue && rel.CanBeLatest():
		return repo_model.SetLatestReleaseID(ctx, repo, rel.ID)
	case makeLatest == api.MakeLatestLegacy:
		return repo_model.UnsetLatestReleaseID(ctx, repo, latestReleaseID)
	case latestReleaseID == rel.ID && !rel.CanBeLatest():
		return repo_model.UnsetLatestReleaseID(ctx, repo, rel.ID)
	case wasEligible || !rel.CanBeLatest(), latestReleaseID == 0 && makeLatest != api.MakeLatestFalse:
		return nil
	}
	newest, err := db.Find[repo_model.Release](ctx, repo_model.FindReleasesOptions{ListOptions: db.ListOptions{PageSize: 2}, RepoID: repo.ID, IsPreRelease: optional.Some(false)})
	if err != nil || newest[0].ID != rel.ID {
		return err
	}
	if makeLatest != api.MakeLatestFalse {
		return repo_model.UnsetLatestReleaseID(ctx, repo, latestReleaseID)
	}
	if latestReleaseID != 0 || len(newest) == 1 {
		return nil
	}
	return repo_model.SetLatestReleaseID(ctx, repo, newest[1].ID)
}

// CreateRelease creates a new release of repository.
func CreateRelease(ctx context.Context, gitRepo *git.Repository, rel *repo_model.Release, attachmentUUIDs []string, msg string, makeLatest api.MakeLatest) error {
	has, err := repo_model.IsReleaseExist(ctx, rel.RepoID, rel.TagName)
	if err != nil {
		return err
	} else if has {
		return repo_model.ErrReleaseAlreadyExist{
			TagName: rel.TagName,
		}
	}

	if err = createTag(ctx, gitRepo, rel.Publisher, rel, msg); err != nil {
		return err
	}

	rel.Title = util.EllipsisDisplayString(rel.Title, 255)
	if err = db.WithTx(ctx, func(ctx context.Context) error {
		if err := repo_model.LockRelease(ctx, rel); err != nil {
			return err
		}
		if err := db.Insert(ctx, rel); err != nil {
			return err
		}
		return repo_model.AddReleaseAttachments(ctx, rel.ID, attachmentUUIDs)
	}); err != nil {
		return err
	}

	if err = UpdateLatestRelease(ctx, rel.Repo, rel, false, makeLatest); err != nil {
		return err
	}

	if !rel.IsDraft {
		notify_service.NewRelease(ctx, rel.Publisher, rel)
	}

	return nil
}

// ErrTagAlreadyExists represents an error that tag with such name already exists.
type ErrTagAlreadyExists struct {
	TagName string
}

// IsErrTagAlreadyExists checks if an error is an ErrTagAlreadyExists.
func IsErrTagAlreadyExists(err error) bool {
	_, ok := err.(ErrTagAlreadyExists)
	return ok
}

func (err ErrTagAlreadyExists) Error() string {
	return fmt.Sprintf("tag already exists [name: %s]", err.TagName)
}

func (err ErrTagAlreadyExists) Unwrap() error {
	return util.ErrAlreadyExist
}

// CreateNewTag creates a new repository tag
func CreateNewTag(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, commit, tagName, msg string) error {
	has, err := repo_model.IsReleaseExist(ctx, repo.ID, tagName)
	if err != nil {
		return err
	} else if has {
		return ErrTagAlreadyExists{
			TagName: tagName,
		}
	}

	gitRepo, err := git.OpenRepositoryFromContext(ctx, repo)
	if err != nil {
		return err
	}
	defer gitRepo.Close()

	rel := &repo_model.Release{
		RepoID:       repo.ID,
		Repo:         repo,
		PublisherID:  doer.ID,
		Publisher:    doer,
		TagName:      tagName,
		Target:       commit,
		IsDraft:      false,
		IsPrerelease: false,
		IsTag:        true,
	}

	if err = createTag(ctx, gitRepo, doer, rel, msg); err != nil {
		return err
	}

	return db.Insert(ctx, rel)
}

// UpdateRelease updates information, attachments of a release and will create tag if it's not a draft and tag not exist.
// addAttachmentUUIDs accept a slice of new created attachments' uuids which will be reassigned release_id as the created release
// delAttachmentUUIDs accept a slice of attachments' uuids which will be deleted from the release
// editAttachments accept a map of attachment uuid to new attachment name which will be updated with attachments.
func UpdateRelease(ctx context.Context, doer *user_model.User, gitRepo *git.Repository, rel *repo_model.Release,
	addAttachmentUUIDs, delAttachmentUUIDs []string, editAttachments map[string]string, makeLatest api.MakeLatest,
) error {
	if rel.ID == 0 {
		return errors.New("UpdateRelease only accepts an exist release")
	}

	oldRelease, err := repo_model.GetReleaseByID(ctx, rel.ID)
	if err != nil {
		return err
	}
	isConvertedFromTag := oldRelease.IsTag && !rel.IsTag
	// a zero PublishedUnix means "draft", so withdrawing a release has to clear it again
	if rel.IsDraft {
		rel.PublishedUnix = 0
	} else if isConvertedFromTag || oldRelease.IsDraft {
		rel.PublishedUnix = timeutil.TimeStampNow()
	}

	rel.IsImmutable = oldRelease.IsImmutable
	if err := assertReleaseMutable(oldRelease, rel, len(addAttachmentUUIDs)+len(delAttachmentUUIDs)+len(editAttachments) > 0); err != nil {
		return err
	}
	if rel.TagName != oldRelease.TagName {
		if has, err := repo_model.IsReleaseExist(ctx, rel.RepoID, rel.TagName); err != nil {
			return err
		} else if has {
			return repo_model.ErrReleaseAlreadyExist{TagName: rel.TagName}
		}
	}

	if err := createTag(ctx, gitRepo, doer, rel, ""); err != nil {
		return err
	}

	if err := db.WithTx(ctx, func(ctx context.Context) error {
		if err = repo_model.LockRelease(ctx, rel); err != nil {
			return err
		}

		if err = repo_model.UpdateRelease(ctx, rel); err != nil {
			return err
		}

		if err = UpdateLatestRelease(ctx, rel.Repo, rel, oldRelease.CanBeLatest(), makeLatest); err != nil {
			return err
		}

		if err = repo_model.AddReleaseAttachments(ctx, rel.ID, addAttachmentUUIDs); err != nil {
			return fmt.Errorf("AddReleaseAttachments: %w", err)
		}

		deletedUUIDs := make(container.Set[string])
		if len(delAttachmentUUIDs) > 0 {
			// Check attachments
			attachments, err := repo_model.GetAttachmentsByUUIDs(ctx, delAttachmentUUIDs)
			if err != nil {
				return fmt.Errorf("GetAttachmentsByUUIDs [uuids: %v]: %w", delAttachmentUUIDs, err)
			}
			for _, attach := range attachments {
				if attach.ReleaseID != rel.ID {
					return util.NewPermissionDeniedErrorf("delete attachment of release permission denied")
				}
				deletedUUIDs.Add(attach.UUID)
			}

			if _, err := repo_model.DeleteAttachments(ctx, attachments, true); err != nil {
				return fmt.Errorf("DeleteAttachments [uuids: %v]: %w", delAttachmentUUIDs, err)
			}
		}

		if len(editAttachments) > 0 {
			updateAttachmentsList := make([]string, 0, len(editAttachments))
			for k := range editAttachments {
				updateAttachmentsList = append(updateAttachmentsList, k)
			}
			// Check attachments
			attachments, err := repo_model.GetAttachmentsByUUIDs(ctx, updateAttachmentsList)
			if err != nil {
				return fmt.Errorf("GetAttachmentsByUUIDs [uuids: %v]: %w", updateAttachmentsList, err)
			}
			for _, attach := range attachments {
				if attach.ReleaseID != rel.ID {
					return util.NewPermissionDeniedErrorf("update attachment of release permission denied")
				}
			}

			for uuid, newName := range editAttachments {
				if deletedUUIDs.Contains(uuid) {
					continue
				}
				if err = upload.Verify(nil, newName, setting.Repository.Release.AllowedTypes); err != nil {
					return err
				}
				if err = repo_model.UpdateAttachmentByUUID(ctx, &repo_model.Attachment{
					UUID: uuid,
					Name: newName,
				}, "name"); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}

	if !rel.IsDraft {
		if !isConvertedFromTag && !oldRelease.IsDraft {
			notify_service.UpdateRelease(ctx, doer, rel, oldRelease)
			return nil
		}
		notify_service.NewRelease(ctx, doer, rel)
	}
	return nil
}

func replaceDraftByTag(ctx context.Context, repo *repo_model.Repository, draft *repo_model.Release) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := db.DeleteByID[repo_model.Release](ctx, draft.ID); err != nil {
			return err
		}
		if !git.IsTagExist(ctx, repo, draft.TagName) {
			return nil
		}

		gitRepo, err := git.OpenRepositoryFromContext(ctx, repo)
		if err != nil {
			return err
		}
		defer gitRepo.Close()

		tag, err := gitRepo.GetTag(ctx, draft.TagName)
		if err != nil {
			return fmt.Errorf("GetTag: %w", err)
		}
		commit, err := gitRepo.GetTagCommit(ctx, draft.TagName)
		if err != nil {
			return fmt.Errorf("GetTagCommit: %w", err)
		}

		title, note := git.SplitCommitTitleBody(tag.MessageUTF8(), 255)
		createdUnix := timeutil.TimeStamp(commit.Committer.When.Unix())
		publishedUnix := createdUnix
		if tag.Tagger != nil {
			publishedUnix = timeutil.TimeStamp(tag.Tagger.When.Unix())
		}
		return db.Insert(ctx, &repo_model.Release{
			RepoID:        repo.ID,
			PublisherID:   draft.PublisherID,
			TagName:       draft.TagName,
			Title:         title,
			Note:          note,
			Sha1:          commit.ID.String(),
			NumCommits:    -1,
			IsTag:         true,
			CreatedUnix:   createdUnix,
			PublishedUnix: publishedUnix,
		})
	})
}

// DeleteReleaseByID deletes a release and corresponding Git tag by given ID.
func DeleteReleaseByID(ctx context.Context, repo *repo_model.Repository, rel *repo_model.Release, doer *user_model.User, delTag bool) error {
	isRelease := !rel.IsTag
	if delTag {
		protectedTags, err := git_model.GetProtectedTags(ctx, rel.RepoID)
		if err != nil {
			return fmt.Errorf("GetProtectedTags: %w", err)
		}
		isAllowed, err := git_model.IsUserAllowedToControlTag(ctx, protectedTags, rel.TagName, doer.ID)
		if err != nil {
			return err
		}
		if !isAllowed {
			return ErrProtectedTagName{
				TagName: rel.TagName,
			}
		}

		stdout, _, err := gitcmd.NewCommand("tag", "-d").AddDashesAndList(rel.TagName).WithRepo(repo).RunStdString(ctx)
		if err != nil && !strings.Contains(err.Error(), "not found") {
			log.Error("DeleteReleaseByID (git tag -d): %d in %v Failed:\nStdout: %s\nError: %v", rel.ID, repo, stdout, err)
			return fmt.Errorf("git tag -d: %w", err)
		}

		refName := git.RefNameFromTag(rel.TagName)
		objectFormat := git.ObjectFormatFromName(repo.ObjectFormatName)
		notify_service.PushCommits(
			ctx, doer, repo,
			&repository.PushUpdateOptions{
				RefFullName: refName,
				OldCommitID: rel.Sha1,
				NewCommitID: objectFormat.EmptyObjectID().String(),
			}, repository.NewPushCommits())
		notify_service.DeleteRef(ctx, doer, repo, refName)

		if _, err := db.DeleteByID[repo_model.Release](ctx, rel.ID); err != nil {
			return fmt.Errorf("DeleteReleaseByID: %w", err)
		}
	} else if rel.IsDraft {
		if err := replaceDraftByTag(ctx, repo, rel); err != nil {
			return fmt.Errorf("DeleteReleaseByID: %w", err)
		}
	} else {
		rel.IsTag = true

		if err := repo_model.UpdateRelease(ctx, rel); err != nil {
			return fmt.Errorf("Update: %w", err)
		}
	}

	if err := repo_model.UnsetLatestReleaseID(ctx, repo, rel.ID); err != nil {
		return fmt.Errorf("DeleteReleaseByID: %w", err)
	}

	rel.Repo = repo
	if err := rel.LoadAttributes(ctx); err != nil {
		return fmt.Errorf("LoadAttributes: %w", err)
	}

	if err := repo_model.DeleteAttachmentsByRelease(ctx, rel.ID); err != nil {
		return fmt.Errorf("DeleteAttachments: %w", err)
	}

	if _, err := db.DeleteByBean(ctx, &issues_model.Reaction{ReleaseID: rel.ID}); err != nil {
		return fmt.Errorf("DeleteReleaseByID: %w", err)
	}

	for i := range rel.Attachments {
		attachment := rel.Attachments[i]
		if err := storage.Attachments.Delete(attachment.RelativePath()); err != nil {
			log.Error("Delete attachment %s of release %s failed: %v", attachment.UUID, rel.ID, err)
		}
	}

	if isRelease {
		audit.RecordAs(ctx, doer, audit_model.RepositoryReleaseRemove, repo, "release", rel.TagName)
	}
	if !rel.IsDraft {
		notify_service.DeleteRelease(ctx, doer, rel)
	}
	return nil
}

// Init start release service
func Init() error {
	return initTagSyncQueue(graceful.GetManager().ShutdownContext())
}
