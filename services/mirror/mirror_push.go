// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mirror

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sync"
	"time"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/lfs"
	"gitea.dev/modules/log"
	"gitea.dev/modules/process"
	"gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	"gitea.dev/services/migrations"
	repo_service "gitea.dev/services/repository"
)

var stripExitStatus = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`exit status \d+ - `)
})

func CreatePushMirror(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, addr string, interval time.Duration, syncOnCommit bool) (*repo_model.PushMirror, error) {
	remoteAddress, err := util.SanitizeURL(addr)
	if err != nil {
		return nil, err
	}
	if err := repo.LoadOwner(ctx); err != nil {
		return nil, err
	}
	useOwnerSSHKey, err := repo_service.UseOwnerSSHKey(ctx, doer, repo.Owner, addr)
	if err != nil {
		return nil, err
	}
	m := &repo_model.PushMirror{
		RepoID:         repo.ID,
		Repo:           repo,
		RemoteName:     "remote_mirror_" + util.CryptoRandomString(10),
		Interval:       interval,
		SyncOnCommit:   syncOnCommit,
		RemoteAddress:  remoteAddress,
		UseOwnerSSHKey: useOwnerSSHKey,
	}
	if err := db.Insert(ctx, m); err != nil {
		return nil, err
	}
	if err := addPushMirrorRemote(ctx, m, addr); err != nil {
		return nil, err
	}
	audit.Record(ctx, audit_model.RepositoryMirrorPushAdd, repo, "mirror_id", m.ID, "remote_address", m.RemoteAddress)
	return m, nil
}

func addPushMirrorRemote(ctx context.Context, m *repo_model.PushMirror, addr string) (retErr error) {
	defer func() {
		if retErr != nil {
			if err := repo_model.DeleteRepoPushMirrorByID(ctx, m.RepoID, m.ID); err != nil {
				log.Error("DeletePushMirrorByID %v", err)
			}
		}
	}()
	addRemoteAndConfig := func(storageRepo git.RepositoryFacade, addr string) error {
		if err := git.ManagedRemoteAdd(ctx, storageRepo, m.RemoteName, addr, git.RemoteOptionMirrorPush); err != nil {
			return err
		}
		if err := git.ManagedConfigAdd(ctx, storageRepo, "remote."+m.RemoteName+".push", "+refs/heads/*:refs/heads/*"); err != nil {
			return err
		}
		return git.ManagedConfigAdd(ctx, storageRepo, "remote."+m.RemoteName+".push", "+refs/tags/*:refs/tags/*")
	}

	if err := addRemoteAndConfig(m.Repo.CodeStorageRepo(), addr); err != nil {
		return err
	}

	if repo_service.HasWiki(ctx, m.Repo) {
		envs, cleanup, err := repo_service.ManagedSSHEnv(ctx, m.Repo, m.UseOwnerSSHKey, addr)
		if err != nil {
			return err
		}
		defer cleanup()
		wikiRemoteURL := repository.WikiRemoteURL(ctx, addr, envs)
		if len(wikiRemoteURL) > 0 {
			if err := addRemoteAndConfig(m.Repo.WikiStorageRepo(), wikiRemoteURL); err != nil {
				return err
			}
		}
	}

	return nil
}

// RemovePushMirrorRemote removes the push mirror remote.
func RemovePushMirrorRemote(ctx context.Context, m *repo_model.PushMirror) error {
	_ = m.GetRepository(ctx)
	if err := git.ManagedRemoteRemove(ctx, m.Repo, m.RemoteName); err != nil && !git.IsRemoteNotExistError(err) {
		return err
	}

	if repo_service.HasWiki(ctx, m.Repo) {
		if err := git.ManagedRemoteRemove(ctx, m.Repo.WikiStorageRepo(), m.RemoteName); err != nil {
			// The wiki remote may not exist
			log.Warn("Wiki Remote[%d] could not be removed: %v", m.ID, err)
		}
	}

	return nil
}

// DeleteRepoPushMirrorByID removes the push mirror's git remotes, deletes the push mirror record
// and records the audit event. The web UI and the API share it.
func DeleteRepoPushMirrorByID(ctx context.Context, repoID, pushMirrorID int64) error {
	pushMirror, err := repo_model.GetPushMirrorByRepoID(ctx, repoID, pushMirrorID)
	if err != nil {
		return err
	}
	if err := RemovePushMirrorRemote(ctx, pushMirror); err != nil {
		return fmt.Errorf("RemovePushMirrorRemote: %w", err)
	}

	if err := repo_model.DeleteRepoPushMirrorByID(ctx, pushMirror.RepoID, pushMirror.ID); err != nil {
		return fmt.Errorf("DeletePushMirrors: %w", err)
	}

	audit.Record(ctx, audit_model.RepositoryMirrorPushRemove, pushMirror.GetRepository(ctx), "mirror_id", pushMirror.ID, "remote_address", pushMirror.RemoteAddress)
	return nil
}

