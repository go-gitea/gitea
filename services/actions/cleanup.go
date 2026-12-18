// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"uuid"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	actions_module "gitea.dev/modules/actions"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/timeutil"

	"xorm.io/builder"
)

// Cleanup removes expired actions logs, data, artifacts and used ephemeral runners
func Cleanup(ctx context.Context) error {
	// clean up expired artifacts
	if err := CleanupArtifacts(ctx); err != nil {
		return fmt.Errorf("cleanup artifacts: %w", err)
	}

	// clean up old logs
	if err := CleanupExpiredLogs(ctx); err != nil {
		return fmt.Errorf("cleanup logs: %w", err)
	}

	// clean up old ephemeral runners
	if err := CleanupEphemeralRunners(ctx); err != nil {
		return fmt.Errorf("cleanup old ephemeral runners: %w", err)
	}

	return nil
}

// CleanupArtifacts removes expired add need-deleted artifacts and set records expired status
func CleanupArtifacts(taskCtx context.Context) error {
	if err := cleanExpiredArtifacts(taskCtx); err != nil {
		return err
	}
	if err := cleanNeedDeleteArtifacts(taskCtx); err != nil {
		return err
	}
	cutoff := time.Now().Add(-2 * time.Hour)
	if err := cleanObsoleteArtifactUploadGenerations(taskCtx, storage.ActionsArtifacts, cutoff); err != nil {
		return err
	}
	return cleanArtifactPublicationMarkers(taskCtx, storage.ActionsArtifacts, cutoff)
}

// Recover only candidates whose source generation can no longer publish.
// A live generation is never collected merely because its marker is old.
// Shared storage deployments must use the shared global locker.
func cleanArtifactPublicationMarkers(ctx context.Context, st storage.ObjectStorage, cutoff time.Time) error {
	if err := cleanArtifactPublicationMarkersForSource(ctx, st, cutoff, actions_model.ArtifactPublicationMarkerPrefix, actions_model.ArtifactPublicationObjectPrefix, actions_model.ArtifactUploadGenerationPrefix, ""); err != nil {
		return err
	}
	return cleanArtifactPublicationMarkersForSource(ctx, st, cutoff, actions_model.ArtifactDirectPublicationMarkerPrefix, actions_model.ArtifactDirectPublicationObjectPrefix, actions_model.ArtifactDirectUploadPrefix, "/artifact.chunk")
}

func cleanArtifactPublicationMarkersForSource(ctx context.Context, st storage.ObjectStorage, cutoff time.Time, markerPrefix, objectPrefix, sourcePrefix, sourceSuffix string) error {
	return st.IterateObjects(markerPrefix, func(marker string, obj storage.Object) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		tail, ok := strings.CutPrefix(marker, markerPrefix)
		if !ok {
			return nil
		}
		parts := strings.Split(tail, "/")
		if len(parts) != 4 {
			return nil
		}
		runID, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || runID <= 0 || strconv.FormatInt(runID, 10) != parts[0] {
			return nil
		}
		artifactID, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || artifactID <= 0 || strconv.FormatInt(artifactID, 10) != parts[1] {
			return nil
		}
		for _, part := range parts[2:] {
			id, err := uuid.Parse(part)
			if err != nil || id.String() != part {
				return nil
			}
		}
		info, err := obj.Stat()
		_ = obj.Close()
		if err != nil {
			return err
		}
		if !info.ModTime().Before(cutoff) {
			return nil
		}
		generation := sourcePrefix + strings.Join(parts[:3], "/") + sourceSuffix
		candidateDir := objectPrefix + tail
		_, err = globallock.TryLockAndDo(ctx, actions_model.ArtifactAppendLockKey(artifactID), func(ctx context.Context) error {
			art, exists, err := db.GetByID[actions_model.ActionArtifact](ctx, artifactID)
			if err != nil {
				return err
			}
			// Never remove a candidate while the old pointer is still publishable.
			if exists && art.StoragePath == generation {
				return nil
			}
			if err := st.IterateObjects(candidateDir, func(p string, obj storage.Object) error {
				_ = obj.Close()
				if err := ctx.Err(); err != nil {
					return err
				}
				name, ok := strings.CutPrefix(p, candidateDir+"/")
				if !ok || strings.Contains(name, "/") {
					return fmt.Errorf("unexpected publication object %q", p)
				}
				if name != "artifact.chunk" {
					suffix, ok := strings.CutPrefix(name, "artifact.chunk.")
					if !ok || !strings.HasSuffix(suffix, ".zst") {
						return fmt.Errorf("unexpected publication object %q", p)
					}
					id, err := uuid.Parse(strings.TrimSuffix(suffix, ".zst"))
					if err != nil || id.String()+".zst" != suffix {
						return fmt.Errorf("unexpected publication object %q", p)
					}
				}
				if exists && art.StoragePath == p {
					return nil
				}
				return st.Delete(p)
			}); err != nil {
				return err
			}
			// A marker remains if cleanup is interrupted or any deletion fails.
			return st.Delete(marker)
		})
		return err
	})
}

