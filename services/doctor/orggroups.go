// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package doctor

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
	"gitea.dev/services/namespace"
	repo_service "gitea.dev/services/repository"

	"xorm.io/builder"
)

// orgGroupProblems finds inconsistent organization groups. With autofix it only recomputes cached group paths,
// drops redirects to missing groups and resyncs group-scoped teams with their groups, which are the source of truth;
// everything else changes access or names and is left to an admin.
func orgGroupProblems(ctx context.Context, autofix bool) (problems []string, fixed int, err error) {
	c := &orgGroupChecker{autofix: autofix, trees: map[int64]*organization.GroupTree{}}
	for _, check := range []func(context.Context) error{c.checkGroups, c.checkRepos, c.checkTopLevelNames, c.checkRedirects, c.checkTeamGroups, c.checkTeamGroupRepos} {
		if err := check(ctx); err != nil {
			return nil, 0, err
		}
	}
	return c.problems, c.fixed, nil
}

type orgGroupChecker struct {
	autofix  bool
	problems []string
	fixed    int
	trees    map[int64]*organization.GroupTree // of the owners that are organizations
}

func (c *orgGroupChecker) report(format string, args ...any) {
	c.problems = append(c.problems, fmt.Sprintf(format, args...))
}

func (c *orgGroupChecker) checkGroups(ctx context.Context) error {
	var groups []*organization.Group
	if err := db.GetEngine(ctx).OrderBy("id").Find(&groups); err != nil {
		return err
	}
	byOwner := map[int64][]*organization.Group{}
	for _, g := range groups {
		byOwner[g.OwnerID] = append(byOwner[g.OwnerID], g)
	}
	var orgIDs []int64
	if err := db.GetEngine(ctx).Table("`user`").In("id", slices.Collect(maps.Keys(byOwner))).And("type = ?", user_model.UserTypeOrganization).Cols("id").Find(&orgIDs); err != nil {
		return err
	}
	isOrg := container.SetOf(orgIDs...)
	for ownerID, owned := range byOwner {
		if !isOrg.Contains(ownerID) {
			c.report("%d groups belong to owner %d, which is not an organization", len(owned), ownerID)
			continue
		}
		tree := organization.NewGroupTree(owned)
		c.trees[ownerID] = tree
		for _, g := range owned {
			switch chain := tree.Ancestors(g.ID); {
			case chain == nil:
				c.report("group %d of owner %d has a missing or cyclic parent chain", g.ID, ownerID)
			case len(chain) > organization.GroupMaxDepth:
				c.report("group %d of owner %d is nested %d levels deep, more than %d", g.ID, ownerID, len(chain), organization.GroupMaxDepth)
			case !g.IsPrivate() && namespace.InPrivateGroup(tree, g.ParentID):
				c.report("public group %d of owner %d is inside a private group", g.ID, ownerID)
			}
		}
	}
	return nil
}

func (c *orgGroupChecker) checkRepos(ctx context.Context) error {
	var repos []*repo_model.Repository
	if err := db.GetEngine(ctx).Where("group_id <> 0").Cols("id", "owner_id", "lower_name", "group_id", "group_path", "is_private").Find(&repos); err != nil {
		return err
	}
	var privateRepoIDs []int64
	for _, repo := range repos {
		tree := c.trees[repo.OwnerID]
		if tree == nil || tree.Get(repo.GroupID) == nil || tree.Ancestors(repo.GroupID) == nil {
			c.report("repository %d is in group %d, which does not exist for its owner %d", repo.ID, repo.GroupID, repo.OwnerID)
			continue
		}
		if err := c.checkRepoGroupPath(ctx, repo, tree.Path(repo.GroupID)); err != nil {
			return err
		}
		if namespace.InPrivateGroup(tree, repo.GroupID) {
			if !repo.IsPrivate {
				c.report("public repository %d is inside a private group", repo.ID)
			}
			privateRepoIDs = append(privateRepoIDs, repo.ID)
		}
		for _, g := range tree.Children(repo.GroupID) {
			if g.LowerName == repo.LowerName {
				c.report("repository %d and group %d share the name %q in the same group", repo.ID, g.ID, repo.LowerName)
			}
		}
	}
	return c.checkPublicUnitsInPrivateGroups(ctx, privateRepoIDs)
}

