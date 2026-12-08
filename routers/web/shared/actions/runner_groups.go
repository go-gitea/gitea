// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	"gitea.dev/modules/base"
	"gitea.dev/modules/container"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	"gitea.dev/services/context"
)

func RunnerGroups(ctx *context.Context) {
	scope, err := getSettingsScope(ctx)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	groups, err := actions_model.FindRunnerGroups(ctx, scope.OwnerID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	runners, repos, err := actions_model.CountRunnerGroupUsage(ctx, scope.OwnerID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	var sameNameCounts map[int64]int64
	if scope.OwnerID == 0 {
		if sameNameCounts, err = actions_model.CountSameNameOwnerGroups(ctx, groups); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	ctx.Data["Title"] = ctx.Tr("actions.runners.groups")
	ctx.Data["PageType"] = "runner-groups"
	ctx.Data["PageIsSharedSettingsRunnerGroups"] = true
	ctx.Data["RunnerGroups"] = groups
	ctx.Data["RunnerGroupRunnerCounts"] = runners
	ctx.Data["RunnerGroupRepoCounts"] = repos
	ctx.Data["SameNameOwnerGroupCounts"] = sameNameCounts
	ctx.HTML(http.StatusOK, scope.Template)
}

func RunnerGroupCreate(ctx *context.Context) {
	scope, err := getSettingsScope(ctx)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	switch group, err := actions_model.CreateRunnerGroup(ctx, scope.OwnerID, ctx.FormTrim("name")); {
	case err == nil:
		audit.RecordScopedByID(ctx, group.OwnerID, 0, audit.RunnerGroupAdd, "runner_group", group.Name)
		ctx.JSONRedirect(fmt.Sprintf("%s/runner-groups/%d", scope.LinkPrefix, group.ID))
	case errors.Is(err, util.ErrInvalidArgument):
		ctx.JSONError(ctx.Tr("actions.runners.groups.name_invalid"))
	case errors.Is(err, util.ErrAlreadyExist):
		ctx.JSONError(ctx.Tr("actions.runners.groups.name_taken"))
	default:
		ctx.ServerErrorAuto(err)
	}
}

func RunnerGroupEdit(ctx *context.Context) {
	scope, group := runnerGroupInScope(ctx)
	if group == nil {
		return
	}

	repos, err := actions_model.FindRunnerGroupRepos(ctx, group)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	candidates, err := actions_model.FindRunnerGroupCandidates(ctx, group.OwnerID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if err := actions_model.RunnerList(candidates).LoadGroups(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if group.OwnerID == 0 && !loadSameNameOwnerGroups(ctx, group) {
		return
	}
	token, err := actions_model.GetOrCreateActiveRunnerGroupToken(ctx, group)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.Data["Title"] = ctx.Tr("actions.runners.groups")
	ctx.Data["PageType"] = "runner-group-edit"
	ctx.Data["PageIsSharedSettingsRunnerGroups"] = true
	ctx.Data["RunnerGroup"] = group
	ctx.Data["RunnerGroupRepos"] = repos
	ctx.Data["RunnerGroupCandidates"] = candidates
	ctx.Data["RegistrationToken"] = token.Token
	ctx.Data["RunnerGroupMemberIDs"] = container.FilterSlice(candidates, func(runner *actions_model.ActionRunner) (int64, bool) {
		return runner.ID, runner.GroupID == group.ID
	})
	ctx.HTML(http.StatusOK, scope.Template)
}

// loadSameNameOwnerGroups lists the owner groups that take precedence over a global group for their owner's repositories
func loadSameNameOwnerGroups(ctx *context.Context, group *actions_model.ActionRunnerGroup) bool {
	opts := db.ListOptions{Page: max(ctx.FormInt("page"), 1), PageSize: setting.UI.Admin.UserPagingNum}
	ownerGroups, total, err := actions_model.FindSameNameOwnerGroups(ctx, group, opts)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return false
	}
	ctx.Data["SameNameOwnerGroups"] = ownerGroups
	ctx.Data["SameNameOwnerGroupTotal"] = total
	ctx.Data["Page"] = context.NewPagerBuilder(ctx).TotalCount(total).PerPageLimit(opts.PageSize).CurPage(opts.Page).Build()
	return true
}

func RunnerGroupEditPost(ctx *context.Context) {
	_, group := runnerGroupInScope(ctx)
	if group == nil {
		return
	}
	repoIDs, repoErr := base.StringsToInt64s(strings.Split(ctx.FormString("repos"), ","))
	runnerIDs, runnerErr := base.StringsToInt64s(strings.Split(ctx.FormString("runners"), ","))
	oldRunnerIDs, oldRunnerErr := base.StringsToInt64s(strings.Split(ctx.FormString("old_runners"), ","))
	if err := errors.Join(repoErr, runnerErr, oldRunnerErr); err != nil {
		ctx.HTTPError(http.StatusBadRequest, err.Error())
		return
	}
	// only apply the changes made on the page, runners may join or leave the group while it is open
	addRunnerIDs, removeRunnerIDs := container.SetOf(runnerIDs...), container.SetOf(oldRunnerIDs...)
	addRunnerIDs.RemoveFromSlice(oldRunnerIDs)
	removeRunnerIDs.RemoveFromSlice(runnerIDs)
	switch err := actions_model.UpdateRunnerGroup(ctx, group, ctx.FormString("repo_access") == "all", repoIDs, addRunnerIDs.Values(), removeRunnerIDs.Values()); {
	case err == nil:
		audit.RecordScopedByID(ctx, group.OwnerID, 0, audit.RunnerGroupUpdate, "runner_group", group.Name)
		ctx.Flash.Success(ctx.Tr("actions.runners.groups.update_success"))
		ctx.JSONRedirect("")
	case errors.Is(err, util.ErrPermissionDenied):
		ctx.JSONError(ctx.Tr("actions.runners.groups.target_invalid"))
	default:
		ctx.ServerErrorAuto(err)
	}
}

func RunnerGroupDelete(ctx *context.Context) {
	scope, group := runnerGroupInScope(ctx)
	if group == nil {
		return
	}
	switch err := actions_model.DeleteRunnerGroup(ctx, group); {
	case err == nil:
		audit.RecordScopedByID(ctx, group.OwnerID, 0, audit.RunnerGroupRemove, "runner_group", group.Name)
		ctx.Flash.Success(ctx.Tr("actions.runners.groups.delete_success"))
		ctx.JSONRedirect(scope.LinkPrefix + "/runner-groups")
	case errors.Is(err, util.ErrInvalidArgument):
		ctx.JSONError(ctx.Tr("actions.runners.groups.delete_not_empty"))
	default:
		ctx.ServerErrorAuto(err)
	}
}

func RunnerGroupResetRegistrationToken(ctx *context.Context) {
	_, group := runnerGroupInScope(ctx)
	if group == nil {
		return
	}
	if _, err := actions_model.NewRunnerGroupToken(ctx, group); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	audit.RecordScopedByID(ctx, group.OwnerID, 0, audit.RunnerToken, "runner_group", group.Name)
	ctx.Flash.Success(ctx.Tr("actions.runners.reset_registration_token_success"))
	ctx.JSONRedirect("")
}

func runnerGroupInScope(ctx *context.Context) (*settingsScope, *actions_model.ActionRunnerGroup) {
	scope, err := getSettingsScope(ctx)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}
	group, _, err := db.GetByID[actions_model.ActionRunnerGroup](ctx, ctx.PathParamInt64("groupid"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}
	if group == nil || group.OwnerID != scope.OwnerID {
		ctx.NotFound()
		return nil, nil
	}
	return scope, group
}
