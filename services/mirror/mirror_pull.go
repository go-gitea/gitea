// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mirror

import (
	"context"
	"fmt"
	"strings"
	"time"

	audit_model "gitea.dev/models/audit"
	repo_model "gitea.dev/models/repo"
	system_model "gitea.dev/models/system"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	giturl "gitea.dev/modules/git/url"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/lfs"
	"gitea.dev/modules/log"
	"gitea.dev/modules/process"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	"gitea.dev/services/migrations"
	notify_service "gitea.dev/services/notify"
	repo_service "gitea.dev/services/repository"
)

// UpdateAddress writes new address to Git repository and database
func UpdateAddress(ctx context.Context, doer *user_model.User, m *repo_model.Mirror, addr string) error {
	u, err := giturl.ParseGitURL(addr)
	if err != nil {
		return fmt.Errorf("invalid addr: %v", err)
	}
	util.RemoveURLCredentials(u.URL)

	remoteName := m.GetRemoteName()
	repo := m.GetRepository(ctx)

	// a key binds to the address it was chosen for, only through a doer who may use it and never under a running sync
	oldURL, err := git.ParseRemoteAddressURL(ctx, repo, remoteName)
	if err == nil {
		util.RemoveURLCredentials(oldURL.URL)
	}
	if err != nil || oldURL.String() != u.String() || u.Scheme == "ssh" && !m.UseOwnerSSHKey {
		releaser, err := globallock.Lock(ctx, getRepoPullMirrorLockKey(m.RepoID))
		if err != nil {
			return err
		}
		defer releaser()
		if err := repo.LoadOwner(ctx); err != nil {
			return err
		}
		if m.UseOwnerSSHKey, err = repo_service.UseOwnerSSHKey(ctx, doer, repo.Owner, addr); err != nil {
			return err
		}
		if err := repo_model.UpdateMirrorUseOwnerSSHKey(ctx, m); err != nil {
			return err
		}
	}

	// Remove old remote
	err = git.ManagedRemoteRemove(ctx, repo, remoteName)
	if err != nil && !git.IsRemoteNotExistError(err) {
		return err
	}

	err = git.ManagedRemoteAdd(ctx, repo, remoteName, addr, git.RemoteOptionMirrorFetch)
	if err != nil {
		return err
	}

	if repo_service.HasWiki(ctx, m.Repo) {
		envs, cleanup, err := repo_service.ManagedSSHEnv(ctx, repo, m.UseOwnerSSHKey, addr)
		if err != nil {
			return err
		}
		defer cleanup()
		wikiRemotePath := repo_module.WikiRemoteURL(ctx, addr, envs)
		// Remove old remote of wiki
		err = git.ManagedRemoteRemove(ctx, repo.WikiStorageRepo(), remoteName)
		if err != nil && !git.IsRemoteNotExistError(err) {
			return err
		}

		err = git.ManagedRemoteAdd(ctx, repo.WikiStorageRepo(), remoteName, wikiRemotePath, git.RemoteOptionMirrorFetch)
		if err != nil {
			return err
		}
	}

	remoteAddress := u.String()
	if remoteAddress == m.RemoteAddress { // A credential change must preserve a distinct migration source URL.
		return nil
	}
	oldOriginalURL := m.Repo.OriginalURL
	m.Repo.OriginalURL = remoteAddress
	if err := repo_model.UpdateRepositoryColsNoAutoTime(ctx, m.Repo, "original_url"); err != nil {
		return err
	}
	if m.Repo.OriginalURL != oldOriginalURL {
		audit.Record(ctx, audit_model.RepositoryMirrorPullUpdate, m.Repo, "remote_address", m.Repo.OriginalURL)
	}
	return nil
}

