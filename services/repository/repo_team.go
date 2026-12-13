// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"errors"
	"fmt"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/container"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"

	"xorm.io/builder"
)

// ErrTeamGroupScoped is returned when the repositories of a group-scoped team are changed by hand, they follow its groups
var ErrTeamGroupScoped = util.NewInvalidArgumentErrorf("the repositories of a team scoped to groups follow its groups")

// TeamAddRepository adds new repository to team of organization.
func TeamAddRepository(ctx context.Context, t *organization.Team, repo *repo_model.Repository) error {
	if t.IsGroupScoped {
		return ErrTeamGroupScoped
	}
	if repo.OwnerID != t.OrgID {
		return errors.New("repository does not belong to organization")
	} else if organization.HasTeamRepo(ctx, t.OrgID, t.ID, repo.ID) {
		return nil
	}

	if err := db.WithTx(ctx, func(ctx context.Context) error {
		return addRepositoryToTeam(ctx, t, repo)
	}); err != nil {
		return err
	}

	audit.Record(ctx, audit_model.RepositoryCollaboratorTeamAdd, repo, "team", t.Name)

	return nil
}

func addRepositoryToTeam(ctx context.Context, t *organization.Team, repo *repo_model.Repository) (err error) {
	if err = organization.AddTeamRepo(ctx, t.OrgID, t.ID, repo.ID); err != nil {
		return err
	}

	if err = organization.IncrTeamRepoNum(ctx, t.ID); err != nil {
		return fmt.Errorf("update team: %w", err)
	}

	t.NumRepos++

	if err = access_model.RecalculateTeamAccesses(ctx, repo, 0); err != nil {
		return fmt.Errorf("recalculateAccesses: %w", err)
	}

	// Make all team members watch this repo if enabled in global settings
	if setting.Service.AutoWatchNewRepos {
		if err = t.LoadMembers(ctx); err != nil {
			return fmt.Errorf("getMembers: %w", err)
		}
		for _, u := range t.Members {
			if err = repo_model.WatchRepoAuto(ctx, u, repo, true); err != nil {
				return fmt.Errorf("watchRepo: %w", err)
			}
		}
	}

	return nil
}

// AddAllRepositoriesToTeam adds all repositories to the team.
// If the team already has some repositories they will be left unchanged.
func AddAllRepositoriesToTeam(ctx context.Context, t *organization.Team) error {
	if t.IsGroupScoped {
		return ErrTeamGroupScoped
	}
	added := make([]*repo_model.Repository, 0, 5)
	if err := db.WithTx(ctx, func(ctx context.Context) error {
		orgRepos, err := repo_model.GetOrgRepositories(ctx, t.OrgID)
		if err != nil {
			return fmt.Errorf("get org repos: %w", err)
		}

		for _, repo := range orgRepos {
			if !organization.HasTeamRepo(ctx, t.OrgID, t.ID, repo.ID) {
				if err := addRepositoryToTeam(ctx, t, repo); err != nil {
					return fmt.Errorf("AddRepository: %w", err)
				}
				added = append(added, repo)
			}
		}

		return nil
	}); err != nil {
		return err
	}

	for _, repo := range added {
		audit.Record(ctx, audit_model.RepositoryCollaboratorTeamAdd, repo, "team", t.Name)
	}

	return nil
}

// RemoveSpecifiedRepositoriesFromTeam removes all specified repositories from team and recalculates access, ignored if the team includes all repositories
func RemoveSpecifiedRepositoriesFromTeam(ctx context.Context, t *organization.Team) error {
	if t.IncludesAllRepositories {
		return nil
	} else if t.IsGroupScoped {
		return ErrTeamGroupScoped
	}
	return RemoveAllRepositoriesFromTeam(ctx, t)
}