func lockPushMirrorSync(ctx context.Context, mirrorID int64) (globallock.ReleaseFunc, error) {
	key := fmt.Sprintf("push_mirror_sync_%d", mirrorID)
	release, err := globallock.Lock(ctx, key)
	for err != nil && ctx.Err() == nil { // the redis locker gives up after seconds
		release, err = globallock.Lock(ctx, key)
	}
	return release, err
}

// syncQueuedPushMirror lets one queued sync per mirror wait, the others skip as the waiter reads their refs
func syncQueuedPushMirror(ctx context.Context, mirrorID int64) {
	locked, releaseWait, err := globallock.TryLock(ctx, fmt.Sprintf("push_mirror_wait_%d", mirrorID))
	defer releaseWait()
	if err != nil {
		log.Error("globallock.TryLock(): %v", err)
		return
	}
	if !locked {
		return
	}
	release, err := lockPushMirrorSync(ctx, mirrorID)
	releaseWait()
	defer release()
	if err == nil {
		syncPushMirror(ctx, mirrorID)
	}
}

// SyncPushMirror waits for a running sync of the push mirror, then syncs it and schedules the next run.
func SyncPushMirror(ctx context.Context, mirrorID int64) bool {
	release, err := lockPushMirrorSync(ctx, mirrorID)
	defer release()
	return err == nil && syncPushMirror(ctx, mirrorID)
}

func syncPushMirror(ctx context.Context, mirrorID int64) bool {
	log.Trace("SyncPushMirror [mirror: %d]", mirrorID)
	defer func() {
		err := recover()
		if err == nil {
			return
		}
		// There was a panic whilst syncPushMirror...
		log.Error("PANIC whilst syncPushMirror[%d] Panic: %v\nStacktrace: %s", mirrorID, err, log.Stack(2))
	}()

	// TODO: Handle "!exist" better
	m, exist, err := db.GetByID[repo_model.PushMirror](ctx, mirrorID)
	if err != nil || !exist {
		log.Error("GetPushMirrorByID [%d]: %v", mirrorID, err)
		return false
	}

	_ = m.GetRepository(ctx)

	m.LastError = ""

	ctx, _, finished := process.GetManager().AddContext(ctx, fmt.Sprintf("Syncing PushMirror %s/%s to %s", m.Repo.OwnerName, m.Repo.Name, m.RemoteName))
	defer finished()

	log.Trace("SyncPushMirror [mirror: %d][repo: %-v]: Running Sync", m.ID, m.Repo)
	err = runPushSync(ctx, m)
	if err != nil {
		err = util.SanitizeErrorCredentialURLs(err)
		log.Error("SyncPushMirror [mirror: %d][repo: %-v]: %v", m.ID, m.Repo, err)
		m.LastError = stripExitStatus().ReplaceAllLiteralString(err.Error(), "")
	}

	m.LastUpdateUnix = timeutil.TimeStampNow()

	if err := repo_model.UpdatePushMirrorSyncStatus(ctx, m); err != nil {
		log.Error("UpdatePushMirrorSyncStatus [%d]: %v", m.ID, err)
		return false
	}

	log.Trace("SyncPushMirror [mirror: %d][repo: %-v]: Finished", m.ID, m.Repo)

	return err == nil
}

