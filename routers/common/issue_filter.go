// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"context"
	"slices"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

func ParseIssueFilterStateIsClosed(state string) optional.Option[bool] {
	switch state {
	case "all":
		return optional.None[bool]()
	case "closed":
		return optional.Some(true)
	case "", "open":
		return optional.Some(false)
	default:
		return optional.Some(false) // unknown state, undefined behavior
	}
}

func ParseIssueFilterTypeIsPull(typ string) optional.Option[bool] {
	return optional.FromMapLookup(map[string]bool{"pulls": true, "issues": false}, typ)
}

func ParseIssueFilterTypeIsPullWithPermission(userPerm access_model.Permission, typ string) (optional.Option[bool], bool) {
	typeIssues, typePulls := "issues", "pulls"
	canReadIssues := userPerm.CanRead(unit.TypeIssues)
	canReadPulls := userPerm.CanRead(unit.TypePullRequests)
	switch {
	case canReadIssues && canReadPulls:
		return ParseIssueFilterTypeIsPull(typ), true
	case typ == typeIssues && canReadIssues:
		return optional.Some(false), true
	case typ == typePulls && canReadPulls:
		return optional.Some(true), true
	default:
		isPull := ParseIssueFilterTypeIsPull(typ)
		if isPull.Has() {
			if (isPull.Value() && canReadPulls) || (!isPull.Value() && canReadIssues) {
				// explicitly specified a type that the user can read, so return it
				return isPull, true
			}
		} else if canReadIssues || canReadPulls {
			// no type specified, so return the type the user can read
			return optional.Some(canReadPulls), true
		}
		return optional.None[bool](), false
	}
}

type SearchIssuesRepoIDsOptions struct {
	Doer      *user_model.User
	OwnerName string
	TeamName  string
	IsPull    optional.Option[bool]
}

// SearchIssuesRepoIDs resolves the repository filter of an issue search. allPublic makes the indexer
// match everything its own is_public covers (modules/indexer/issues/util.go), so repoIDs omits those.
func SearchIssuesRepoIDs(ctx context.Context, opts SearchIssuesRepoIDsOptions) (repoIDs []int64, allPublic bool, err error) {
	searchOpts := repo_model.SearchRepoOptions{
		Private:     opts.Doer != nil,
		Collaborate: optional.None[bool](),
		Actor:       opts.Doer,
	}
	if opts.OwnerName != "" {
		owner, err := user_model.GetUserByName(ctx, opts.OwnerName)
		if err != nil {
			return nil, false, err
		}
		searchOpts.OwnerID = owner.ID
		searchOpts.Collaborate = optional.Some(false)
	}
	if opts.TeamName != "" {
		if opts.OwnerName == "" {
			return nil, false, util.NewInvalidArgumentErrorf("owner organisation is required for filtering on team")
		}
		team, err := organization.GetTeam(ctx, searchOpts.OwnerID, opts.TeamName)
		if err != nil {
			return nil, false, err
		}
		searchOpts.TeamID = team.ID
	}

	// SearchRepoOptions.AllPublic and AllLimited only apply under an owner filter, so the indexer covers them
	allPublic = opts.OwnerName == ""
	cond := repo_model.IssuesOrPullsRepoCondition(searchOpts, opts.IsPull)
	if allPublic {
		if !user_model.DoerCanViewPrivate(opts.Doer) {
			return []int64{0}, allPublic, nil // sees nothing beyond is_public, so skip the query
		}
		cond = cond.And(repo_model.NotPublicRepoUnderPublicOwnerCond()) // enumerating them scales with the instance
	}
	repoIDs, err = repo_model.SearchRepositoryIDsByCondition(ctx, cond)
	if err != nil {
		return nil, false, err
	}
	if len(repoIDs) == 0 {
		// no repos found, don't let the indexer return all repos
		repoIDs = []int64{0}
	}

	return repoIDs, allPublic, nil
}

// GetSearchedIssues loads the search results the doer can read, because neither the repository IDs
// of an untyped search nor the indexer's is_public know which of the two units is readable.
func GetSearchedIssues(ctx context.Context, doer *user_model.User, issueIDs []int64) (issues_model.IssueList, error) {
	if len(issueIDs) == 0 {
		return issues_model.IssueList{}, nil
	}
	repoOpts := repo_model.SearchRepoOptions{Private: doer != nil, Actor: doer}
	readableIDs, _, err := issues_model.IssueIDs(ctx, &issues_model.IssuesOptions{
		IssueIDs: issueIDs,
		RepoCond: builder.Or(
			builder.Eq{"issue.is_pull": false}.And(repo_model.IssuesOrPullsRepoCondition(repoOpts, optional.Some(false))),
			builder.Eq{"issue.is_pull": true}.And(repo_model.IssuesOrPullsRepoCondition(repoOpts, optional.Some(true))),
		),
	})
	if err != nil {
		return nil, err
	}
	readable := container.SetOf(readableIDs...)
	return issues_model.GetIssuesByIDs(ctx, slices.DeleteFunc(issueIDs, func(id int64) bool { return !readable.Contains(id) }), true)
}
