// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

// This artifact server is inspired by the Gitea runner artifact server implementation.
// It updates url setting and uses ObjectStore to handle artifacts persistence.

package actions

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"gitea.dev/models/db"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"

	"xorm.io/builder"
)

// ArtifactStatus is the status of an artifact, uploading, expired or need-delete
type ArtifactStatus int64

const (
	ArtifactStatusUploadPending ArtifactStatus = iota + 1
	ArtifactStatusUploadConfirmed
	ArtifactStatusUploadError // unused, kept so the numbering below stays stable
	ArtifactStatusExpired
	ArtifactStatusPendingDeletion
	ArtifactStatusDeleted
)

func (status ArtifactStatus) ToString() string {
	switch status {
	case ArtifactStatusUploadPending:
		return "upload is not yet completed"
	case ArtifactStatusUploadConfirmed:
		return "upload is completed"
	case ArtifactStatusUploadError:
		return "upload failed"
	case ArtifactStatusExpired:
		return "expired"
	case ArtifactStatusPendingDeletion:
		return "pending deletion"
	case ArtifactStatusDeleted:
		return "deleted"
	default:
		return "unknown"
	}
}

func init() {
	db.RegisterModel(new(ActionArtifact))
}

const (
	ContentEncodingV3Gzip = "gzip"
	ContentTypeZip        = "application/zip"

	StorageEncodingNone         = ""
	StorageEncodingZstdSeekable = "zstd-seekable"
)

// ActionArtifact is a file that is stored in the artifact storage.
type ActionArtifact struct {
	ID                 int64 `xorm:"pk autoincr"`
	RunID              int64 `xorm:"index unique(runid_attempt_name_path)"` // The run id of the artifact
	RunAttemptID       int64 `xorm:"index unique(runid_attempt_name_path) NOT NULL DEFAULT 0"`
	RunnerID           int64
	RepoID             int64 `xorm:"index"`
	OwnerID            int64
	CommitSHA          string
	StoragePath        string // The path to the artifact in the storage
	FileSize           int64  // The size of the artifact in bytes
	FileCompressedSize int64  // The size of the artifact in bytes after gzip compression

	// The content encoding or content type of the artifact
	// * empty or null: legacy (v3) uncompressed content
	// * magic string "gzip" (ContentEncodingV3Gzip): v3 gzip compressed content
	//   * requires gzip decoding before storing in a zip for download
	//   * requires gzip content-encoding header when downloaded single files within a workflow
	// * mime type for "Content-Type":
	//   * "application/zip" (ContentTypeZip), seems to be an abuse, fortunately there is no conflict, and it won't cause problems?
	//   * "application/pdf", "text/html", etc.: real content type of the artifact
	ContentEncodingOrType string `xorm:"content_encoding"`
	StorageEncoding       string `xorm:"storage_encoding VARCHAR(32) NOT NULL DEFAULT ''"`

	ArtifactPath string             `xorm:"index unique(runid_attempt_name_path)"` // The path to the artifact when runner uploads it
	ArtifactName string             `xorm:"index unique(runid_attempt_name_path)"` // The name of the artifact when runner uploads it
	Status       ArtifactStatus     `xorm:"index"`                                 // The status of the artifact, uploading, expired or need-delete
	CreatedUnix  timeutil.TimeStamp `xorm:"created"`
	UpdatedUnix  timeutil.TimeStamp `xorm:"updated index"`
	ExpiredUnix  timeutil.TimeStamp `xorm:"index"` // 0 means the artifact is kept forever
}

// IsZstdSeekable reports whether the stored object uses seekable Zstandard compression at rest.
func (art *ActionArtifact) IsZstdSeekable() bool {
	return art != nil && art.StorageEncoding == StorageEncodingZstdSeekable
}

// ArtifactUploadGenerationPrefix reserves an object namespace for temporary V4 uploads.
const ArtifactUploadGenerationPrefix = "tmp-upload/v4-generation/"

// Direct uploads use a separate staging namespace for signed writable objects.
const ArtifactDirectUploadPrefix = "tmp-upload/v4-direct/"

