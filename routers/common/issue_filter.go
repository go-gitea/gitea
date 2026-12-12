// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	stdCtx "context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	issue_indexer "gitea.dev/modules/indexer/issues"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"
	"gitea.dev/services/context"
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
}

// SearchIssuesRepoIDs resolves the repository filter of an issue search. allPublic makes the indexer
// match everything its own is_public covers (modules/indexer/issues/util.go), so repoIDs omits those.
func SearchIssuesRepoIDs(ctx stdCtx.Context, opts SearchIssuesRepoIDsOptions) (repoIDs []int64, allPublic bool, err error) {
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
	cond := repo_model.SearchRepositoryCondition(searchOpts)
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

// GetUserIDForFilter resolves an optional username query parameter to a user ID.
func GetUserIDForFilter(ctx *context.Base, queryName string) (int64, error) {
	userName := ctx.FormString(queryName)
	if userName == "" {
		return 0, nil
	}
	user, err := user_model.GetUserByName(ctx, userName)
	if err != nil {
		return 0, err
	}
	return user.ID, nil
}

// BuildRepoIssueSearchOptions parses common repository issue-list query parameters into issue_indexer.SearchOptions.
// When status is 0 and err is non-nil, the caller should handle err via its Auto error mapper (e.g. ErrUserNotExist -> 404).
func BuildRepoIssueSearchOptions(ctx *context.Base, repo *repo_model.Repository, perm access_model.Permission, paginator *db.ListOptions, parseLabels bool) (*issue_indexer.SearchOptions, int, error) {
	before, since, err := context.GetQueryBeforeSince(ctx)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}

	isClosed := ParseIssueFilterStateIsClosed(ctx.FormString("state"))
	keyword := ctx.FormTrim("q")

	var labelIDs []int64
	if parseLabels {
		if labelsParam := ctx.FormTrim("labels"); labelsParam != "" {
			labelIDs, err = issues_model.GetLabelIDsInRepoByNames(ctx, repo.ID, strings.Split(labelsParam, ","))
			if err != nil {
				return nil, http.StatusInternalServerError, err
			}
		}
	}

	var mileIDs []int64
	if part := strings.Split(ctx.FormString("milestones"), ","); len(part) > 0 {
		for _, m := range part {
			// uses names and falls back to ids; non-existent milestones are discarded
			mile, err := issues_model.GetMilestoneByRepoIDANDName(ctx, repo.ID, m)
			if err == nil {
				mileIDs = append(mileIDs, mile.ID)
				continue
			}
			if !issues_model.IsErrMilestoneNotExist(err) {
				return nil, http.StatusInternalServerError, err
			}
			id, err := strconv.ParseInt(m, 10, 64)
			if err != nil {
				continue
			}
			mile, err = issues_model.GetMilestoneByRepoID(ctx, repo.ID, id)
			if err == nil {
				mileIDs = append(mileIDs, mile.ID)
				continue
			}
			if !issues_model.IsErrMilestoneNotExist(err) {
				return nil, http.StatusInternalServerError, err
			}
		}
	}

	isPull, ok := ParseIssueFilterTypeIsPullWithPermission(perm, ctx.FormString("type"))
	if !ok {
		return nil, http.StatusForbidden, util.NewPermissionDeniedErrorf("no permission to read issues or pulls")
	}

	createdByID, err := GetUserIDForFilter(ctx, "created_by")
	if err != nil {
		return nil, 0, err
	}
	assignedByID, err := GetUserIDForFilter(ctx, "assigned_by")
	if err != nil {
		return nil, 0, err
	}
	mentionedByID, err := GetUserIDForFilter(ctx, "mentioned_by")
	if err != nil {
		return nil, 0, err
	}

	searchOpt := &issue_indexer.SearchOptions{
		Paginator: paginator,
		Keyword:   keyword,
		RepoIDs:   []int64{repo.ID},
		IsPull:    isPull,
		IsClosed:  isClosed,
		SortBy:    issue_indexer.SortByCreatedDesc,
	}
	if since != 0 {
		searchOpt.UpdatedAfterUnix = optional.Some(since)
	}
	if before != 0 {
		searchOpt.UpdatedBeforeUnix = optional.Some(before)
	}
	if len(labelIDs) == 1 && labelIDs[0] == 0 {
		searchOpt.NoLabelOnly = true
	} else {
		for _, labelID := range labelIDs {
			if labelID > 0 {
				searchOpt.IncludedLabelIDs = append(searchOpt.IncludedLabelIDs, labelID)
			} else {
				searchOpt.ExcludedLabelIDs = append(searchOpt.ExcludedLabelIDs, -labelID)
			}
		}
	}
	if len(mileIDs) == 1 && mileIDs[0] == db.NoConditionID {
		searchOpt.MilestoneIDs = []int64{0}
	} else {
		searchOpt.MilestoneIDs = mileIDs
	}
	if createdByID > 0 {
		searchOpt.PosterID = strconv.FormatInt(createdByID, 10)
	}
	if assignedByID > 0 {
		searchOpt.AssigneeID = strconv.FormatInt(assignedByID, 10)
	}
	if mentionedByID > 0 {
		searchOpt.MentionID = optional.Some(mentionedByID)
	}

	return searchOpt, 0, nil
}

