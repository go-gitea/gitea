// Copyright 2016 The Gogs Authors. All rights reserved.
// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"
	"net/url"
	"time"

	"gitea.dev/models/db"
	giturl "gitea.dev/modules/git/url"
	"gitea.dev/modules/log"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// ErrMirrorNotExist mirror does not exist error
var ErrMirrorNotExist = util.NewNotExistErrorf("Mirror does not exist")

// Mirror represents mirror information of a repository.
type Mirror struct {
	ID          int64       `xorm:"pk autoincr"`
	RepoID      int64       `xorm:"INDEX"`
	Repo        *Repository `xorm:"-"`
	Interval    time.Duration
	EnablePrune bool `xorm:"NOT NULL DEFAULT true"`

	UpdatedUnix    timeutil.TimeStamp `xorm:"INDEX"`
	NextUpdateUnix timeutil.TimeStamp `xorm:"INDEX"`
	LastSyncUnix   timeutil.TimeStamp `xorm:"INDEX"`

	LFS         bool   `xorm:"lfs_enabled NOT NULL DEFAULT false"`
	LFSEndpoint string `xorm:"lfs_endpoint TEXT"`

	RemoteAddress string `xorm:"VARCHAR(2048)"`

	UseOwnerSSHKey bool `xorm:"NOT NULL DEFAULT false"` // an SSH remote authenticates with the managed SSH key of the repository's current owner
}

func (m *Mirror) IsSSHRemoteAddress() bool {
	return giturl.IsSSH(m.RemoteAddress)
}

func init() {
	db.RegisterModel(new(Mirror))
}

// BeforeInsert will be invoked by XORM before inserting a record
func (m *Mirror) BeforeInsert() {
	if m != nil {
		m.UpdatedUnix = timeutil.TimeStampNow()
		m.NextUpdateUnix = timeutil.TimeStampNow()
	}
}

// GetRepository returns the repository.
func (m *Mirror) GetRepository(ctx context.Context) *Repository {
	if m.Repo != nil {
		return m.Repo
	}
	var err error
	m.Repo, err = GetRepositoryByID(ctx, m.RepoID)
	if err != nil {
		log.Error("getRepositoryByID[%d]: %v", m.ID, err)
	}
	return m.Repo
}

// GetRemoteName returns the name of the remote.
func (m *Mirror) GetRemoteName() string {
	return "origin"
}

// SanitizedLFSEndpoint returns the LFS endpoint without its login
func (m *Mirror) SanitizedLFSEndpoint() string {
	u, err := url.Parse(m.LFSEndpoint)
	if err != nil || u.User == nil {
		return m.LFSEndpoint // no login, or a local path or scp-like address that is no URL
	}
	u.User = nil
	return u.String()
}

// ScheduleNextUpdate calculates and sets next update time.
func (m *Mirror) ScheduleNextUpdate() {
	if m.Interval != 0 {
		m.NextUpdateUnix = timeutil.TimeStampNow().AddDuration(m.Interval)
	} else {
		m.NextUpdateUnix = 0
	}
}

// GetMirrorByRepoID returns mirror information of a repository.
func GetMirrorByRepoID(ctx context.Context, repoID int64) (*Mirror, error) {
	m, has, err := db.Get[Mirror](ctx, builder.Eq{"repo_id": repoID})
	if err != nil {
		return nil, err
	} else if !has {
		return nil, ErrMirrorNotExist
	}
	return m, nil
}

// UpdateMirror updates the mirror
func UpdateMirror(ctx context.Context, m *Mirror) error {
	_, err := db.GetEngine(ctx).ID(m.ID).AllCols().Omit("use_owner_ssh_key").Update(m) // only UpdateAddress binds a key, together with the remote
	return err
}

// TouchMirror updates the mirror updatedUnix
func TouchMirror(ctx context.Context, m *Mirror) error {
	m.UpdatedUnix = timeutil.TimeStampNow()
	_, err := db.GetEngine(ctx).ID(m.ID).Cols("updated_unix").Update(m)
	return err
}

func UpdateMirrorSyncStatus(ctx context.Context, m *Mirror) error {
	_, err := db.GetEngine(ctx).ID(m.ID).Cols("updated_unix", "next_update_unix", "last_sync_unix").Update(m)
	return err
}

func UpdateMirrorUseOwnerSSHKey(ctx context.Context, m *Mirror) error {
	_, err := db.GetEngine(ctx).ID(m.ID).Cols("use_owner_ssh_key").Update(m)
	return err
}

// UnbindOwnerSSHKey stops the repository's mirrors from authenticating with its owner's managed SSH key until a doer allowed to binds it again
func UnbindOwnerSSHKey(ctx context.Context, repoID int64) error {
	if _, err := db.GetEngine(ctx).Where("repo_id=?", repoID).Cols("use_owner_ssh_key").Update(&Mirror{}); err != nil {
		return err
	}
	_, err := db.GetEngine(ctx).Where("repo_id=?", repoID).Cols("use_owner_ssh_key").Update(&PushMirror{})
	return err
}

// DeleteRepoPullMirror deletes the repo's mirror (pull mirror)
func DeleteRepoPullMirror(ctx context.Context, repoID int64) error {
	_, err := db.GetEngine(ctx).Where("repo_id=?", repoID).Delete(&Mirror{})
	return err
}

// MirrorsIterate iterates all mirror repositories.
func MirrorsIterate(ctx context.Context, limit int, f func(idx int, bean any) error) error {
	sess := db.GetEngine(ctx).
		Where("next_update_unix<=?", time.Now().Unix()).
		And("next_update_unix!=0").
		OrderBy("updated_unix ASC")
	if limit > 0 {
		sess = sess.Limit(limit)
	}
	return sess.Iterate(new(Mirror), f)
}

// InsertMirror inserts a mirror to database
func InsertMirror(ctx context.Context, mirror *Mirror) error {
	_, err := db.GetEngine(ctx).Insert(mirror)
	return err
}