func pruneBrokenReferences(ctx context.Context, m *repo_model.Mirror, repoLogName string, gitRepo git.RepositoryFacade, timeout time.Duration, envs []string) error {
	stdout, _, pruneErr := gitcmd.NewCommand("remote", "prune").AddDynamicArguments(m.GetRemoteName()).WithTimeout(timeout).WithEnv(envs).WithRepo(gitRepo).RunStdString(ctx)
	if pruneErr != nil {
		// sanitize the output, since it may contain the remote address, which may contain a password
		stderrMessage := util.SanitizeCredentialURLs(pruneErr.Stderr())
		stdoutMessage := util.SanitizeCredentialURLs(stdout)

		log.Error("Failed to prune mirror repository %s references:\nStdout: %s\nStderr: %s\nErr: %v", repoLogName, stdoutMessage, stderrMessage, pruneErr)
		desc := fmt.Sprintf("Failed to prune mirror repository (%s) references: %s", repoLogName, stderrMessage)
		if err := system_model.CreateRepositoryNotice(desc); err != nil {
			log.Error("CreateRepositoryNotice: %v", err)
		}
	}
	return pruneErr
}

// checkRecoverableSyncError takes an error message from a git fetch command and returns false if it should be a fatal/blocking error
func checkRecoverableSyncError(stderrMessage string) bool {
	switch {
	case strings.Contains(stderrMessage, "unable to resolve reference") && strings.Contains(stderrMessage, "reference broken"):
		return true
	case strings.Contains(stderrMessage, "remote error") && strings.Contains(stderrMessage, "not our ref"):
		return true
	case strings.Contains(stderrMessage, "cannot lock ref") && strings.Contains(stderrMessage, "but expected"):
		return true
	case strings.Contains(stderrMessage, "cannot lock ref") && strings.Contains(stderrMessage, "unable to resolve reference"):
		return true
	case strings.Contains(stderrMessage, "Unable to create") && strings.Contains(stderrMessage, ".lock"):
		return true
	default:
		return false
	}
}

