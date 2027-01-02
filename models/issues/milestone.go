// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues

import (
	"context"
	"fmt"
	"html/template"
	"strings"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/optional"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// ErrMilestoneNotExist represents a "MilestoneNotExist" kind of error.
type ErrMilestoneNotExist struct {
	ID     int64
	RepoID int64
	OrgID  int64
	Name   string
}

// IsErrMilestoneNotExist checks if an error is a ErrMilestoneNotExist.
func IsErrMilestoneNotExist(err error) bool {
	_, ok := err.(ErrMilestoneNotExist)
	return ok
}

func (err ErrMilestoneNotExist) Error() string {
	if err.OrgID > 0 {
		if len(err.Name) > 0 {
			return fmt.Sprintf("milestone does not exist [name: %s, org_id: %d]", err.Name, err.OrgID)
		}
		return fmt.Sprintf("milestone does not exist [id: %d, org_id: %d]", err.ID, err.OrgID)
	}
	if len(err.Name) > 0 {
		return fmt.Sprintf("milestone does not exist [name: %s, repo_id: %d]", err.Name, err.RepoID)
	}
	return fmt.Sprintf("milestone does not exist [id: %d, repo_id: %d]", err.ID, err.RepoID)
}

func (err ErrMilestoneNotExist) Unwrap() error {
	return util.ErrNotExist
}

// Milestone represents a milestone of a repository or an organization.
// A repository milestone has RepoID set, an organization milestone has
// OrgID set and can be assigned to issues in all repositories of the
// organization.
type Milestone struct {
	ID              int64                  `xorm:"pk autoincr"`
	RepoID          int64                  `xorm:"INDEX"`
	OrgID           int64                  `xorm:"INDEX"`
	Repo            *repo_model.Repository `xorm:"-"`
	Name            string
	Content         string        `xorm:"TEXT"`
	RenderedContent template.HTML `xorm:"-"`
	IsClosed        bool
	NumIssues       int
	NumClosedIssues int
	NumOpenIssues   int  `xorm:"-"`
	Completeness    int  // Percentage(1-100).
	IsOverdue       bool `xorm:"-"`

	CreatedUnix    timeutil.TimeStamp `xorm:"INDEX created"`
	UpdatedUnix    timeutil.TimeStamp `xorm:"INDEX updated"`
	DeadlineUnix   timeutil.TimeStamp
	ClosedDateUnix timeutil.TimeStamp
	DeadlineString string `xorm:"-"`

	TotalTrackedTime int64 `xorm:"-"`
}

func init() {
	db.RegisterModel(new(Milestone))
}

// BeforeUpdate is invoked from XORM before updating this object.
func (m *Milestone) BeforeUpdate() {
	if m.NumIssues > 0 {
		m.Completeness = m.NumClosedIssues * 100 / m.NumIssues
	} else if m.IsClosed {
		m.Completeness = 100
	} else {
		m.Completeness = 0
	}
}

// AfterLoad is invoked from XORM after setting the value of a field of
// this object.
func (m *Milestone) AfterLoad() {
	m.NumOpenIssues = m.NumIssues - m.NumClosedIssues
	if m.DeadlineUnix == 0 {
		return
	}
	m.DeadlineString = m.DeadlineUnix.FormatDate()
	if m.IsClosed {
		m.IsOverdue = m.ClosedDateUnix >= m.DeadlineUnix
	} else {
		m.IsOverdue = timeutil.TimeStampNow() >= m.DeadlineUnix
	}
}

// IsOrgMilestone returns whether the milestone belongs to an organization
// instead of a single repository.
func (m *Milestone) IsOrgMilestone() bool {
	return m.OrgID > 0
}

// State returns string representation of milestone status.
func (m *Milestone) State() api.StateType {
	if m.IsClosed {
		return api.StateClosed
	}
	return api.StateOpen
}

// NewMilestone creates a new milestone of a repository or an organization.
func NewMilestone(ctx context.Context, m *Milestone) (err error) {
	return db.WithTx(ctx, func(ctx context.Context) error {
		m.Name = strings.TrimSpace(m.Name)

		if err = db.Insert(ctx, m); err != nil {
			return err
		}

		if m.RepoID > 0 {
			_, err = db.Exec(ctx, "UPDATE `repository` SET num_milestones = num_milestones + 1 WHERE id = ?", m.RepoID)
		}
		return err
	})
}

// HasMilestoneByRepoID returns if the milestone exists in the repository.
func HasMilestoneByRepoID(ctx context.Context, repoID, id int64) (bool, error) {
	return db.GetEngine(ctx).ID(id).Where("repo_id=?", repoID).Exist(new(Milestone))
}

// GetMilestoneByRepoID returns the milestone in a repository.
func GetMilestoneByRepoID(ctx context.Context, repoID, id int64) (*Milestone, error) {
	m := new(Milestone)
	has, err := db.GetEngine(ctx).ID(id).Where("repo_id=?", repoID).Get(m)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, ErrMilestoneNotExist{ID: id, RepoID: repoID}
	}
	return m, nil
}

