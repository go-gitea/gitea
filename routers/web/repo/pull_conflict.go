// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"net/http"
	"path"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/services/context"
	pull_service "gitea.dev/services/pull"
)

const tplPullConflicts templates.TplName = "repo/pulls/conflicts"

// getPullForConflictResolution returns the pull request when the doer can resolve its conflicts online
func getPullForConflictResolution(ctx *context.Context) (*issues_model.Issue, bool) {
	issue, ok := getPullInfo(ctx)
	if !ok {
		return nil, false
	}
	if issue.IsClosed {
		ctx.NotFound()
		return nil, false
	}
	canResolve, err := pull_service.CanResolveConflicts(ctx, issue.PullRequest, ctx.Doer, ctx.Repo.Permission)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, false
	} else if !canResolve {
		ctx.NotFound()
		return nil, false
	}
	return issue, true
}

// ViewPullConflicts renders the page to resolve the conflicts of a pull request
func ViewPullConflicts(ctx *context.Context) {
	issue, ok := getPullForConflictResolution(ctx)
	if !ok {
		return
	}
	conflicts, err := pull_service.GetConflictedFiles(ctx, issue.PullRequest)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if len(conflicts.Files) == 0 {
		ctx.Redirect(issue.Link())
		return
	}

	ctx.Data["Title"] = ctx.Locale.TrString("repo.pulls.conflict_resolution_link")
	ctx.Data["PageIsPullList"] = true
	ctx.Data["PullLink"] = issue.Link()
	ctx.Data["PullRequest"] = issue.PullRequest
	ctx.Data["Conflicts"] = conflicts
	ctx.Data["CodeEditorConfig"] = CodeEditorConfig{
		Filename:           path.Base(conflicts.Files[0]),
		Autofocus:          true,
		LineWrapExtensions: setting.Repository.Editor.LineWrapExtensions,
	}
	ctx.HTML(http.StatusOK, tplPullConflicts)
}

// GetPullConflictedFile responds the content of a conflicted file, the conflicts are marked in the content
func GetPullConflictedFile(ctx *context.Context) {
	issue, ok := getPullForConflictResolution(ctx)
	if !ok {
		return
	}
	content, err := pull_service.GetConflictedFileContent(ctx, issue.PullRequest, ctx.FormString("path"))
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	ctx.JSON(http.StatusOK, map[string]string{"content": content})
}

type pullConflictsResolution struct {
	HeadCommitID string `json:"head_commit_id"`
	BaseCommitID string `json:"base_commit_id"`
	Files        []struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	} `json:"files"`
}

// ResolvePullConflicts merges the base branch into the head branch with the resolved files
func ResolvePullConflicts(ctx *context.Context) {
	issue, ok := getPullForConflictResolution(ctx)
	if !ok {
		return
	}
	var req pullConflictsResolution
	if err := json.NewDecoder(ctx.Req.Body).Decode(&req); err != nil {
		ctx.JSONError(err.Error())
		return
	}
	resolution := &pull_service.ConflictResolution{
		HeadCommitID: req.HeadCommitID,
		BaseCommitID: req.BaseCommitID,
		Files:        make(map[string]string, len(req.Files)),
	}
	for _, f := range req.Files {
		resolution.Files[f.Path] = f.Content
	}
	if err := pull_service.ResolveConflicts(issue.PullRequest, ctx.Doer, resolution); err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	ctx.Flash.Success(ctx.Tr("repo.pulls.update_branch_success"))
	ctx.JSONRedirect(issue.Link())
}