// RemoveAllRepositoriesFromTeam removes all repositories from team and recalculates access, regardless of IncludesAllRepositories
func RemoveAllRepositoriesFromTeam(ctx context.Context, t *organization.Team) error {
	removed, err := db.WithTx2(ctx, func(ctx context.Context) (repo_model.RepositoryList, error) {
		sess := db.GetEngine(ctx)
		repos, err := repo_model.GetTeamRepositories(ctx, &repo_model.SearchTeamRepoOptions{TeamID: t.ID})
		if err != nil {
			return nil, fmt.Errorf("GetTeamRepositories: %w", err)
		}

		// Delete all accesses.
		for _, repo := range repos {
			if err := access_model.RecalculateTeamAccesses(ctx, repo, t.ID); err != nil {
				return nil, err
			}

			// Remove watches from all users and now inaccessible repos
			for _, user := range t.Members {
				has, err := access_model.HasAnyUnitAccess(ctx, user.ID, repo)
				if err != nil {
					return nil, err
				} else if has {
					continue
				}

				if err = repo_model.WatchRepoAuto(ctx, user, repo, false); err != nil {
					return nil, err
				}

				// Remove all IssueWatches a user has subscribed to in the repositories
				if err = issues_model.RemoveIssueWatchersByRepoID(ctx, user.ID, repo.ID); err != nil {
					return nil, err
				}
			}
		}

		// Delete team-repo
		if _, err = sess.Where("team_id=?", t.ID).Delete(new(organization.TeamRepo)); err != nil {
			return nil, err
		}

		t.NumRepos = 0
		if _, err = sess.ID(t.ID).Cols("num_repos").Update(t); err != nil {
			return nil, err
		}
		return repos, nil
	})
	if err != nil {
		return err
	}
	for _, repo := range removed {
		audit.Record(ctx, audit_model.RepositoryCollaboratorTeamRemove, repo, "team", t.Name)
	}
	return nil
}

// RemoveRepositoryFromTeam removes repository from team of organization.
// If the team shall include all repositories the request is ignored.
func RemoveRepositoryFromTeam(ctx context.Context, t *organization.Team, repoID int64) error {
	if !HasRepository(ctx, t, repoID) {
		return nil
	}

	if t.IncludesAllRepositories {
		return nil
	} else if t.IsGroupScoped {
		return ErrTeamGroupScoped
	}

	repo, err := repo_model.GetRepositoryByID(ctx, repoID)
	if err != nil {
		return err
	}

	if err := db.WithTx(ctx, func(ctx context.Context) error {
		return removeRepositoryFromTeam(ctx, t, repo, true)
	}); err != nil {
		return err
	}

	audit.Record(ctx, audit_model.RepositoryCollaboratorTeamRemove, repo, "team", t.Name)

	return nil
}

// removeRepositoryFromTeam removes a repository from a team and recalculates access
// Note: Repository shall not be removed from team if it includes all repositories (unless the repository is deleted)
func removeRepositoryFromTeam(ctx context.Context, t *organization.Team, repo *repo_model.Repository, recalculate bool) (err error) {
	e := db.GetEngine(ctx)
	if err = organization.RemoveTeamRepo(ctx, t.ID, repo.ID); err != nil {
		return err
	}

	t.NumRepos--
	if _, err = e.ID(t.ID).Cols("num_repos").Update(t); err != nil {
		return err
	}

	// Don't need to recalculate when delete a repository from organization.
	if recalculate {
		if err = access_model.RecalculateTeamAccesses(ctx, repo, t.ID); err != nil {
			return err
		}
	}

	teamMembers, err := organization.GetTeamMembers(ctx, &organization.SearchMembersOptions{
		TeamID: t.ID,
	})
	if err != nil {
		return fmt.Errorf("GetTeamMembers: %w", err)
	}
	for _, member := range teamMembers {
		has, err := access_model.HasAnyUnitAccess(ctx, member.ID, repo)
		if err != nil {
			return err
		} else if has {
			continue
		}

		if err = repo_model.WatchRepoAuto(ctx, member, repo, false); err != nil {
			return err
		}

		// Remove all IssueWatches a user has subscribed to in the repositories
		if err := issues_model.RemoveIssueWatchersByRepoID(ctx, member.ID, repo.ID); err != nil {
			return err
		}
	}

	return nil
}

// HasRepository returns true if given repository belong to team.
func HasRepository(ctx context.Context, t *organization.Team, repoID int64) bool {
	return organization.HasTeamRepo(ctx, t.OrgID, t.ID, repoID)
}

type teamRepoChange struct {
	repo  *repo_model.Repository
	added bool
}

