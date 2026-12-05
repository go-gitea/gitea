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

	ctx.Data["Title"] = ctx.Tr("actions.runners.groups")
	ctx.Data["PageType"] = "runner-groups"
	ctx.Data["PageIsSharedSettingsRunnerGroups"] = true
	ctx.Data["RunnerGroups"] = groups
	ctx.Data["RunnerGroupRunnerCounts"] = runners
	ctx.Data["RunnerGroupRepoCounts"] = repos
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

	ctx.Data["Title"] = ctx.Tr("actions.runners.groups")
	ctx.Data["PageType"] = "runner-group-edit"
	ctx.Data["PageIsSharedSettingsRunnerGroups"] = true
	ctx.Data["RunnerGroup"] = group
	ctx.Data["RunnerGroupRepos"] = repos
	ctx.Data["RunnerGroupCandidates"] = candidates
	ctx.Data["RunnerGroupMemberIDs"] = container.FilterSlice(candidates, func(runner *actions_model.ActionRunner) (int64, bool) {
		return runner.ID, runner.GroupID == group.ID
	})
	ctx.HTML(http.StatusOK, scope.Template)
}

func RunnerGroupEditPost(ctx *context.Context) {
	_, group := runnerGroupInScope(ctx)
	if group == nil {
		return
	}
	repoIDs, repoErr := base.StringsToInt64s(strings.Split(ctx.FormString("repos"), ","))
	runnerIDs, runnerErr := base.StringsToInt64s(strings.Split(ctx.FormString("runners"), ","))
	if err := errors.Join(repoErr, runnerErr); err != nil {
		ctx.HTTPError(http.StatusBadRequest, err.Error())
		return
	}
	switch err := actions_model.UpdateRunnerGroup(ctx, group, ctx.FormString("repo_access") == "all", repoIDs, runnerIDs); {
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