// A generation path is never reused. Once its database pointer changes, the
// old generation can no longer be published. Wait longer than the signed URL
// lifetime before collecting its chunks; late writes can be collected next pass.
// Stream the listing and retain at most one generation decision.
func cleanObsoleteArtifactUploadGenerations(ctx context.Context, st storage.ObjectStorage, cutoff time.Time) error {
	if err := cleanObsoleteArtifactUploadObjects(ctx, st, cutoff, actions_model.ArtifactUploadGenerationPrefix, ""); err != nil {
		return err
	}
	return cleanObsoleteArtifactUploadObjects(ctx, st, cutoff, actions_model.ArtifactDirectUploadPrefix, "/artifact.chunk")
}

func cleanObsoleteArtifactUploadObjects(ctx context.Context, st storage.ObjectStorage, cutoff time.Time, sourcePrefix, sourceSuffix string) error {
	var previous string
	var obsolete bool
	return st.IterateObjects(sourcePrefix, func(p string, obj storage.Object) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		tail, ok := strings.CutPrefix(p, sourcePrefix)
		if !ok {
			return nil
		}
		parts := strings.Split(tail, "/")
		if len(parts) != 4 || len(parts[2]) != 36 || parts[3] == "" || (sourceSuffix != "" && "/"+parts[3] != sourceSuffix) {
			return nil
		}
		runID, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || runID <= 0 {
			return nil
		}
		artifactID, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || artifactID <= 0 {
			return nil
		}
		info, err := obj.Stat()
		_ = obj.Close()
		if err != nil {
			return err
		}
		if !info.ModTime().Before(cutoff) {
			return nil
		}
		generation := sourcePrefix + strings.Join(parts[:3], "/") + sourceSuffix
		if generation != previous {
			art, exists, err := db.GetByID[actions_model.ActionArtifact](ctx, artifactID)
			if err != nil {
				return err
			}
			obsolete = !exists || art.StoragePath != generation
			previous = generation
		}
		if obsolete {
			if err := st.Delete(p); err != nil {
				log.Warn("Cannot delete obsolete artifact upload chunk %q: %v", p, err)
			}
		}
		return nil
	})
}

func cleanExpiredArtifacts(taskCtx context.Context) error {
	artifacts, err := actions_model.ListNeedExpiredArtifacts(taskCtx)
	if err != nil {
		return err
	}
	log.Info("Found %d expired Actions artifacts", len(artifacts))
	for _, artifact := range artifacts {
		if err := actions_model.SetArtifactExpired(taskCtx, artifact.ID); err != nil {
			log.Error("Cannot set artifact %d expired: %v", artifact.ID, err)
			continue
		}
		if err := storage.ActionsArtifacts.Delete(artifact.StoragePath); err != nil {
			log.Error("Cannot delete artifact %d: %v", artifact.ID, err)
			// go on
		}
		log.Info("Actions artifact %d is deleted (due to expiration)", artifact.ID)
	}
	return nil
}

// deleteArtifactBatchSize is the batch size of deleting artifacts
const deleteArtifactBatchSize = 100

func cleanNeedDeleteArtifacts(taskCtx context.Context) error {
	for {
		artifacts, err := actions_model.ListPendingDeleteArtifacts(taskCtx, deleteArtifactBatchSize)
		if err != nil {
			return err
		}
		log.Info("Found %d Actions artifacts pending deletion", len(artifacts))
		for _, artifact := range artifacts {
			if err := actions_model.SetArtifactDeleted(taskCtx, artifact.ID); err != nil {
				log.Error("Cannot set artifact %d deleted: %v", artifact.ID, err)
				continue
			}
			if err := storage.ActionsArtifacts.Delete(artifact.StoragePath); err != nil {
				log.Error("Cannot delete artifact %d: %v", artifact.ID, err)
				// go on
			}
			log.Info("Actions artifact %d is deleted (due to pending deletion)", artifact.ID)
		}
		if len(artifacts) < deleteArtifactBatchSize {
			log.Debug("No more Actions artifacts pending deletion")
			break
		}
	}
	return nil
}

const deleteLogBatchSize = 100

func removeTaskLog(ctx context.Context, task *actions_model.ActionTask) {
	if err := actions_module.RemoveLogs(ctx, task.LogInStorage, task.LogFilename); err != nil {
		log.Error("Failed to remove log %s (in storage %v) of task %v: %v", task.LogFilename, task.LogInStorage, task.ID, err)
		// do not return error here, go on
	}
}

