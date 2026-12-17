// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"strings"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

type ArtifactType string

const (
	ArtifactTypeGeneric      ArtifactType = "generic" // Markdown
	ArtifactTypeEmbeddedHTML ArtifactType = "embedded_html"
)

func (t ArtifactType) IsValid() bool {
	return t == ArtifactTypeGeneric || t == ArtifactTypeEmbeddedHTML
}

// Artifact is a Markdown or HTML page attached to a pull request, each publish adds an ArtifactVersion
type Artifact struct {
	ID            int64              `xorm:"pk autoincr"`
	RepoID        int64              `xorm:"INDEX NOT NULL"`
	IssueID       int64              `xorm:"UNIQUE(number) UNIQUE(name) NOT NULL"`
	Number        int64              `xorm:"UNIQUE(number) NOT NULL"`
	CreatorID     int64              `xorm:"UNIQUE(name) NOT NULL"`
	Name          string             `xorm:"VARCHAR(255) NOT NULL"`
	LowerName     string             `xorm:"UNIQUE(name) VARCHAR(255) NOT NULL"`
	Type          ArtifactType       `xorm:"VARCHAR(20) NOT NULL"`
	UpdaterID     int64              `xorm:"NOT NULL DEFAULT 0"`
	LatestVersion int64              `xorm:"NOT NULL DEFAULT 0"`
	CreatedUnix   timeutil.TimeStamp `xorm:"created"`
	UpdatedUnix   timeutil.TimeStamp `xorm:"updated"`
}

func (Artifact) TableName() string {
	return "pull_artifact"
}

type ArtifactVersion struct {
	ID          int64              `xorm:"pk autoincr"`
	ArtifactID  int64              `xorm:"UNIQUE(version) NOT NULL"`
	Version     int64              `xorm:"UNIQUE(version) NOT NULL"`
	Body        string             `xorm:"LONGTEXT"`
	CommitOID   string             `xorm:"VARCHAR(64) NOT NULL DEFAULT ''"` // empty when the version is not tied to a commit
	ActorID     int64              `xorm:"NOT NULL DEFAULT 0"`
	CreatedUnix timeutil.TimeStamp `xorm:"created"`
}

func (ArtifactVersion) TableName() string {
	return "pull_artifact_version"
}

type ArtifactIndex db.ResourceIndex

func (ArtifactIndex) TableName() string {
	return "pull_artifact_index"
}

func init() {
	db.RegisterModel(new(Artifact))
	db.RegisterModel(new(ArtifactVersion))
	db.RegisterModel(new(ArtifactIndex))
}

func getOrNotExist[T any](ctx context.Context, cond builder.Cond) (*T, error) {
	obj, exist, err := db.Get[T](ctx, cond)
	if err == nil && !exist {
		return nil, util.ErrNotExist
	}
	return obj, err
}

func GetArtifactByNumber(ctx context.Context, issueID, number int64) (*Artifact, error) {
	return getOrNotExist[Artifact](ctx, builder.Eq{"issue_id": issueID, "number": number})
}

// GetArtifactByCreatorAndName looks up by name, which is only unique per creator
func GetArtifactByCreatorAndName(ctx context.Context, issueID, creatorID int64, name string) (*Artifact, error) {
	return getOrNotExist[Artifact](ctx, builder.Eq{"issue_id": issueID, "creator_id": creatorID, "lower_name": strings.ToLower(name)})
}

func FindArtifactsByIssueID(ctx context.Context, issueID int64) ([]*Artifact, error) {
	arts := make([]*Artifact, 0, 4)
	return arts, db.GetEngine(ctx).Where("issue_id = ?", issueID).OrderBy("number").Find(&arts)
}

func CountArtifactsByIssueID(ctx context.Context, issueID int64) (int64, error) {
	return db.GetEngine(ctx).Where("issue_id = ?", issueID).Count(new(Artifact))
}

// CreateArtifact inserts the artifact and its first version
func CreateArtifact(ctx context.Context, art *Artifact, ver *ArtifactVersion) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		number, err := db.GetNextResourceIndex(ctx, "pull_artifact_index", art.IssueID)
		if err != nil {
			return err
		}
		art.Number = number
		art.LatestVersion = 1
		art.UpdaterID = art.CreatorID
		if err := db.Insert(ctx, art); err != nil {
			return err
		}
		ver.ArtifactID = art.ID
		ver.Version = 1
		return db.Insert(ctx, ver)
	})
}

// AddArtifactVersion publishes the version that newVersion builds and removes versions beyond maxVersions.
// newVersion runs once the artifact row is locked, so it can build on the previous version without losing a concurrent update.
func AddArtifactVersion(ctx context.Context, art *Artifact, maxVersions int, newVersion func(ctx context.Context, prevVersion int64) (*ArtifactVersion, error)) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		res, err := db.GetEngine(ctx).Exec("UPDATE `pull_artifact` SET latest_version = latest_version + 1, updated_unix = ? WHERE id = ?", timeutil.TimeStampNow(), art.ID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return util.ErrorWrap(util.ErrNotExist, "artifact %d was deleted", art.ID) // deleted concurrently
		}
		if _, err := db.GetEngine(ctx).ID(art.ID).NoAutoCondition().Get(art); err != nil {
			return err
		}
		ver, err := newVersion(ctx, art.LatestVersion-1)
		if err != nil {
			return err
		}
		art.UpdaterID = ver.ActorID
		if _, err := db.GetEngine(ctx).ID(art.ID).Cols("updater_id").NoAutoTime().Update(art); err != nil {
			return err
		}
		ver.ArtifactID = art.ID
		ver.Version = art.LatestVersion
		if err := db.Insert(ctx, ver); err != nil {
			return err
		}
		_, err = db.GetEngine(ctx).Where("artifact_id = ? AND version <= ?", art.ID, art.LatestVersion-int64(max(maxVersions, 1))).Delete(new(ArtifactVersion)) // the newest version is always kept
		return err
	})
}