// Publication markers identify a generation and a unique publication attempt.
// They are separate from stored objects so cleanup never scans all finalized artifacts.
const (
	ArtifactPublicationMarkerPrefix       = "tmp-upload/v4-publication/"
	ArtifactPublicationObjectPrefix       = "artifact-publication/v4/"
	ArtifactDirectPublicationMarkerPrefix = "tmp-upload/v4-direct-publication/"
	ArtifactDirectPublicationObjectPrefix = "artifact-publication/v4-direct/"
)

func ArtifactAppendLockKey(id int64) string {
	return "actions-artifact-append-" + strconv.FormatInt(id, 10)
}

const artifactKeepForever timeutil.TimeStamp = 0

func artifactExpiry(requested optional.Option[timeutil.TimeStamp]) timeutil.TimeStamp {
	if requested.Has() {
		now := timeutil.TimeStampNow()
		expiry := max(requested.Value(), now.Add(timeutil.Day)) // v4 clients use the runner's clock
		if setting.Actions.ArtifactRetentionDays > 0 {
			expiry = min(expiry, now.Add(timeutil.Day*setting.Actions.ArtifactRetentionDays))
		}
		return expiry
	}
	if setting.Actions.ArtifactRetentionDays <= 0 {
		return artifactKeepForever
	}
	return timeutil.TimeStampNow().Add(timeutil.Day * setting.Actions.ArtifactRetentionDays)
}

// CreateArtifact returns the artifact for the name and path, creating it on first upload and refreshing its expiry either way.
func CreateArtifact(ctx context.Context, t *ActionTask, artifactName, artifactPath string, expiry optional.Option[timeutil.TimeStamp]) (*ActionArtifact, error) {
	if err := t.LoadJob(ctx); err != nil {
		return nil, err
	}
	expiredUnix := artifactExpiry(expiry)

	artifact, exist, err := db.Get[ActionArtifact](ctx, builder.Eq{
		"run_id": t.Job.RunID, "run_attempt_id": t.Job.RunAttemptID,
		"artifact_name": artifactName, "artifact_path": artifactPath,
	})
	if err != nil {
		return nil, err
	}
	if !exist {
		artifact := &ActionArtifact{
			ArtifactName: artifactName,
			ArtifactPath: artifactPath,
			RunID:        t.Job.RunID,
			RunAttemptID: t.Job.RunAttemptID,
			RunnerID:     t.RunnerID,
			RepoID:       t.RepoID,
			OwnerID:      t.OwnerID,
			CommitSHA:    t.CommitSHA,
			Status:       ArtifactStatusUploadPending,
			ExpiredUnix:  expiredUnix,
		}
		if _, err := db.GetEngine(ctx).Insert(artifact); err != nil {
			return nil, err
		}
		return artifact, nil
	}

	artifact.ExpiredUnix = expiredUnix
	if err := UpdateArtifact(ctx, artifact, "expired_unix"); err != nil {
		return nil, err
	}

	return artifact, nil
}

func UpdateArtifact(ctx context.Context, art *ActionArtifact, cols ...string) error {
	_, err := db.GetEngine(ctx).ID(art.ID).Cols(cols...).Update(art)
	return err
}

// ErrArtifactPublicationConflict indicates that another request changed the artifact before publication.
var ErrArtifactPublicationConflict = errors.New("artifact changed before publication")

// PublishArtifact conditionally replaces the observed database pointer. A losing writer must not remove the winning object.
func PublishArtifact(ctx context.Context, art *ActionArtifact, oldStatus ArtifactStatus, oldPath string, cols ...string) error {
	return publishArtifactMatching(ctx, art, builder.Eq{"status": oldStatus, "storage_path": oldPath}, cols...)
}

// PublishArtifactIfUnchanged fences offset-based writers against a stale size
// observation, even when the distributed lock has expired.
func PublishArtifactIfUnchanged(ctx context.Context, art, observed *ActionArtifact, cols ...string) error {
	return publishArtifactMatching(ctx, art, builder.Eq{"status": observed.Status, "storage_path": observed.StoragePath, "file_size": observed.FileSize, "file_compressed_size": observed.FileCompressedSize}, cols...)
}

func publishArtifactMatching(ctx context.Context, art *ActionArtifact, condition builder.Cond, cols ...string) error {
	n, err := db.GetEngine(ctx).ID(art.ID).Where(condition).Cols(cols...).Update(art)
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrArtifactPublicationConflict
	}
	return nil
}

