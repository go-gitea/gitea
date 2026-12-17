// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"crypto/hmac"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	"gitea.dev/models/renderhelper"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	actions_module "gitea.dev/modules/actions"
	"gitea.dev/modules/httplib"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/routers/common"
	"gitea.dev/services/context"
	pull_service "gitea.dev/services/pull"
)

const tplPullArtifacts templates.TplName = "repo/pulls/artifacts"

type pullArtifactItem struct {
	Artifact     *pull_model.Artifact
	Creator      *user_model.User
	CommitOID    string
	CommitStatus *pull_service.ArtifactCommitStatus // nil when the head commit is unknown, like for a broken pull request
	Link         string
	Selected     bool
}

type pullArtifactSelected struct {
	Item         *pullArtifactItem
	Updater      *user_model.User // published the latest version
	RenderedBody template.HTML
	PreviewLink  string // for embedded_html, loaded in a sandboxed frame
}

func pullArtifactLink(issueLink string, number int64) string {
	return fmt.Sprintf("%s/artifacts/%d", issueLink, number)
}

// ViewPullArtifacts shows the artifacts tab of a pull request
func ViewPullArtifacts(ctx *context.Context) {
	if !setting.Repository.PullRequest.EnableArtifacts {
		ctx.NotFound()
		return
	}
	ctx.Data["PageIsPullList"] = true
	ctx.Data["PageIsPullArtifacts"] = true

	issue, ok := getPullInfo(ctx)
	if !ok {
		return
	}
	prViewInfo := newPullRequestViewInfo()
	prViewInfo.prepareViewInfo(ctx, issue)
	if ctx.Written() {
		return
	}
	headCommitID := prViewInfo.CompareInfo.HeadCommitID

	arts, err := pull_model.FindArtifactsByIssueID(ctx, issue.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	commits, err := pull_model.FindLatestArtifactCommits(ctx, arts)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	selectedNumber := ctx.PathParamInt64("number")
	if selectedNumber == 0 && len(arts) > 0 {
		selectedNumber = arts[0].Number
	}

	items := make([]*pullArtifactItem, 0, len(arts))
	var selected *pullArtifactItem
	for _, art := range arts {
		_, creator, err := user_model.GetPossibleUserByID(ctx, art.CreatorID)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		item := &pullArtifactItem{
			Artifact:  art,
			Creator:   creator,
			CommitOID: commits[art.ID],
			Link:      pullArtifactLink(issue.Link(), art.Number),
			Selected:  art.Number == selectedNumber,
		}
		if item.CommitOID != "" && headCommitID != "" {
			status, err := pull_service.GetArtifactCommitStatus(ctx, ctx.Repo.Repository, headCommitID, item.CommitOID)
			if err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			item.CommitStatus = &status
		}
		if item.Selected {
			selected = item
		}
		items = append(items, item)
	}
	if selectedNumber != 0 && selected == nil {
		ctx.NotFound()
		return
	}
	ctx.Data["PullArtifacts"] = items
	ctx.Data["CanWritePullArtifacts"] = ctx.Repo.Permission.CanWrite(unit.TypePullRequests) && !ctx.Repo.Repository.IsArchived

	if selected != nil {
		data, err := preparePullArtifactSelected(ctx, issue.Index, selected)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		ctx.Data["SelectedPullArtifact"] = data
	}
	ctx.HTML(http.StatusOK, tplPullArtifacts)
}

func preparePullArtifactSelected(ctx *context.Context, issueIndex int64, item *pullArtifactItem) (*pullArtifactSelected, error) {
	art := item.Artifact
	data := &pullArtifactSelected{Item: item}
	var err error
	if _, data.Updater, err = user_model.GetPossibleUserByID(ctx, art.UpdaterID); err != nil {
		return nil, err
	}
	if art.Type == pull_model.ArtifactTypeEmbeddedHTML {
		data.PreviewLink = pullArtifactPreviewRawLink(art.ID)
		return data, nil
	}
	ver, err := pull_model.GetArtifactVersion(ctx, art.ID, art.LatestVersion)
	if err != nil {
		return nil, err
	}
	rctx := renderhelper.NewRenderContextRepoComment(ctx, ctx.Repo.Repository, renderhelper.RepoCommentOptions{
		CurrentRefSubURL: fmt.Sprintf("pulls/%d/artifacts/%d/files", issueIndex, art.Number), // relative links point to the artifact's files
	})
	data.RenderedBody, err = markdown.RenderString(rctx, ver.Body)
	return data, err
}

func getPullArtifactFromPath(ctx *context.Context) *pull_model.Artifact {
	if !setting.Repository.PullRequest.EnableArtifacts {
		ctx.NotFound()
		return nil
	}
	issue, ok := getPullInfo(ctx)
	if !ok {
		return nil
	}
	art, err := pull_model.GetArtifactByNumber(ctx, issue.ID, ctx.PathParamInt64("number"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}
	return art
}

// PullArtifactFile serves a file referenced by a Markdown artifact
func PullArtifactFile(ctx *context.Context) {
	art := getPullArtifactFromPath(ctx)
	if art == nil {
		return
	}
	attach, err := repo_model.GetAttachmentByPullArtifactIDAndName(ctx, art.ID, ctx.PathParam("name"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ServeAttachment(ctx, attach.UUID)
}

// DeletePullArtifact deletes an artifact from the artifacts tab
func DeletePullArtifact(ctx *context.Context) {
	art := getPullArtifactFromPath(ctx)
	if art == nil {
		return
	}
	if err := pull_service.DeleteArtifact(ctx, art); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.JSONRedirect(fmt.Sprintf("%s/pulls/%d/artifacts", ctx.Repo.RepoLink, ctx.PathParamInt64("index")))
}

func pullArtifactPreviewSignature(artifactID, expires int64) string {
	return base64.RawURLEncoding.EncodeToString(actions_module.BuildSignature("pull-artifact-preview", strconv.FormatInt(artifactID, 10), strconv.FormatInt(expires, 10)))
}

// the body is served as a file next to the artifact's files, so the body's relative links reach them
const pullArtifactPreviewIndex = "index.html"

// pullArtifactPreviewRawLink is signed because the sandboxed preview frame's requests carry no session cookie
func pullArtifactPreviewRawLink(artifactID int64) string {
	expires := int64(timeutil.TimeStampNow().AddDuration(time.Hour))
	return fmt.Sprintf("%s/-/pull-artifacts/%d/%d/%s/%s", setting.AppSubURL, artifactID, expires, pullArtifactPreviewSignature(artifactID, expires), pullArtifactPreviewIndex)
}

// pullArtifactPreviewCSP limits generated HTML to inline code and its own files, so it cannot load from or send requests to other hosts
func pullArtifactPreviewCSP() string {
	origins := []string{"'self'"}
	for _, link := range []string{setting.AppURL, setting.StaticURLPrefix} {
		if u, err := url.Parse(link); err == nil && u.Scheme != "" && u.Host != "" {
			origins = append(origins, u.Scheme+"://"+u.Host)
		}
	}
	sources := strings.Join(origins, " ")
	return strings.Join([]string{
		"sandbox allow-scripts",
		"default-src 'none'",
		"script-src 'unsafe-inline' " + sources,
		"style-src 'unsafe-inline' " + sources,
		"img-src data: blob: " + sources,
		"media-src data: blob: " + sources,
		"font-src data:",
	}, "; ")
}

// PullArtifactPreviewRawView serves an HTML artifact's body, or one of its files, to the sandboxed preview frame
func PullArtifactPreviewRawView(resp http.ResponseWriter, req *http.Request) {
	ctx := context.NewBaseContext(resp, req)
	artifactID, expires := ctx.PathParamInt64("artifact_id"), ctx.PathParamInt64("expires")
	if !setting.Repository.PullRequest.EnableArtifacts || expires < int64(timeutil.TimeStampNow()) ||
		!hmac.Equal([]byte(ctx.PathParam("signature")), []byte(pullArtifactPreviewSignature(artifactID, expires))) {
		ctx.HTTPError(http.StatusNotFound)
		return
	}
	if err := servePullArtifactPreviewRaw(ctx, artifactID, ctx.PathParam("*")); err != nil {
		if errors.Is(err, util.ErrNotExist) {
			ctx.HTTPError(http.StatusNotFound)
		} else {
			log.Error("servePullArtifactPreviewRaw: %v", err)
			ctx.HTTPError(http.StatusInternalServerError)
		}
	}
}

func servePullArtifactPreviewRaw(ctx *context.Base, artifactID int64, fileName string) error {
	art, exist, err := db.GetByID[pull_model.Artifact](ctx, artifactID)
	if err != nil {
		return err
	} else if !exist {
		return util.ErrNotExist
	}
	// only the artifacts tab shows that the content is generated, so top-level navigations go there
	if ctx.Req.Header.Get("Sec-Fetch-Dest") == "document" {
		repo, err := repo_model.GetRepositoryByID(ctx, art.RepoID)
		if err != nil {
			return err
		}
		issue, err := issues_model.GetIssueByID(ctx, art.IssueID)
		if err != nil {
			return err
		}
		issue.Repo = repo
		ctx.Redirect(pullArtifactLink(issue.Link(), art.Number))
		return nil
	}

	if fileName == pullArtifactPreviewIndex {
		if art.Type != pull_model.ArtifactTypeEmbeddedHTML {
			return util.ErrNotExist
		}
		ver, err := pull_model.GetArtifactVersion(ctx, art.ID, art.LatestVersion)
		if err != nil {
			return err
		}
		common.ServeSandboxedPreview(ctx, fileName, strings.NewReader(ver.Body), int64(len(ver.Body)), pullArtifactPreviewCSP())
		return nil
	}

	attach, err := repo_model.GetAttachmentByPullArtifactIDAndName(ctx, art.ID, fileName)
	if err != nil {
		return err
	}
	fr, err := storage.Attachments.Open(attach.RelativePath()) // never redirect to the storage, its origin is not allowed by the frame's policy
	if err != nil {
		return err
	}
	defer fr.Close()
	httplib.ServeUserContentByFile(ctx.Req, ctx.Resp, fr, httplib.ServeHeaderOptions{Filename: attach.Name})
	return nil
}