func GetArtifactVersion(ctx context.Context, artifactID, version int64) (*ArtifactVersion, error) {
	return getOrNotExist[ArtifactVersion](ctx, builder.Eq{"artifact_id": artifactID, "version": version})
}

// FindArtifactVersions returns the versions newest first, and whether more exist
func FindArtifactVersions(ctx context.Context, artifactID int64, opts db.ListOptions) ([]*ArtifactVersion, bool, error) {
	opts.SetDefaultValues()
	skip, take := opts.GetSkipTake()
	vers := make([]*ArtifactVersion, 0, take+1)
	if err := db.GetEngine(ctx).Where("artifact_id = ?", artifactID).OrderBy("version DESC").Limit(take+1, skip).Find(&vers); err != nil {
		return nil, false, err
	}
	if len(vers) > take {
		return vers[:take], true, nil
	}
	return vers, false, nil
}

// ArtifactVersionSelector picks which version of each artifact a list shows
type ArtifactVersionSelector struct {
	All       bool   // newest version of every artifact
	CommitOID string // newest version made for this commit, falling back to the newest version without a commit
}

// PickArtifactVersions picks the version of each artifact without loading bodies, which can be large
func PickArtifactVersions(ctx context.Context, arts []*Artifact, sel ArtifactVersionSelector) (map[int64]*ArtifactVersion, error) {
	picked := map[int64]*ArtifactVersion{}
	if len(arts) == 0 {
		return picked, nil
	}
	ids := make([]int64, len(arts))
	for i, art := range arts {
		ids[i] = art.ID
	}
	cond := builder.In("artifact_id", ids)
	if !sel.All {
		cond = cond.And(builder.In("commit_oid", sel.CommitOID, ""))
	}
	var candidates []*ArtifactVersion
	if err := db.GetEngine(ctx).Where(cond).Cols("id", "artifact_id", "version", "commit_oid").OrderBy("version DESC").Find(&candidates); err != nil {
		return nil, err
	}
	for _, ver := range candidates {
		cur, ok := picked[ver.ArtifactID]
		if !ok || !sel.All && cur.CommitOID == "" && ver.CommitOID != "" {
			picked[ver.ArtifactID] = ver
		}
	}
	return picked, nil
}

// FindSelectedArtifactVersions returns the selected version of each artifact keyed by artifact ID,
// artifacts without a matching version are left out
func FindSelectedArtifactVersions(ctx context.Context, arts []*Artifact, sel ArtifactVersionSelector) (map[int64]*ArtifactVersion, error) {
	picked, err := PickArtifactVersions(ctx, arts, sel)
	if err != nil || len(picked) == 0 {
		return picked, err
	}
	verIDs := make([]int64, 0, len(picked))
	for _, ver := range picked {
		verIDs = append(verIDs, ver.ID)
	}
	vers := make([]*ArtifactVersion, 0, len(verIDs))
	if err := db.GetEngine(ctx).In("id", verIDs).Find(&vers); err != nil {
		return nil, err
	}
	result := make(map[int64]*ArtifactVersion, len(vers))
	for _, ver := range vers {
		result[ver.ArtifactID] = ver
	}
	return result, nil
}

// FindLatestArtifactCommits returns the commit of each artifact's newest version keyed by artifact ID
func FindLatestArtifactCommits(ctx context.Context, arts []*Artifact) (map[int64]string, error) {
	picked, err := PickArtifactVersions(ctx, arts, ArtifactVersionSelector{All: true})
	if err != nil {
		return nil, err
	}
	commits := make(map[int64]string, len(picked))
	for id, ver := range picked {
		commits[id] = ver.CommitOID
	}
	return commits, nil
}

// DeleteArtifacts deletes the artifacts with their versions and file records, and returns the storage paths of the files
func DeleteArtifacts(ctx context.Context, arts ...*Artifact) ([]string, error) {
	if len(arts) == 0 {
		return nil, nil
	}
	ids := make([]int64, len(arts))
	for i, art := range arts {
		ids[i] = art.ID
	}
	return db.WithTx2(ctx, func(ctx context.Context) ([]string, error) {
		var attachments []*repo_model.Attachment
		if err := db.GetEngine(ctx).In("pull_artifact_id", ids).Find(&attachments); err != nil {
			return nil, err
		}
		paths := make([]string, len(attachments))
		for i, a := range attachments {
			paths[i] = a.RelativePath()
		}
		if _, err := db.GetEngine(ctx).In("pull_artifact_id", ids).Delete(new(repo_model.Attachment)); err != nil {
			return nil, err
		}
		if _, err := db.GetEngine(ctx).In("artifact_id", ids).Delete(new(ArtifactVersion)); err != nil {
			return nil, err
		}
		if _, err := db.GetEngine(ctx).In("id", ids).Delete(new(Artifact)); err != nil {
			return nil, err
		}
		return paths, nil
	})
}

func DeleteArtifactsByIssueID(ctx context.Context, issueID int64) ([]string, error) {
	arts, err := FindArtifactsByIssueID(ctx, issueID)
	if err != nil {
		return nil, err
	}
	if err := db.DeleteResourceIndex(ctx, "pull_artifact_index", issueID); err != nil {
		return nil, err
	}
	return DeleteArtifacts(ctx, arts...)
}
