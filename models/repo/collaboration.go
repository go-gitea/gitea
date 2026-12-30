// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"
	"fmt"

	"gitea.dev/models/db"
	"gitea.dev/models/perm"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"

	"xorm.io/builder"
)

// Collaboration represent the relation between an individual and a repository.
type Collaboration struct {
	ID          int64              `xorm:"pk autoincr"`
	RepoID      int64              `xorm:"UNIQUE(s) INDEX NOT NULL"`
	UserID      int64              `xorm:"UNIQUE(s) INDEX NOT NULL"`
	Mode        perm.AccessMode    `xorm:"DEFAULT 2 NOT NULL"`
	CreatedUnix timeutil.TimeStamp `xorm:"INDEX created"`
	UpdatedUnix timeutil.TimeStamp `xorm:"INDEX updated"`
}

func init() {
	db.RegisterModel(new(Collaboration))
}

// Collaborator represents a user with collaboration details.
type Collaborator struct {
	*user_model.User
	Collaboration *Collaboration
}

type FindCollaborationOptions struct {
	db.ListOptions
	RepoID         int64
	RepoOwnerID    int64
	CollaboratorID int64
	Doer           *user_model.User // optional, a public-only token of the doer limits the result to public users
}

func (opts *FindCollaborationOptions) ToOrders() string {
	return "collaboration.id"
}

func (opts *FindCollaborationOptions) ToConds() builder.Cond {
	cond := builder.NewCond()
	if opts.RepoID != 0 {
		cond = cond.And(builder.Eq{"collaboration.repo_id": opts.RepoID})
	}
	if opts.RepoOwnerID != 0 {
		cond = cond.And(builder.Eq{"repository.owner_id": opts.RepoOwnerID})
	}
	if opts.CollaboratorID != 0 {
		cond = cond.And(builder.Eq{"collaboration.user_id": opts.CollaboratorID})
	}
	if user_model.IsPublicOnlyDoer(opts.Doer) {
		cond = cond.And(builder.In("collaboration.user_id", builder.Select("id").From("`user`").Where(builder.Eq{"visibility": structs.VisibleTypePublic})))
	}
	return cond
}

func (opts *FindCollaborationOptions) ToJoins() []db.JoinFunc {
	if opts.RepoOwnerID != 0 {
		return []db.JoinFunc{
			func(e db.Engine) error {
				e.Join("INNER", "repository", "repository.id = collaboration.repo_id")
				return nil
			},
		}
	}
	return nil
}

// GetCollaborators returns the collaborators for a repository
func GetCollaborators(ctx context.Context, opts *FindCollaborationOptions) ([]*Collaborator, int64, error) {
	collaborations, total, err := db.FindAndCount[Collaboration](ctx, opts)
	if err != nil {
		return nil, 0, fmt.Errorf("db.FindAndCount[Collaboration]: %w", err)
	}

	collaborators := make([]*Collaborator, 0, len(collaborations))
	userIDs := make([]int64, 0, len(collaborations))
	for _, c := range collaborations {
		userIDs = append(userIDs, c.UserID)
	}

	usersMap := make(map[int64]*user_model.User)
	if err := db.GetEngine(ctx).In("id", userIDs).Find(&usersMap); err != nil {
		return nil, 0, fmt.Errorf("Find users map by user ids: %w", err)
	}

	for _, c := range collaborations {
		u := usersMap[c.UserID]
		if u == nil {
			u = user_model.NewGhostUser()
		}
		collaborators = append(collaborators, &Collaborator{
			User:          u,
			Collaboration: c,
		})
	}
	return collaborators, total, nil
}

// GetCollaboration get collaboration for a repository id with a user id
func GetCollaboration(ctx context.Context, repoID, uid int64) (*Collaboration, error) {
	collaboration, _, err := db.Get[Collaboration](ctx, builder.Eq{"repo_id": repoID, "user_id": uid})
	return collaboration, err
}

// IsCollaborator check if a user is a collaborator of a repository
func IsCollaborator(ctx context.Context, repoID, userID int64) (bool, error) {
	return db.Exist[Collaboration](ctx, builder.Eq{"repo_id": repoID, "user_id": userID})
}

type CollaboratorAffiliation string

const (
	CollaboratorAffiliationAll     CollaboratorAffiliation = "all"
	CollaboratorAffiliationDirect  CollaboratorAffiliation = "direct"
	CollaboratorAffiliationOutside CollaboratorAffiliation = "outside"
)

type FindRepoCollaboratorsOptions struct {
	db.ListOptions
	Repo        *Repository
	Affiliation CollaboratorAffiliation
	Doer        *user_model.User // optional, a public-only token of the doer limits the result to public users
}

func (opts *FindRepoCollaboratorsOptions) ToOrders() string {
	return "`user`.id ASC"
}