func runPushSync(ctx context.Context, m *repo_model.PushMirror) error {
	timeout := time.Duration(setting.Git.Timeout.Mirror) * time.Second

	performPush := func(storageRepo gitrepo.RepositoryFacade, excludeRefs []string) error {
		remoteURL, err := git.ParseRemoteAddressURL(ctx, storageRepo, m.RemoteName)
		if err != nil {
			return fmt.Errorf("ParseRemoteAddressURL failed: %w", err)
		}
		// re-validate every sync, the allow/block lists may have changed since the mirror was added
		switch remoteURL.URL.Scheme {
		case "http", "https", "git", "ssh":
			if err := migrations.IsMigrateURLAllowed(remoteURL.String(), nil); err != nil {
				return fmt.Errorf("remote address is not allowed: %w", err)
			}
		}

		if setting.LFS.StartServer && remoteURL.Scheme != "ssh" { // an SSH remote's derived HTTPS LFS endpoint has no credentials to upload with
			log.Trace("SyncMirrors [repo: %-v]: syncing LFS objects...", m.Repo)

			gitRepo, err := git.OpenRepository(ctx, storageRepo)
			if err != nil {
				return fmt.Errorf("OpenRepository failed: %w", err)
			}
			defer gitRepo.Close()

			lfsClient, err := lfs.NewClientFromEndpoint(remoteURL.String(), "", migrations.NewMigrationHTTPTransport())
			if err != nil {
				return fmt.Errorf("NewClientFromEndpoint failed: %w", err)
			}
			if err := pushAllLFSObjects(ctx, m.RepoID, gitRepo, lfsClient); err != nil {
				return fmt.Errorf("pushAllLFSObjects failed: %w", err)
			}
		}

		log.Trace("Pushing mirror %d repo %s to remote %s", m.ID, storageRepo.LogString(), m.RemoteName)

		envs, cleanup, err := repo_service.ManagedSSHEnv(ctx, m.Repo, m.UseOwnerSSHKey, remoteURL.String())
		if err != nil {
			return fmt.Errorf("managed SSH key: %w", err)
		}
		defer cleanup()

		if err := git.Push(ctx, storageRepo, git.PushOptions{
			Remote:        m.RemoteName,
			Force:         true,
			Mirror:        true,
			MirrorExclude: excludeRefs,
			Timeout:       timeout,
			Env:           envs,
		}); err != nil {
			return fmt.Errorf("PushToExternal failed: %w", err)
		}

		return nil
	}

	queueRefs, err := pull_model.GetMergeQueueGroupRefs(ctx, m.Repo.ID)
	if err != nil {
		return fmt.Errorf("GetMergeQueueGroupRefs failed: %w", err)
	}
	if err := performPush(m.Repo.CodeStorageRepo(), queueRefs); err != nil {
		return fmt.Errorf("performPush(code) failed: %w", err)
	}

	if repo_service.HasWiki(ctx, m.Repo) {
		err := performPush(m.Repo.WikiStorageRepo(), nil)
		if err != nil && !errors.Is(err, util.ErrNotExist) {
			return fmt.Errorf("performPush(wiki) failed: %w", err)
		}
	}

	return nil
}

func pushAllLFSObjects(ctx context.Context, repoID int64, gitRepo *git.Repository, lfsClient lfs.Client) error {
	ctx, cancel := context.WithCancel(ctx) // stops the pointer scan on an early return
	defer cancel()
	contentStore := lfs.NewContentStore()

	pointerChan := make(chan lfs.PointerBlob)
	errChan := make(chan error, 1)
	go func() {
		errChan <- lfs.SearchPointerBlobs(ctx, gitRepo, pointerChan)
	}()

	uploadObjects := func(pointers []lfs.Pointer) error {
		err := lfsClient.Upload(ctx, pointers, func(p lfs.Pointer, objectError error) (io.ReadCloser, error) {
			if objectError != nil {
				return nil, objectError
			}

			content, err := contentStore.Get(p)
			if err != nil {
				log.Error("Error reading LFS object %v: %v", p, err)
			}
			return content, err
		})
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
			}
		}
		return err
	}

	var batch []lfs.Pointer
	for pointerBlob := range pointerChan {
		// the content store is shared by all repositories, only push the objects of this one
		if _, err := git_model.GetLFSMetaObjectByOid(ctx, repoID, pointerBlob.Oid); err != nil {
			if errors.Is(err, git_model.ErrLFSObjectNotExist) {
				continue
			}
			return err
		}

		exists, err := contentStore.Exists(pointerBlob.Pointer)
		if err != nil {
			log.Error("Error checking if LFS object %v exists: %v", pointerBlob.Pointer, err)
			return err
		}
		if !exists {
			log.Trace("Skipping missing LFS object %v", pointerBlob.Pointer)
			continue
		}

		batch = append(batch, pointerBlob.Pointer)
		if len(batch) >= lfsClient.BatchSize() {
			if err := uploadObjects(batch); err != nil {
				return err
			}
			batch = nil
		}
	}
	if len(batch) > 0 {
		if err := uploadObjects(batch); err != nil {
			return err
		}
	}

	err := <-errChan
	if err != nil {
		log.Error("Error enumerating LFS objects for repository: %v", err)
	}

	return err
}

func syncPushMirrorWithSyncOnCommit(ctx context.Context, repoID int64) {
	pushMirrors, err := repo_model.GetPushMirrorsSyncedOnCommit(ctx, repoID)
	if err != nil {
		log.Error("repo_model.GetPushMirrorsSyncedOnCommit failed: %v", err)
		return
	}

	for _, mirror := range pushMirrors {
		AddPushMirrorToQueue(mirror.ID)
	}
}