// ParseRepoSearchOptions parses repository search query parameters shared by web JSON and API search handlers.
func ParseRepoSearchOptions(ctx *context.Base, actor *user_model.User, isSigned bool, listOpts db.ListOptions) (repo_model.SearchRepoOptions, error) {
	opts := repo_model.SearchRepoOptions{
		ListOptions:        listOpts,
		Actor:              actor,
		Keyword:            ctx.FormTrim("q"),
		OwnerID:            ctx.FormInt64("uid"),
		PriorityOwnerID:    ctx.FormInt64("priority_owner_id"),
		TeamID:             ctx.FormInt64("team_id"),
		TopicOnly:          ctx.FormBool("topic"),
		Collaborate:        optional.None[bool](),
		Private:            isSigned && (ctx.FormString("private") == "" || ctx.FormBool("private")),
		Template:           optional.None[bool](),
		StarredByID:        ctx.FormInt64("starredBy"),
		IncludeDescription: ctx.FormBool("includeDesc"),
	}

	if ctx.FormString("template") != "" {
		opts.Template = optional.Some(ctx.FormBool("template"))
	}
	if ctx.FormBool("exclusive") {
		opts.Collaborate = optional.Some(false)
	}

	switch mode := ctx.FormString("mode"); mode {
	case "source":
		opts.Fork = optional.Some(false)
		opts.Mirror = optional.Some(false)
	case "fork":
		opts.Fork = optional.Some(true)
	case "mirror":
		opts.Mirror = optional.Some(true)
	case "collaborative":
		opts.Mirror = optional.Some(false)
		opts.Collaborate = optional.Some(true)
	case "":
	default:
		return opts, fmt.Errorf("Invalid search mode: %q", mode)
	}

	if ctx.FormString("archived") != "" {
		opts.Archived = optional.Some(ctx.FormBool("archived"))
	}
	if ctx.FormString("is_private") != "" {
		opts.IsPrivate = optional.Some(ctx.FormBool("is_private"))
	}

	if sortMode := ctx.FormString("sort"); sortMode != "" {
		sortOrder := ctx.FormString("order")
		if sortOrder == "" {
			sortOrder = "asc"
		}
		searchModeMap, ok := repo_model.OrderByMap[sortOrder]
		if !ok {
			return opts, fmt.Errorf("Invalid sort order: %q", sortOrder)
		}
		orderBy, ok := searchModeMap[sortMode]
		if !ok {
			return opts, fmt.Errorf("Invalid sort mode: %q", sortMode)
		}
		opts.OrderBy = orderBy
	}

	return opts, nil
}
