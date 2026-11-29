// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"errors"
	"fmt"

	advisory_model "gitea.dev/models/advisory"
	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/setting"
	"gitea.dev/services/audit"
)

// TeamAddRepository adds new repository to team of organization.
func TeamAddRepository(ctx context.Context, t *organization.Team, repo *repo_model.Repository) error {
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
			if repo.IsPrivate {
				if err := advisory_model.DeleteTeamCollaboratorByRepoID(ctx, t.ID, repo.ID); err != nil {
					return nil, err
				}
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
		for _, repo := range repos {
			if err := ReconsiderAdvisoryCollaborators(ctx, repo); err != nil {
				return nil, err
			}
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

	// teams need the repository to collaborate on advisories of private repositories only
	if repo.IsPrivate {
		if err = advisory_model.DeleteTeamCollaboratorByRepoID(ctx, t.ID, repo.ID); err != nil {
			return err
		}
	}

	// Don't need to recalculate when delete a repository from organization.
	if recalculate {
		if err = access_model.RecalculateTeamAccesses(ctx, repo, t.ID); err != nil {
			return err
		}
		if err = ReconsiderAdvisoryCollaborators(ctx, repo); err != nil {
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