func (c *orgGroupChecker) checkRepoGroupPath(ctx context.Context, repo *repo_model.Repository, wantPath string) error {
	if repo.GroupPath == wantPath {
		return nil
	}
	if !c.autofix {
		c.report("repository %d has group path %q instead of %q", repo.ID, repo.GroupPath, wantPath)
		return nil
	}
	if err := repo_model.SetRepositoryGroup(ctx, repo, repo.GroupID, wantPath); err != nil {
		return err
	}
	c.fixed++
	return nil
}

func (c *orgGroupChecker) checkPublicUnitsInPrivateGroups(ctx context.Context, privateRepoIDs []int64) error {
	if len(privateRepoIDs) == 0 {
		return nil
	}
	for chunk := range slices.Chunk(privateRepoIDs, db.DefaultMaxInSize) { // one list of all would exceed the parameter limit of some databases
		var publicUnitRepoIDs []int64
		if err := db.GetEngine(ctx).Table("repo_unit").In("repo_id", chunk).
			And(builder.Gt{"anonymous_access_mode": 0}.Or(builder.Gt{"everyone_access_mode": 0})).
			Distinct("repo_id").Find(&publicUnitRepoIDs); err != nil {
			return err
		}
		for _, id := range publicUnitRepoIDs {
			c.report("repository %d grants public access although it is inside a private group", id)
		}
	}
	return nil
}

func (c *orgGroupChecker) checkTopLevelNames(ctx context.Context) error {
	for ownerID, tree := range c.trees {
		topNames := make([]string, 0, len(tree.Children(0)))
		for _, g := range tree.Children(0) {
			topNames = append(topNames, g.LowerName)
		}
		if len(topNames) == 0 {
			continue
		}
		var clashes []string
		if err := db.GetEngine(ctx).Table("repository").Where("owner_id = ?", ownerID).In("lower_name", topNames).Cols("lower_name").Find(&clashes); err != nil {
			return err
		}
		for _, name := range clashes {
			c.report("a repository of owner %d shares the name %q with a top-level group", ownerID, name)
		}
	}
	return nil
}

func (c *orgGroupChecker) checkRedirects(ctx context.Context) error {
	var redirects []*organization.GroupRedirect
	if err := db.GetEngine(ctx).Find(&redirects); err != nil {
		return err
	}
	for _, r := range redirects {
		tree := c.trees[r.OwnerID]
		switch {
		case tree == nil || tree.Get(r.GroupID) == nil:
			if err := c.dropRedirect(ctx, r); err != nil {
				return err
			}
		case r.ParentID != 0 && tree.Get(r.ParentID) == nil:
			c.report("group redirect %d is inside group %d, which does not exist for owner %d", r.ID, r.ParentID, r.OwnerID)
		}
	}
	return nil
}

func (c *orgGroupChecker) dropRedirect(ctx context.Context, r *organization.GroupRedirect) error {
	if !c.autofix {
		c.report("group redirect %d points to group %d, which does not exist for owner %d", r.ID, r.GroupID, r.OwnerID)
		return nil
	}
	if _, err := db.GetEngine(ctx).ID(r.ID).Delete(new(organization.GroupRedirect)); err != nil {
		return err
	}
	c.fixed++
	return nil
}