func repoAccessTeamIDsSubQuery(orgID, repoID int64) *builder.Builder {
	teamRepoSubQuery := builder.Select("team_id").
		From("team_repo").
		Where(builder.Eq{"repo_id": repoID})

	teamUnitSubQuery := builder.Select("team_id").
		From("team_unit").
		Where(builder.Gt{"access_mode": perm.AccessModeNone})

	return builder.Select("id").
		From("team").
		Where(builder.Eq{"org_id": orgID}.
			And(builder.Or(
				builder.Eq{"authorize": perm.AccessModeOwner},
				builder.In("id", teamRepoSubQuery),
			)).
			And(builder.Or(
				builder.Gt{"authorize": perm.AccessModeNone},
				builder.In("id", teamUnitSubQuery),
			)))
}

func (opts *FindRepoCollaboratorsOptions) ToConds() builder.Cond {
	directSubQuery := builder.Select("user_id").
		From("collaboration").
		Where(builder.Eq{"repo_id": opts.Repo.ID})

	var cond builder.Cond
	switch opts.Affiliation {
	case CollaboratorAffiliationDirect:
		cond = builder.In("`user`.id", directSubQuery)
	case CollaboratorAffiliationOutside:
		orgMemberSubQuery := builder.Select("uid").
			From("org_user").
			Where(builder.Eq{"org_id": opts.Repo.OwnerID})
		cond = builder.In("`user`.id", directSubQuery).
			And(builder.NotIn("`user`.id", orgMemberSubQuery))
	default:
		if opts.Repo.Owner != nil && opts.Repo.Owner.IsOrganization() {
			teamMemberSubQuery := builder.Select("uid").
				From("team_user").
				Where(builder.In("team_id", repoAccessTeamIDsSubQuery(opts.Repo.OwnerID, opts.Repo.ID)))
			cond = builder.Or(
				builder.In("`user`.id", directSubQuery),
				builder.In("`user`.id", teamMemberSubQuery),
			)
		} else {
			cond = builder.In("`user`.id", directSubQuery)
		}
	}

	if user_model.IsPublicOnlyDoer(opts.Doer) {
		cond = cond.And(builder.Eq{"`user`.visibility": structs.VisibleTypePublic})
	}
	return cond
}

// FindRepoCollaborators returns repository collaborators filtered by affiliation.
// For organization-owned repositories with affiliation "all", this includes direct collaborators
// and members of organization teams with access to the repository.
func FindRepoCollaborators(ctx context.Context, opts *FindRepoCollaboratorsOptions) ([]*user_model.User, int64, error) {
	if err := opts.Repo.LoadOwner(ctx); err != nil {
		return nil, 0, fmt.Errorf("FindRepoCollaborators: %w", err)
	}
	if opts.Affiliation == CollaboratorAffiliationOutside && !opts.Repo.Owner.IsOrganization() {
		return []*user_model.User{}, 0, nil
	}
	return db.FindAndCount[user_model.User](ctx, opts)
}

// IsEffectiveCollaborator reports whether userID is a direct collaborator of repo
// or, for an organization-owned repository, a member of an organization team with access to repo.
func IsEffectiveCollaborator(ctx context.Context, repo *Repository, userID int64) (bool, error) {
	isCollab, err := IsCollaborator(ctx, repo.ID, userID)
	if err != nil || isCollab {
		return isCollab, err
	}
	if err := repo.LoadOwner(ctx); err != nil {
		return false, fmt.Errorf("IsEffectiveCollaborator: %w", err)
	}
	if !repo.Owner.IsOrganization() {
		return false, nil
	}
	return db.GetEngine(ctx).Table("team_user").
		Where(builder.Eq{"uid": userID}.
			And(builder.In("team_id", repoAccessTeamIDsSubQuery(repo.OwnerID, repo.ID)))).
		Exist()
}

func HasAccessToRepoCodeUnit(ctx context.Context, repo *Repository, userID int64) (bool, error) {
	if repo.OwnerID == userID {
		return true, nil
	}
	teamMember, err := db.GetEngine(ctx).Table("team_user").
		Join("INNER", "team_repo", "team_repo.team_id = team_user.team_id").
		Join("INNER", "team", "team.id = team_user.team_id").
		Join("LEFT", "team_unit", "team_unit.team_id = team_user.team_id AND team_unit.`type` = ?", unit.TypeCode).
		Where("team_repo.repo_id = ?", repo.ID).
		And("team_user.uid = ?", userID).
		And(builder.Or(
			builder.Gt{"team.authorize": perm.AccessModeNone},
			builder.Gt{"team_unit.access_mode": perm.AccessModeNone},
		)).
		Exist()
	if err != nil {
		return false, err
	}
	if teamMember {
		return true, nil
	}

	return db.Exist[Collaboration](ctx, builder.Eq{"repo_id": repo.ID, "user_id": userID})
}