// BelongsToRepoOrOwnerOrg returns whether the milestone can be used in the
// given repository: it is either the repository's own milestone or a
// milestone of the organization owning the repository.
func (m *Milestone) BelongsToRepoOrOwnerOrg(repo *repo_model.Repository) bool {
	return m.RepoID == repo.ID || (repo.OwnerID > 0 && m.OrgID == repo.OwnerID)
}

// GetMilestoneByRepoOrOrg returns the milestone if it belongs to the
// repository or to the organization owning the repository.
func GetMilestoneByRepoOrOrg(ctx context.Context, repo *repo_model.Repository, id int64) (*Milestone, error) {
	m, exist, err := db.GetByID[Milestone](ctx, id)
	if err != nil {
		return nil, err
	} else if !exist || !m.BelongsToRepoOrOwnerOrg(repo) {
		return nil, ErrMilestoneNotExist{ID: id, RepoID: repo.ID}
	}
	return m, nil
}

// GetMilestoneByRepoOrOrgANDName returns a milestone by name if it belongs
// to the repository or to the organization owning the repository.
func GetMilestoneByRepoOrOrgANDName(ctx context.Context, repo *repo_model.Repository, name string) (*Milestone, error) {
	var mile Milestone
	cond := builder.Cond(builder.Eq{"repo_id": repo.ID})
	if repo.OwnerID > 0 {
		cond = builder.Or(cond, builder.Eq{"org_id": repo.OwnerID})
	}
	has, err := db.GetEngine(ctx).Where("name=?", name).And(cond).Get(&mile)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, ErrMilestoneNotExist{Name: name, RepoID: repo.ID}
	}
	return &mile, nil
}

// HasMilestoneByRepoOrOrg returns if the milestone exists in the repository
// or in the organization owning the repository.
func HasMilestoneByRepoOrOrg(ctx context.Context, repo *repo_model.Repository, milestoneID int64) (bool, error) {
	_, err := GetMilestoneByRepoOrOrg(ctx, repo, milestoneID)
	if err != nil {
		if IsErrMilestoneNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// GetMilestoneByRepoIDANDName return a milestone if one exist by name and repo
func GetMilestoneByRepoIDANDName(ctx context.Context, repoID int64, name string) (*Milestone, error) {
	var mile Milestone
	has, err := db.GetEngine(ctx).Where("repo_id=? AND name=?", repoID, name).Get(&mile)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, ErrMilestoneNotExist{Name: name, RepoID: repoID}
	}
	return &mile, nil
}

// UpdateMilestone updates information of given milestone.
func UpdateMilestone(ctx context.Context, m *Milestone, oldIsClosed bool) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		if m.IsClosed && !oldIsClosed {
			m.ClosedDateUnix = timeutil.TimeStampNow()
		}

		if err := updateMilestone(ctx, m); err != nil {
			return err
		}

		// if IsClosed changed, update milestone numbers of repository
		if oldIsClosed != m.IsClosed && m.RepoID > 0 {
			if err := updateRepoMilestoneNum(ctx, m.RepoID); err != nil {
				return err
			}
		}
		return nil
	})
}

func updateMilestone(ctx context.Context, m *Milestone) error {
	m.Name = strings.TrimSpace(m.Name)
	_, err := db.GetEngine(ctx).ID(m.ID).AllCols().Update(m)
	if err != nil {
		return err
	}
	return UpdateMilestoneCounters(ctx, m.ID)
}