func (c *orgGroupChecker) checkTeamGroups(ctx context.Context) error {
	var teamGroups []*organization.TeamGroup
	if err := db.GetEngine(ctx).Find(&teamGroups); err != nil {
		return err
	}
	teamIDs := make([]int64, 0, len(teamGroups))
	for _, tg := range teamGroups {
		teamIDs = append(teamIDs, tg.TeamID)
	}
	teams := map[int64]*organization.Team{}
	if err := db.GetEngine(ctx).In("id", teamIDs).Find(&teams); err != nil {
		return err
	}
	for _, tg := range teamGroups {
		team := teams[tg.TeamID]
		switch tree := c.trees[tg.OrgID]; {
		case team == nil || team.OrgID != tg.OrgID:
			c.report("team group %d belongs to team %d, which does not exist in organization %d", tg.ID, tg.TeamID, tg.OrgID)
		case !team.IsGroupScoped:
			c.report("team %d has groups assigned but is not scoped to groups", team.ID)
		case tree == nil || tree.Get(tg.GroupID) == nil:
			c.report("team %d is scoped to group %d, which does not exist in organization %d", team.ID, tg.GroupID, tg.OrgID)
		}
	}
	var mixedTeams []int64
	if err := db.GetEngine(ctx).Table("team").Where("is_group_scoped = ? AND includes_all_repositories = ?", true, true).Cols("id").Find(&mixedTeams); err != nil {
		return err
	}
	for _, id := range mixedTeams {
		c.report("team %d is scoped to groups and also includes all repositories", id)
	}
	return nil
}

// checkTeamGroupRepos finds group-scoped teams whose repositories differ from those in their groups,
// which concurrent changes of a team's groups and of repository places can leave behind
func (c *orgGroupChecker) checkTeamGroupRepos(ctx context.Context) error {
	repair := c.autofix && len(c.problems) == 0 // a resync changes access, so only on otherwise consistent data
	var teams []*organization.Team
	if err := db.GetEngine(ctx).Where("is_group_scoped = ?", true).OrderBy("id").Find(&teams); err != nil {
		return err
	}
	for _, t := range teams {
		tree := c.trees[t.OrgID]
		if tree == nil {
			tree = organization.NewGroupTree(nil)
		}
		scope, err := organization.LoadGroupScope(ctx, t, tree)
		if err != nil {
			return err
		}
		var want []int64
		if len(scope) > 0 {
			if err := db.GetEngine(ctx).Table("repository").Where(builder.Eq{"owner_id": t.OrgID}.And(builder.In("group_id", slices.Collect(maps.Keys(scope))))).Cols("id").Find(&want); err != nil {
				return err
			}
		}
		var have []int64
		if err := db.GetEngine(ctx).Table("team_repo").Where("team_id = ?", t.ID).Cols("repo_id").Find(&have); err != nil {
			return err
		}
		wantSet, haveSet := container.SetOf(want...), container.SetOf(have...)
		missing, extra := 0, 0
		for id := range wantSet {
			missing += util.Iif(haveSet.Contains(id), 0, 1)
		}
		for id := range haveSet {
			extra += util.Iif(wantSet.Contains(id), 0, 1)
		}
		switch {
		case missing+extra == 0:
		case !repair:
			c.report("team %d lacks %d and has %d extra repositories for its groups", t.ID, missing, extra)
		default:
			if err := repo_service.SyncGroupScopedTeams(ctx, t.OrgID, t); err != nil {
				return err
			}
			c.fixed++
		}
	}
	return nil
}

func checkOrgGroups(ctx context.Context, logger log.Logger, autofix bool) error {
	problems, fixed, err := orgGroupProblems(ctx, autofix)
	if err != nil {
		logger.Critical("Unable to check organization groups: %v", err)
		return err
	}
	for _, p := range problems {
		logger.Warn("%s", p)
	}
	if fixed > 0 {
		logger.Info("Fixed %d group paths, group redirects and group-scoped teams", fixed)
	}
	if len(problems) > 0 && !autofix {
		logger.Warn("Found %d problems with organization groups; group paths, redirects and group-scoped teams can be fixed with --fix", len(problems))
	}
	return nil
}

func init() {
	Register(&Check{
		Title:     "Check consistency of organization groups",
		Name:      "check-org-groups",
		IsDefault: false,
		Run:       checkOrgGroups,
		Priority:  5,
	})
}