// PublishFinalizedArtifact publishes a completed representation from an autocommit
// request. If the DB response is lost after commit, confirm the exact candidate
// using a fresh, bounded read. Never infer failure from an unavailable read.
func PublishFinalizedArtifact(ctx context.Context, art *ActionArtifact, oldStatus ArtifactStatus, oldPath string, cols ...string) error {
	return reconcileArtifactPublication(art, func() error {
		return PublishArtifact(ctx, art, oldStatus, oldPath, cols...)
	})
}

// PublishFinalizedArtifactIfUnchanged additionally fences against changes to the
// observed append offset while building the final object.
func PublishFinalizedArtifactIfUnchanged(ctx context.Context, art, observed *ActionArtifact, cols ...string) error {
	return reconcileArtifactPublication(art, func() error { return PublishArtifactIfUnchanged(ctx, art, observed, cols...) })
}

func reconcileArtifactPublication(candidate *ActionArtifact, update func() error) error {
	err := update()
	if err == nil || errors.Is(err, ErrArtifactPublicationConflict) {
		return err
	}
	// A cancelled request can still have committed its autocommit statement.
	// Do not reuse its session or cancellation state for the recovery read.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	current, exists, readErr := db.GetByID[ActionArtifact](ctx, candidate.ID)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	if exists && current.Status == ArtifactStatusUploadConfirmed && candidate.Status == ArtifactStatusUploadConfirmed &&
		current.StoragePath == candidate.StoragePath && current.FileSize == candidate.FileSize &&
		current.FileCompressedSize == candidate.FileCompressedSize && current.StorageEncoding == candidate.StorageEncoding {
		return nil
	}
	return err
}

type FindArtifactsOptions struct {
	db.ListOptions
	RepoID               int64
	RunID                int64
	RunAttemptIDs        []int64 // empty means every attempt; pass 0 to target legacy artifacts, which have run_attempt_id=0
	ArtifactName         string
	Status               ArtifactStatus
	FinalizedArtifactsV4 bool
}

func (opts FindArtifactsOptions) ToOrders() string {
	return "id"
}

var _ db.FindOptions = (*FindArtifactsOptions)(nil)

func (opts FindArtifactsOptions) ToConds() builder.Cond {
	cond := builder.NewCond()
	if opts.RepoID > 0 {
		cond = cond.And(builder.Eq{"repo_id": opts.RepoID})
	}
	if opts.RunID > 0 {
		cond = cond.And(builder.Eq{"run_id": opts.RunID})
	}
	if len(opts.RunAttemptIDs) > 0 {
		cond = cond.And(builder.In("run_attempt_id", opts.RunAttemptIDs))
	}
	if opts.ArtifactName != "" {
		cond = cond.And(builder.Eq{"artifact_name": opts.ArtifactName})
	}
	if opts.Status > 0 {
		cond = cond.And(builder.Eq{"status": opts.Status})
	}
	if opts.FinalizedArtifactsV4 {
		cond = cond.And(builder.Eq{"status": ArtifactStatusUploadConfirmed}.Or(builder.Eq{"status": ArtifactStatusExpired}))
		// see the comment of ActionArtifact.ContentEncodingOrType: "*/*" means the field is a content type
		cond = cond.And(builder.Like{"content_encoding", "%/%"})
	}

	return cond
}

// FindReadableArtifacts returns the artifacts of opts.RunAttemptIDs, only keeps the ones from a newer attempt.
func FindReadableArtifacts(ctx context.Context, opts FindArtifactsOptions) ([]*ActionArtifact, error) {
	arts, err := db.Find[ActionArtifact](ctx, opts)
	if err != nil || len(opts.RunAttemptIDs) <= 1 {
		return arts, err
	}
	return keepLatestAttemptArtifacts(arts), nil
}

// keepLatestAttemptArtifacts keeps, per name, only the artifacts of the newest attempt that has it.
// A v3 artifact is one row per uploaded file, so the whole group of the winning attempt is kept.
func keepLatestAttemptArtifacts(arts []*ActionArtifact) []*ActionArtifact {
	latest := make(map[string]int64)
	for _, art := range arts {
		latest[art.ArtifactName] = max(latest[art.ArtifactName], art.RunAttemptID)
	}
	return slices.DeleteFunc(arts, func(art *ActionArtifact) bool {
		return art.RunAttemptID != latest[art.ArtifactName]
	})
}