// syncTeamGroupRepos adds the repositories of the team's group scope that it lacks, or with removals removes those
// outside it, changing only the difference so that team counters, watches and issue watchers stay right
func syncTeamGroupRepos(ctx context.Context, t *organization.Team, tree *organization.GroupTree, removals bool) ([]teamRepoChange, error) {
	scope, err := organization.LoadGroupScope(ctx, t, tree)
	if err != nil {
		return nil, err
	}
	want := container.Set[int64]{}
	if len(scope) > 0 {
		groupIDs := make([]int64, 0, len(scope))
		for id := range scope {
			groupIDs = append(groupIDs, id)
		}
		var repoIDs []int64
		if err := db.GetEngine(ctx).Table("repository").Where(builder.Eq{"owner_id": t.OrgID}.And(builder.In("group_id", groupIDs))).Cols("id").Find(&repoIDs); err != nil {
			return nil, err
		}
		want.AddMultiple(repoIDs...)
	}
	var haveIDs []int64
	if err := db.GetEngine(ctx).Table("team_repo").Where("team_id = ?", t.ID).Cols("repo_id").Find(&haveIDs); err != nil {
		return nil, err
	}
	have := container.SetOf(haveIDs...)

	var changes []teamRepoChange
	for id := range want {
		if removals || have.Contains(id) {
			continue
		}
		repo, err := repo_model.GetRepositoryByID(ctx, id)
		if err != nil {
			return nil, err
		}
		if err := addRepositoryToTeam(ctx, t, repo); err != nil {
			return nil, err
		}
		changes = append(changes, teamRepoChange{repo: repo, added: true})
	}
	for id := range have {
		if !removals || want.Contains(id) {
			continue
		}
		repo, err := repo_model.GetRepositoryByID(ctx, id)
		if err != nil {
			return nil, err
		}
		if err := removeRepositoryFromTeam(ctx, t, repo, true); err != nil {
			return nil, err
		}
		changes = append(changes, teamRepoChange{repo: repo})
	}
	return changes, nil
}

func recordTeamRepoChanges(ctx context.Context, t *organization.Team, changes []teamRepoChange) {
	for _, c := range changes {
		action := audit_model.RepositoryCollaboratorTeamRemove
		if c.added {
			action = audit_model.RepositoryCollaboratorTeamAdd
		}
		audit.Record(ctx, action, c.repo, "team", t.Name)
	}
}

// SyncGroupScopedTeams brings the repositories of the organization's group-scoped teams in line with their groups,
// after groups moved or a team's groups changed. Pass a team to sync only that one.
func SyncGroupScopedTeams(ctx context.Context, orgID int64, onlyTeam *organization.Team) error {
	type teamChanges struct {
		team    *organization.Team
		changes []teamRepoChange
	}
	all, err := db.WithTx2(ctx, func(ctx context.Context) ([]teamChanges, error) {
		tree, err := organization.LoadGroupTree(ctx, orgID)
		if err != nil {
			return nil, err
		}
		teams := []*organization.Team{onlyTeam}
		if onlyTeam == nil {
			if teams, err = organization.GetGroupScopedTeams(ctx, orgID); err != nil {
				return nil, err
			}
		}
		// all teams gain their repositories before any loses one, so that a member of both teams keeps access, watches and subscriptions
		var all []teamChanges
		for _, removals := range []bool{false, true} {
			for _, t := range teams {
				changes, err := syncTeamGroupRepos(ctx, t, tree, removals)
				if err != nil {
					return nil, err
				}
				all = append(all, teamChanges{team: t, changes: changes})
			}
		}
		return all, nil
	})
	if err != nil {
		return err
	}
	for _, tc := range all {
		recordTeamRepoChanges(ctx, tc.team, tc.changes)
	}
	return nil
}

// syncGroupScopedTeamsForRepo adds the repository to the group-scoped teams covering its group and removes it from the others
func syncGroupScopedTeamsForRepo(ctx context.Context, repo *repo_model.Repository) error {
	teams, err := organization.GetGroupScopedTeams(ctx, repo.OwnerID)
	if err != nil || len(teams) == 0 {
		return err
	}
	tree, err := organization.LoadGroupTree(ctx, repo.OwnerID)
	if err != nil {
		return err
	}
	var leaving []*organization.Team
	for _, t := range teams {
		scope, err := organization.LoadGroupScope(ctx, t, tree)
		if err != nil {
			return err
		}
		has := organization.HasTeamRepo(ctx, t.OrgID, t.ID, repo.ID)
		switch covered := scope[repo.GroupID]; {
		case covered && !has:
			if err := addRepositoryToTeam(ctx, t, repo); err != nil {
				return err
			}
		case !covered && has:
			leaving = append(leaving, t)
		}
	}
	for _, t := range leaving { // after the additions, so that a member of an old and a new team keeps watches and subscriptions
		if err := removeRepositoryFromTeam(ctx, t, repo, true); err != nil {
			return err
		}
	}
	return nil
}