// runSync returns true if sync finished without error.
func runSync(ctx context.Context, m *repo_model.Mirror) ([]*repo_module.SyncResult, bool) {
	log.Trace("SyncMirrors [repo: %-v]: running git remote update...", m.Repo)

	remoteURL, remoteErr := git.ParseRemoteAddressURL(ctx, m.Repo, m.GetRemoteName())
	if remoteErr != nil {
		log.Error("SyncMirrors [repo: %-v]: GetRemoteURL Error %v", m.Repo, remoteErr)
		return nil, false
	}
	// re-validate on every sync: the host may now resolve to an internal IP (rebinding) or the
	// allow/block list may have changed. file is skipped (no network access).
	switch remoteURL.URL.Scheme {
	case "http", "https", "git", "ssh":
		if allowErr := migrations.IsMigrateURLAllowed(remoteURL.String(), m.Repo.MustOwner(ctx)); allowErr != nil {
			log.Error("SyncMirrors [repo: %-v]: remote URL is not allowed: %v", m.Repo, allowErr)
			return nil, false
		}
	}
	timeout := time.Duration(setting.Git.Timeout.Mirror) * time.Second

	envs, cleanup, sshErr := repo_service.ManagedSSHEnv(ctx, m.Repo, m.UseOwnerSSHKey, remoteURL.String())
	if sshErr != nil {
		log.Error("SyncMirrors [repo: %-v]: managed SSH key: %v", m.Repo, sshErr)
		return nil, false
	}
	defer cleanup()

	// use fetch but not remote update because git fetch support --tags but remote update doesn't
	cmdFetch := func() *gitcmd.Command {
		cmd := gitcmd.NewCommand("fetch", "--tags")
		if m.EnablePrune {
			cmd.AddArguments("--prune")
		}
		return cmd.AddDynamicArguments(m.GetRemoteName()).WithTimeout(timeout).WithEnv(envs)
	}

	var err error
	fetchStdout, fetchStderr, err := cmdFetch().WithRepo(m.Repo).RunStdString(ctx)
	if err != nil {
		// sanitize the output, since it may contain the remote address, which may contain a password
		stderrMessage := util.SanitizeCredentialURLs(fetchStderr)
		stdoutMessage := util.SanitizeCredentialURLs(fetchStdout)

		// Now check if the error is a resolve reference due to broken reference
		if checkRecoverableSyncError(fetchStderr) {
			log.Warn("SyncMirrors [repo: %-v]: failed to update mirror repository due to broken references:\nStdout: %s\nStderr: %s\nErr: %v\nAttempting Prune", m.Repo, stdoutMessage, stderrMessage, err)
			err = nil
			// Attempt prune
			pruneErr := pruneBrokenReferences(ctx, m, m.Repo.FullName(), m.Repo.CodeStorageRepo(), timeout, envs)
			if pruneErr == nil {
				// Successful prune - reattempt mirror
				fetchStdout, fetchStderr, err = cmdFetch().WithRepo(m.Repo).RunStdString(ctx)
				if err != nil {
					// sanitize the output, since it may contain the remote address, which may contain a password
					stderrMessage = util.SanitizeCredentialURLs(fetchStderr)
					stdoutMessage = util.SanitizeCredentialURLs(fetchStdout)
				}
			}
		}

		// If there is still an error (or there always was an error)
		if err != nil {
			log.Error("SyncMirrors [repo: %-v]: failed to update mirror repository:\nStdout: %s\nStderr: %s\nErr: %v", m.Repo, stdoutMessage, stderrMessage, err)
			desc := fmt.Sprintf("Failed to update mirror repository (%s): %s", m.Repo.FullName(), stderrMessage)
			if err := system_model.CreateRepositoryNotice(desc); err != nil {
				log.Error("CreateRepositoryNotice: %v", err)
			}
			return nil, false
		}
	}
	if err := git.WriteCommitGraph(ctx, m.Repo); err != nil {
		log.Error("SyncMirrors [repo: %-v]: %v", m.Repo, err)
	}

	gitRepo, err := git.OpenRepository(ctx, m.Repo)
	if err != nil {
		log.Error("SyncMirrors [repo: %-v]: failed to OpenRepository: %v", m.Repo, err)
		return nil, false
	}

	if m.LFS && setting.LFS.StartServer {
		log.Trace("SyncMirrors [repo: %-v]: syncing LFS objects...", m.Repo)
		lfsClient, err := lfs.NewClientFromEndpoint(remoteURL.String(), m.LFSEndpoint, migrations.NewMigrationHTTPTransport())
		if err != nil {
			log.Error("SyncMirrors [repo: %-v]: failed to initialize LFS client: %v", m.Repo.FullName(), err)
		} else if err = repo_module.StoreMissingLfsObjectsInRepository(ctx, m.Repo, gitRepo, lfsClient); err != nil {
			log.Error("SyncMirrors [repo: %-v]: failed to synchronize LFS objects for repository: %v", m.Repo.FullName(), err)
		}
	}

	log.Trace("SyncMirrors [repo: %-v]: syncing branches...", m.Repo)
	_, results, err := repo_module.SyncRepoBranchesWithRepo(ctx, m.Repo, gitRepo, 0)
	if err != nil {
		log.Error("SyncMirrors [repo: %-v]: failed to synchronize branches: %v", m.Repo, err)
	}

	log.Trace("SyncMirrors [repo: %-v]: syncing releases with tags...", m.Repo)
	tagResults, err := repo_module.SyncReleasesWithTags(ctx, m.Repo, gitRepo)
	if err != nil {
		log.Error("SyncMirrors [repo: %-v]: failed to synchronize tags to releases: %v", m.Repo, err)
	}
	results = append(results, tagResults...)
	gitRepo.Close()

	log.Trace("SyncMirrors [repo: %-v]: updating size of repository", m.Repo)
	if err := repo_module.UpdateRepoSize(ctx, m.Repo); err != nil {
		log.Error("SyncMirrors [repo: %-v]: failed to update size for mirror repository: %v", m.Repo.FullName(), err)
	}

	cmdRemoteUpdatePrune := func() *gitcmd.Command {
		return gitcmd.NewCommand("remote", "update", "--prune").AddDynamicArguments(m.GetRemoteName()).WithTimeout(timeout).WithEnv(envs)
	}

	if repo_service.HasWiki(ctx, m.Repo) {
		log.Trace("SyncMirrors [repo: %-v Wiki]: running git remote update...", m.Repo)
		// the result of "git remote update" is in stderr
		stdout, stderr, err := cmdRemoteUpdatePrune().WithRepo(m.Repo.WikiStorageRepo()).RunStdString(ctx)
		if err != nil {
			// sanitize the output, since it may contain the remote address, which may contain a password
			stderrMessage := util.SanitizeCredentialURLs(stderr)
			stdoutMessage := util.SanitizeCredentialURLs(stdout)

			// Now check if the error is a resolve reference due to broken reference
			if checkRecoverableSyncError(stderrMessage) {
				log.Warn("SyncMirrors [repo: %-v Wiki]: failed to update mirror wiki repository due to broken references:\nStdout: %s\nStderr: %s\nErr: %v\nAttempting Prune", m.Repo, stdoutMessage, stderrMessage, err)
				err = nil

				// Attempt prune
				pruneErr := pruneBrokenReferences(ctx, m, m.Repo.FullName()+".wiki", m.Repo.WikiStorageRepo(), timeout, envs)
				if pruneErr == nil {
					// Successful prune - reattempt mirror
					stdout, stderr, err = cmdRemoteUpdatePrune().WithRepo(m.Repo.WikiStorageRepo()).RunStdString(ctx)
					if err != nil {
						stderrMessage = util.SanitizeCredentialURLs(stderr)
						stdoutMessage = util.SanitizeCredentialURLs(stdout)
					}
				}
			}

			// If there is still an error (or there always was an error)
			if err != nil {
				log.Error("SyncMirrors [repo: %-v Wiki]: failed to update mirror repository wiki:\nStdout: %s\nStderr: %s\nErr: %v", m.Repo, stdoutMessage, stderrMessage, err)
				desc := fmt.Sprintf("Failed to update mirror repository wiki (%s): %s", m.Repo.FullName(), stderrMessage)
				if err := system_model.CreateRepositoryNotice(desc); err != nil {
					log.Error("CreateRepositoryNotice: %v", err)
				}
				return nil, false
			}

			if err := git.WriteCommitGraph(ctx, m.Repo.WikiStorageRepo()); err != nil {
				log.Error("SyncMirrors [repo: %-v]: %v", m.Repo, err)
			}
		}
		log.Trace("SyncMirrors [repo: %-v Wiki]: git remote update complete", m.Repo)
	}

	m.UpdatedUnix = timeutil.TimeStampNow()
	return results, true
}