// CleanupExpiredLogs removes logs which are older than the configured retention time
func CleanupExpiredLogs(ctx context.Context) error {
	if setting.Actions.LogRetentionDays <= 0 {
		return nil
	}

	olderThan := timeutil.TimeStampNow().AddDuration(-time.Duration(setting.Actions.LogRetentionDays) * 24 * time.Hour)

	count := 0
	for {
		tasks, err := actions_model.FindOldTasksToExpire(ctx, olderThan, deleteLogBatchSize)
		if err != nil {
			return fmt.Errorf("find old tasks: %w", err)
		}
		for _, task := range tasks {
			removeTaskLog(ctx, task)
			task.LogIndexes = nil // clear log indexes since it's a heavy field
			task.LogExpired = true
			if err := actions_model.UpdateTask(ctx, task, "log_indexes", "log_expired"); err != nil {
				log.Error("Failed to update task %v: %v", task.ID, err)
				// do not return error here, continue to next task
				continue
			}
			count++
			log.Trace("Removed log %s of task %v", task.LogFilename, task.ID)
		}
		if len(tasks) < deleteLogBatchSize {
			break
		}
	}

	log.Info("Removed %d expired Actions logs", count)
	return nil
}

// CleanupEphemeralRunners removes used ephemeral runners which are no longer able to process jobs
func CleanupEphemeralRunners(ctx context.Context) error {
	subQuery := builder.Select("`action_runner`.id").
		From(builder.Select("*").From("`action_runner`"), "`action_runner`"). // mysql needs this redundant subquery
		Join("INNER", "`action_task`", "`action_task`.`runner_id` = `action_runner`.`id`").
		Where(builder.Eq{"`action_runner`.`ephemeral`": true}).
		And(builder.NotIn("`action_task`.`status`", actions_model.StatusWaiting, actions_model.StatusRunning, actions_model.StatusBlocked, actions_model.StatusCancelling))
	b := builder.Delete(builder.In("id", subQuery)).From("`action_runner`")
	_, err := db.GetEngine(ctx).Exec(b)
	return err
}

// CleanupEphemeralRunnersByPickedTaskOfRepo removes all ephemeral runners that have active/finished tasks on the given repository
func CleanupEphemeralRunnersByPickedTaskOfRepo(ctx context.Context, repoID int64) error {
	subQuery := builder.Select("`action_runner`.id").
		From(builder.Select("*").From("`action_runner`"), "`action_runner`"). // mysql needs this redundant subquery
		Join("INNER", "`action_task`", "`action_task`.`runner_id` = `action_runner`.`id`").
		Where(builder.And(builder.Eq{"`action_runner`.`ephemeral`": true}, builder.Eq{"`action_task`.`repo_id`": repoID}))
	b := builder.Delete(builder.In("id", subQuery)).From("`action_runner`")
	_, err := db.GetEngine(ctx).Exec(b)
	return err
}