// ActionArtifactMeta is the metadata of an artifact
type ActionArtifactMeta struct {
	// The ID identifies the artifact group. The preview handler loads all files with the same run, attempt, and artifact name, then selects the requested file by path.
	// It is the lowest row ID in the group query, legacy artifacts have one row per file.
	ID                 int64
	ArtifactName       string
	FileSize           int64
	FileCompressedSize int64
	Status             ArtifactStatus
	ExpiredUnix        timeutil.TimeStamp
}

// ListUploadedArtifactsMetaByRunAttempt returns uploaded artifacts meta scoped to a specific run and attempt.
// Pass runAttemptID=0 to target legacy artifacts (pre-v331) belonging to the run.
func ListUploadedArtifactsMetaByRunAttempt(ctx context.Context, repoID, runID, runAttemptID int64) ([]*ActionArtifactMeta, error) {
	arts := make([]*ActionArtifactMeta, 0, 10)
	return arts, db.GetEngine(ctx).Table("action_artifact").
		Where("repo_id=? AND run_id=? AND run_attempt_id=? AND (status=? OR status=?)", repoID, runID, runAttemptID, ArtifactStatusUploadConfirmed, ArtifactStatusExpired).
		GroupBy("artifact_name").
		Select("min(id) as id, artifact_name, sum(file_size) as file_size, sum(file_compressed_size) as file_compressed_size, max(status) as status, max(expired_unix) as expired_unix").
		Find(&arts)
}

// ListNeedExpiredArtifacts returns all need expired artifacts but not deleted
func ListNeedExpiredArtifacts(ctx context.Context) ([]*ActionArtifact, error) {
	arts := make([]*ActionArtifact, 0, 10)
	return arts, db.GetEngine(ctx).
		Where("expired_unix > ? AND expired_unix < ? AND status = ?", artifactKeepForever, timeutil.TimeStampNow(), ArtifactStatusUploadConfirmed).Find(&arts)
}

// ListPendingDeleteArtifacts returns all artifacts in pending-delete status.
// limit is the max number of artifacts to return.
func ListPendingDeleteArtifacts(ctx context.Context, limit int) ([]*ActionArtifact, error) {
	arts := make([]*ActionArtifact, 0, limit)
	return arts, db.GetEngine(ctx).
		Where("status = ?", ArtifactStatusPendingDeletion).Limit(limit).Find(&arts)
}

func setConfirmedArtifactsStatus(ctx context.Context, status ArtifactStatus, cond builder.Cond) error {
	_, err := db.GetEngine(ctx).Where(cond).And(builder.Eq{"status": ArtifactStatusUploadConfirmed}).
		Cols("status").Update(&ActionArtifact{Status: status})
	return err
}

func SetArtifactExpired(ctx context.Context, artifactID int64) error {
	return setConfirmedArtifactsStatus(ctx, ArtifactStatusExpired, builder.Eq{"id": artifactID})
}

func SetArtifactNeedDeleteByID(ctx context.Context, artifactID int64) error {
	return setConfirmedArtifactsStatus(ctx, ArtifactStatusPendingDeletion, builder.Eq{"id": artifactID})
}

// runAttemptID may be 0 for legacy artifacts created before ActionRunAttempt existed.
func SetArtifactNeedDeleteByRunAttempt(ctx context.Context, runID, runAttemptID int64, name string) error {
	return setConfirmedArtifactsStatus(ctx, ArtifactStatusPendingDeletion,
		builder.Eq{"run_id": runID, "run_attempt_id": runAttemptID, "artifact_name": name})
}

// GetArtifactsByRunAttemptAndName returns all artifacts with the given name in the specified run attempt.
// This supports both attempt-scoped data and legacy artifacts with run_attempt_id=0.
func GetArtifactsByRunAttemptAndName(ctx context.Context, runID, runAttemptID int64, artifactName string) ([]*ActionArtifact, error) {
	arts := make([]*ActionArtifact, 0)
	return arts, db.GetEngine(ctx).
		Where("run_id = ? AND run_attempt_id = ? AND artifact_name = ?", runID, runAttemptID, artifactName).
		OrderBy("id").
		Find(&arts)
}

func SetArtifactDeleted(ctx context.Context, artifactID int64) error {
	return UpdateArtifact(ctx, &ActionArtifact{ID: artifactID, Status: ArtifactStatusDeleted}, "status")
}