func getRepoPullMirrorLockKey(repoID int64) string {
	return fmt.Sprintf("repo_pull_mirror_%d", repoID)
}

// SyncPullMirror starts the sync of the pull mirror and schedules the next run.
func SyncPullMirror(ctx context.Context, repoID int64) bool {
	log.Trace("SyncMirrors [repo_id: %v]", repoID)
	defer func() {
		err := recover()
		if err != nil {
			setting.PanicInDevOrTesting("PANIC when SyncMirrors[repo_id: %d]: %v", repoID, err)
		}
	}()

	locked, releaser, err := globallock.TryLock(ctx, getRepoPullMirrorLockKey(repoID))
	if err != nil {
		log.Error("globallock.TryLock(): %v", err)
		return false
	}
	defer releaser()
	if !locked {
		log.Trace("SyncMirrors [repo_id: %v]: already syncing, skipping", repoID)
		return false
	}

	m, err := repo_model.GetMirrorByRepoID(ctx, repoID)
	if err != nil {
		log.Error("SyncMirrors [repo_id: %v]: unable to GetMirrorByRepoID: %v", repoID, err)
		return false
	}
	m.GetRepository(ctx) // force load repository of mirror

	ctx, _, finished := process.GetManager().AddContext(ctx, fmt.Sprintf("Syncing Mirror %s/%s", m.Repo.OwnerName, m.Repo.Name))
	defer finished()

	log.Trace("SyncMirrors [repo: %-v]: Running Sync", m.Repo)
	results, ok := runSync(ctx, m)
	if !ok {
		if err = repo_model.TouchMirror(ctx, m); err != nil {
			log.Error("SyncMirrors [repo: %-v]: failed to TouchMirror: %v", m.Repo, err)
		}
		return false
	}

	log.Trace("SyncMirrors [repo: %-v]: Scheduling next update", m.Repo)
	m.ScheduleNextUpdate()
	m.LastSyncUnix = m.UpdatedUnix
	if err = repo_model.UpdateMirrorSyncStatus(ctx, m); err != nil {
		log.Error("SyncMirrors [repo: %-v]: failed to UpdateMirrorSyncStatus with next update date: %v", m.Repo, err)
		return false
	}

	gitRepo, err := git.OpenRepository(ctx, m.Repo)
	if err != nil {
		log.Error("SyncMirrors [repo: %-v]: unable to OpenRepository: %v", m.Repo, err)
		return false
	}
	defer gitRepo.Close()

	log.Trace("SyncMirrors [repo: %-v]: %d branches updated", m.Repo, len(results))
	if len(results) > 0 {
		if ok := checkAndUpdateEmptyRepository(ctx, m, results); !ok {
			log.Error("SyncMirrors [repo: %-v]: checkAndUpdateEmptyRepository: %v", m.Repo, err)
			return false
		}
		// upstream may have renamed its default branch; the mirror sync lock is held, and mirrors take no pushes
		if err := repo_service.SyncDefaultBranch(ctx, m.Repo, gitRepo); err != nil {
			log.Error("SyncMirrors [repo: %-v]: SyncDefaultBranch: %v", m.Repo, err)
		}
	}
	if err := syncDefaultBranch(ctx, m); err != nil {
		log.Error("SyncMirrors [repo: %-v]: failed to sync default branch: %s", m.Repo, util.SanitizeCredentialURLs(err.Error()))
		return false
	}

	for _, result := range results {
		// Discard GitHub pull requests, i.e. refs/pull/*
		if result.RefName.IsPull() {
			continue
		}

		// Create reference
		if result.OldCommitID == "" {
			commitID, err := gitRepo.GetRefCommitID(ctx, result.RefName.String())
			if err != nil {
				log.Error("SyncMirrors [repo: %-v]: unable to GetRefCommitID [ref_name: %s]: %v", m.Repo, result.RefName, err)
				continue
			}
			objectFormat := git.ObjectFormatFromName(m.Repo.ObjectFormatName)
			notify_service.SyncPushCommits(ctx, m.Repo.MustOwner(ctx), m.Repo, &repo_module.PushUpdateOptions{
				RefFullName: result.RefName,
				OldCommitID: objectFormat.EmptyObjectID().String(),
				NewCommitID: commitID,
			}, repo_module.NewPushCommits())
			notify_service.SyncCreateRef(ctx, m.Repo.MustOwner(ctx), m.Repo, result.RefName, commitID)
			continue
		}

		// Delete reference
		if result.NewCommitID == "" {
			notify_service.SyncDeleteRef(ctx, m.Repo.MustOwner(ctx), m.Repo, result.RefName)
			continue
		}

		oldCommitID, newCommitID := result.OldCommitID, result.NewCommitID
		commits, err := gitRepo.CommitsBetween(ctx, newCommitID, oldCommitID, setting.UI.FeedMaxCommitNum)
		if err != nil {
			log.Error("SyncMirrors [repo: %-v]: unable to get CommitsBetween [new_commit_id: %s, old_commit_id: %s]: %v", m.Repo, newCommitID, oldCommitID, err)
			continue
		}
		theCommits := repo_module.GitToPushCommits(commits)

		newCommit, err := gitRepo.GetCommit(ctx, newCommitID.String())
		if err != nil {
			log.Error("SyncMirrors [repo: %-v]: unable to get commit %s: %v", m.Repo, newCommitID, err)
			continue
		}

		theCommits.HeadCommit = repo_module.CommitToPushCommit(newCommit)
		theCommits.CompareURL = m.Repo.ComposeCompareURL(oldCommitID.String(), newCommitID.String())

		notify_service.SyncPushCommits(ctx, m.Repo.MustOwner(ctx), m.Repo, &repo_module.PushUpdateOptions{
			RefFullName: result.RefName,
			OldCommitID: oldCommitID.String(),
			NewCommitID: newCommitID.String(),
		}, theCommits)
	}
	log.Trace("SyncMirrors [repo: %-v]: done notifying updated branches/tags", m.Repo)

	if len(results) > 0 {
		if err = repo_model.UpdateRepositoryUpdatedTime(ctx, m.RepoID, m.LastSyncUnix.AsTime()); err != nil {
			log.Error("SyncMirrors [repo: %-v]: unable to update repository 'updated_unix': %v", m.Repo, err)
			return false
		}
	}

	// Update License
	if err = repo_service.AddRepoToLicenseUpdaterQueue(&repo_service.LicenseUpdaterOptions{
		RepoID: m.Repo.ID,
	}); err != nil {
		log.Error("SyncMirrors [repo: %-v]: unable to add repo to license updater queue: %v", m.Repo, err)
		return false
	}

	log.Trace("SyncMirrors [repo: %-v]: Successfully updated", m.Repo)

	return true
}