// DeleteRun deletes workflow run, including all logs and artifacts.
func DeleteRun(ctx context.Context, run *actions_model.ActionRun) error {
	if !run.Status.IsDone() {
		// callers guarantee a terminal status, but in production delete it anyway
		setting.PanicInDevOrTesting("DeleteRun called on non-terminal run %d with status %s", run.ID, run.Status)
	}

	repoID := run.RepoID

	jobs, err := actions_model.GetAllRunJobsByRepoAndRunID(ctx, run.RepoID, run.ID)
	if err != nil {
		return err
	}
	jobIDs := container.FilterSlice(jobs, func(j *actions_model.ActionRunJob) (int64, bool) {
		return j.ID, true
	})
	tasks := make(actions_model.TaskList, 0)
	if len(jobIDs) > 0 {
		if err := db.GetEngine(ctx).Where("repo_id = ?", repoID).In("job_id", jobIDs).Find(&tasks); err != nil {
			return err
		}
	}

	artifacts, err := db.Find[actions_model.ActionArtifact](ctx, actions_model.FindArtifactsOptions{
		RepoID: repoID,
		RunID:  run.ID,
	})
	if err != nil {
		return err
	}

	var recordsToDelete []any

	recordsToDelete = append(recordsToDelete, &actions_model.ActionRun{
		RepoID: repoID,
		ID:     run.ID,
	})
	recordsToDelete = append(recordsToDelete, &actions_model.ActionRunAttempt{
		RepoID: repoID,
		RunID:  run.ID,
	})
	recordsToDelete = append(recordsToDelete, &actions_model.ActionRunJob{
		RepoID: repoID,
		RunID:  run.ID,
	})
	for _, tas := range tasks {
		recordsToDelete = append(recordsToDelete, &actions_model.ActionTask{
			RepoID: repoID,
			ID:     tas.ID,
		})
		recordsToDelete = append(recordsToDelete, &actions_model.ActionTaskStep{
			RepoID: repoID,
			TaskID: tas.ID,
		})
		recordsToDelete = append(recordsToDelete, &actions_model.ActionTaskOutput{
			TaskID: tas.ID,
		})
	}
	recordsToDelete = append(recordsToDelete, &actions_model.ActionArtifact{
		RepoID: repoID,
		RunID:  run.ID,
	})
	recordsToDelete = append(recordsToDelete, &actions_model.ActionRunJobSummary{
		RepoID: repoID,
		RunID:  run.ID,
	})

	if err := db.WithTx(ctx, func(ctx context.Context) error {
		// TODO: Deleting task records could break current ephemeral runner implementation. This is a temporary workaround suggested by ChristopherHX.
		// Since you delete potentially the only task an ephemeral runner has ever run, please delete the affected runners first.
		// one of
		//    call cleanup ephemeral runners first
		//    delete affected ephemeral runners
		//    I would make ephemeral runners fully delete directly before formally finishing the task
		//
		// See also: https://github.com/go-gitea/gitea/pull/34337#issuecomment-2862222788
		if err := CleanupEphemeralRunners(ctx); err != nil {
			return err
		}
		if err := db.DeleteBeans(ctx, recordsToDelete...); err != nil {
			return err
		}
		_, commitID, _ := getCommitStatusEventNameAndCommitID(run) // no statuses were created if this fails
		cond := builder.Eq{"repo_id": repoID, "sha": commitID}.And(builder.Like{"target_url", fmt.Sprintf("/actions/runs/%d/jobs/", run.ID)})
		for _, bean := range []any{&git_model.CommitStatus{}, &git_model.CommitStatusSummary{}} {
			if _, err := db.GetEngine(ctx).Where(cond).Cols("target_url").Update(bean); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}

	if run.TriggerEvent == actions_module.GithubEventPullRequest {
		if err := run.LoadRepo(ctx); err != nil {
			log.Error("LoadRepo for run %d: %v", run.ID, err)
		} else if err := git.RemoveRef(ctx, run.Repo, git.RunRefNameFromRunID(run.ID).String()); err != nil {
			log.Error("RemoveRef for run %d: %v", run.ID, err)
		}
	}

	actions_model.UpdateRepoRunsNumbers(ctx, repoID)

	// Delete files on storage
	for _, tas := range tasks {
		removeTaskLog(ctx, tas)
	}
	for _, art := range artifacts {
		if err := storage.ActionsArtifacts.Delete(art.StoragePath); err != nil {
			// don't return any error since the database records have been deleted
			log.Error("remove artifact file %q: %v", art.StoragePath, err)
		}
	}

	return nil
}

var cleanupOldRunsBatchSize = 50

// CleanupOldRuns deletes completed runs older than RUN_RETENTION_DAYS, along with everything under them.
func CleanupOldRuns(ctx context.Context) error {
	if setting.Actions.RunRetentionDays <= 0 {
		return nil
	}

	olderThan := timeutil.TimeStampNow().AddDuration(-time.Duration(setting.Actions.RunRetentionDays) * 24 * time.Hour)

	doneStatuses := []actions_model.Status{
		actions_model.StatusSuccess,
		actions_model.StatusFailure,
		actions_model.StatusCancelled,
		actions_model.StatusSkipped,
	}

	total, err := cleanupOldRuns(ctx, olderThan, doneStatuses, DeleteRun)
	if err != nil {
		return err
	}

	log.Info("Deleted %d old Actions runs before %s", total, olderThan.Format(time.RFC3339))
	return nil
}

func cleanupOldRuns(ctx context.Context, olderThan timeutil.TimeStamp, doneStatuses []actions_model.Status, deleteRun func(context.Context, *actions_model.ActionRun) error) (int, error) {
	total := 0
	failed := container.Set[int64]{} // skipping these stops the outer loop refetching them forever
	for {
		runs, err := actions_model.FindOldestRuns(ctx, doneStatuses, olderThan, cleanupOldRunsBatchSize)
		if err != nil {
			return total, fmt.Errorf("FindOldestRuns: %w", err)
		}

		realDeleted := 0
		for _, run := range runs {
			if failed.Contains(run.ID) {
				continue
			}
			if err := deleteRun(ctx, run); err != nil {
				setting.PanicInDevOrTesting("failed to delete old action run %d: %v", run.ID, err)
				failed.Add(run.ID)
				continue
			}
			total++
			realDeleted++
			log.Trace("Deleted old action run %d (created at %s)", run.ID, run.Created.AsTime())
		}

		if realDeleted == 0 {
			if len(runs) != 0 {
				log.Error("Too many actions runs are unable to delete, please figure out and fix the failures")
			}
			break
		}
	}
	return total, nil
}