// UpdateMilestoneCounters calculates NumIssues, NumClosesIssues and Completeness
func UpdateMilestoneCounters(ctx context.Context, id int64) error {
	e := db.GetEngine(ctx)
	_, err := e.ID(id).
		Cols("num_issues", "num_closed_issues").
		SetExpr("num_issues", builder.Select("count(*)").From("issue").Where(
			builder.Eq{"milestone_id": id},
		)).
		SetExpr("num_closed_issues", builder.Select("count(*)").From("issue").Where(
			builder.Eq{
				"milestone_id": id,
				"is_closed":    true,
			},
		)).
		Update(&Milestone{})
	if err != nil {
		return err
	}
	_, err = e.Exec("UPDATE `milestone` SET completeness=(CASE WHEN is_closed = ? AND num_issues = 0 THEN 100 ELSE 100*num_closed_issues/(CASE WHEN num_issues > 0 THEN num_issues ELSE 1 END) END) WHERE id=?",
		true, id,
	)
	return err
}

// ChangeMilestoneStatusByRepoIDAndID changes a milestone open/closed status if the milestone ID is in the repo.
func ChangeMilestoneStatusByRepoIDAndID(ctx context.Context, repoID, milestoneID int64, isClosed bool) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		m := &Milestone{
			ID:     milestoneID,
			RepoID: repoID,
		}

		has, err := db.GetEngine(ctx).ID(milestoneID).Where("repo_id = ?", repoID).Get(m)
		if err != nil {
			return err
		} else if !has {
			return ErrMilestoneNotExist{ID: milestoneID, RepoID: repoID}
		}

		return changeMilestoneStatus(ctx, m, isClosed)
	})
}

// ChangeMilestoneStatus changes the milestone open/closed status.
func ChangeMilestoneStatus(ctx context.Context, m *Milestone, isClosed bool) (err error) {
	return db.WithTx(ctx, func(ctx context.Context) error {
		return changeMilestoneStatus(ctx, m, isClosed)
	})
}

func changeMilestoneStatus(ctx context.Context, m *Milestone, isClosed bool) error {
	m.IsClosed = isClosed
	if isClosed {
		m.ClosedDateUnix = timeutil.TimeStampNow()
	}

	sess := db.GetEngine(ctx).ID(m.ID)
	if m.OrgID > 0 {
		sess = sess.Where("org_id = ?", m.OrgID)
	} else {
		sess = sess.Where("repo_id = ?", m.RepoID)
	}
	count, err := sess.Where("is_closed = ?", !isClosed).Cols("is_closed", "closed_date_unix").Update(m)
	if err != nil {
		return err
	}
	if count < 1 {
		return nil
	}

	if err := UpdateMilestoneCounters(ctx, m.ID); err != nil {
		return err
	}

	if m.RepoID > 0 {
		return updateRepoMilestoneNum(ctx, m.RepoID)
	}
	return nil
}

// DeleteMilestoneByRepoID deletes a milestone from a repository.
func DeleteMilestoneByRepoID(ctx context.Context, repoID, id int64) error {
	m, err := GetMilestoneByRepoID(ctx, repoID, id)
	if err != nil {
		if IsErrMilestoneNotExist(err) {
			return nil
		}
		return err
	}

	repo, err := repo_model.GetRepositoryByID(ctx, m.RepoID)
	if err != nil {
		return err
	}

	return db.WithTx(ctx, func(ctx context.Context) error {
		if _, err = db.DeleteByID[Milestone](ctx, m.ID); err != nil {
			return err
		}

		numMilestones, err := db.Count[Milestone](ctx, FindMilestoneOptions{
			RepoID: repo.ID,
		})
		if err != nil {
			return err
		}
		numClosedMilestones, err := db.Count[Milestone](ctx, FindMilestoneOptions{
			RepoID:   repo.ID,
			IsClosed: optional.Some(true),
		})
		if err != nil {
			return err
		}
		repo.NumMilestones = int(numMilestones)
		repo.NumClosedMilestones = int(numClosedMilestones)

		if _, err = db.GetEngine(ctx).ID(repo.ID).Cols("num_milestones, num_closed_milestones").Update(repo); err != nil {
			return err
		}

		_, err = db.Exec(ctx, "UPDATE `issue` SET milestone_id = 0 WHERE milestone_id = ?", m.ID)
		return err
	})
}