func syncDefaultBranch(ctx context.Context, m *repo_model.Mirror) error {
	stdout, _, err := gitcmd.NewCommand("ls-remote", "--symref").
		AddDynamicArguments(m.GetRemoteName(), "HEAD").
		WithTimeout(time.Duration(setting.Git.Timeout.Mirror) * time.Second).
		WithRepo(m.Repo).RunStdString(ctx)
	if err != nil {
		return fmt.Errorf("syncDefaultBranch: %w", err)
	}
	for line := range strings.SplitSeq(stdout, "\n") {
		ref, target, ok := strings.Cut(line, "\t")
		if !ok || target != "HEAD" {
			continue
		}
		branch, ok := strings.CutPrefix(ref, "ref: "+git.BranchPrefix)
		if !ok || !git.IsBranchExist(ctx, m.Repo, branch) {
			continue
		}
		return repo_service.SetRepoDefaultBranch(ctx, m.Repo, branch)
	}
	return nil
}

func checkAndUpdateEmptyRepository(ctx context.Context, m *repo_model.Mirror, results []*repo_module.SyncResult) bool {
	if !m.Repo.IsEmpty {
		return true
	}

	hasDefault := false
	hasMaster := false
	hasMain := false
	defaultBranchName := m.Repo.DefaultBranch
	if len(defaultBranchName) == 0 {
		defaultBranchName = setting.Repository.DefaultBranch
	}
	firstName := ""
	for _, result := range results {
		if !result.RefName.IsBranch() {
			continue
		}

		name := result.RefName.BranchName()
		if len(firstName) == 0 {
			firstName = name
		}

		hasDefault = hasDefault || name == defaultBranchName
		hasMaster = hasMaster || name == "master"
		hasMain = hasMain || name == "main"
	}

	if len(firstName) > 0 {
		if hasDefault {
			m.Repo.DefaultBranch = defaultBranchName
		} else if hasMaster {
			m.Repo.DefaultBranch = "master"
		} else if hasMain {
			m.Repo.DefaultBranch = "main"
		} else {
			m.Repo.DefaultBranch = firstName
		}
		// Update the git repository default branch
		if err := git.SetDefaultBranch(ctx, m.Repo, m.Repo.DefaultBranch); err != nil {
			log.Error("Failed to update default branch of underlying git repository %-v. Error: %v", m.Repo, err)
			return false
		}
		m.Repo.IsEmpty = false
		// Update the is empty and default_branch columns
		if err := repo_model.UpdateRepositoryColsWithAutoTime(ctx, m.Repo, "default_branch", "is_empty"); err != nil {
			log.Error("Failed to update default branch of repository %-v. Error: %v", m.Repo, err)
			desc := fmt.Sprintf("Failed to update default branch of repository (%s): %v", m.Repo.FullName(), err)
			if err = system_model.CreateRepositoryNotice(desc); err != nil {
				log.Error("CreateRepositoryNotice: %v", err)
			}
			return false
		}
	}
	return true
}