// HasMilestoneByOrgID returns if the milestone exists in the organization.
func HasMilestoneByOrgID(ctx context.Context, orgID, id int64) (bool, error) {
	return db.GetEngine(ctx).ID(id).Where("org_id=?", orgID).Exist(new(Milestone))
}

// GetMilestoneByOrgID returns the milestone in an organization.
func GetMilestoneByOrgID(ctx context.Context, orgID, id int64) (*Milestone, error) {
	m := new(Milestone)
	has, err := db.GetEngine(ctx).ID(id).Where("org_id=?", orgID).Get(m)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, ErrMilestoneNotExist{ID: id, OrgID: orgID}
	}
	return m, nil
}

// GetMilestoneByOrgIDANDName returns a milestone if one exists by name and organization
func GetMilestoneByOrgIDANDName(ctx context.Context, orgID int64, name string) (*Milestone, error) {
	var mile Milestone
	has, err := db.GetEngine(ctx).Where("org_id=? AND name=?", orgID, name).Get(&mile)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, ErrMilestoneNotExist{Name: name, OrgID: orgID}
	}
	return &mile, nil
}

// ChangeMilestoneStatusByOrgIDAndID changes a milestone open/closed status if the milestone ID is in the organization.
func ChangeMilestoneStatusByOrgIDAndID(ctx context.Context, orgID, milestoneID int64, isClosed bool) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		m := &Milestone{
			ID:    milestoneID,
			OrgID: orgID,
		}

		has, err := db.GetEngine(ctx).ID(milestoneID).Where("org_id = ?", orgID).Get(m)
		if err != nil {
			return err
		} else if !has {
			return ErrMilestoneNotExist{ID: milestoneID, OrgID: orgID}
		}

		return changeMilestoneStatus(ctx, m, isClosed)
	})
}

// DeleteMilestoneByOrgID deletes a milestone from an organization.
func DeleteMilestoneByOrgID(ctx context.Context, orgID, id int64) error {
	m, err := GetMilestoneByOrgID(ctx, orgID, id)
	if err != nil {
		if IsErrMilestoneNotExist(err) {
			return nil
		}
		return err
	}

	return db.WithTx(ctx, func(ctx context.Context) error {
		if _, err = db.DeleteByID[Milestone](ctx, m.ID); err != nil {
			return err
		}

		_, err = db.Exec(ctx, "UPDATE `issue` SET milestone_id = 0 WHERE milestone_id = ?", m.ID)
		return err
	})
}

func updateRepoMilestoneNum(ctx context.Context, repoID int64) error {
	_, err := db.GetEngine(ctx).Exec("UPDATE `repository` SET num_milestones=(SELECT count(*) FROM milestone WHERE repo_id=?),num_closed_milestones=(SELECT count(*) FROM milestone WHERE repo_id=? AND is_closed=?) WHERE id=?",
		repoID,
		repoID,
		true,
		repoID,
	)
	return err
}

// LoadTotalTrackedTime loads the tracked time for the milestone
func (m *Milestone) LoadTotalTrackedTime(ctx context.Context) error {
	type totalTimesByMilestone struct {
		MilestoneID int64
		Time        int64
	}
	totalTime := &totalTimesByMilestone{MilestoneID: m.ID}
	has, err := db.GetEngine(ctx).Table("issue").
		Join("INNER", "milestone", "issue.milestone_id = milestone.id").
		Join("LEFT", "tracked_time", "tracked_time.issue_id = issue.id").
		Where("tracked_time.deleted = ?", false).
		Select("milestone_id, sum(time) as time").
		Where("milestone_id = ?", m.ID).
		GroupBy("milestone_id").
		Get(totalTime)
	if err != nil {
		return err
	} else if !has {
		return nil
	}
	m.TotalTrackedTime = totalTime.Time
	return nil
}

// InsertMilestones creates milestones of repository.
func InsertMilestones(ctx context.Context, ms ...*Milestone) (err error) {
	if len(ms) == 0 {
		return nil
	}

	return db.WithTx(ctx, func(ctx context.Context) error {
		// to return the id, so we should not use batch insert
		for _, m := range ms {
			if _, err = db.GetEngine(ctx).NoAutoTime().Insert(m); err != nil {
				return err
			}
		}

		_, err = db.Exec(ctx, "UPDATE `repository` SET num_milestones = num_milestones + ? WHERE id = ?", len(ms), ms[0].RepoID)
		return err
	})
}
