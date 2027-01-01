// Copyright 2019 The Gitea Authors. All rights reserved.
// Copyright 2018 Jonas Franz. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"uuid"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/repostats"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/label"
	"gitea.dev/modules/log"
	base "gitea.dev/modules/migration"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/uri"
	"gitea.dev/modules/util"
	"gitea.dev/services/gitdiff"
	"gitea.dev/services/pull"
	repo_service "gitea.dev/services/repository"
)

var _ base.Uploader = &GiteaLocalUploader{}

// GiteaLocalUploader implements an Uploader to gitea sites
type GiteaLocalUploader struct {
	doer           *user_model.User
	repoOwner      string
	repoName       string
	cloneURL       string // clone address of the source, may carry credentials
	repo           *repo_model.Repository
	labels         map[string]*issues_model.Label
	milestones     map[string]int64
	issues         map[int64]*issues_model.Issue
	gitRepo        *git.Repository
	sameApp        bool
	userMap        map[int64]int64 // external user id mapping to user id
	gitServiceType structs.GitServiceType
	latestRelease  *repo_model.Release
}

// NewGiteaLocalUploader creates a gitea Uploader via gitea API v1
func NewGiteaLocalUploader(_ context.Context, doer *user_model.User, repoOwner, repoName string) *GiteaLocalUploader {
	return &GiteaLocalUploader{
		doer:       doer,
		repoOwner:  repoOwner,
		repoName:   repoName,
		labels:     make(map[string]*issues_model.Label),
		milestones: make(map[string]int64),
		issues:     make(map[int64]*issues_model.Issue),
		userMap:    make(map[int64]int64),
	}
}

// MaxBatchInsertSize returns the table's max batch insert size
func (g *GiteaLocalUploader) MaxBatchInsertSize(tp string) int {
	switch tp {
	case "issue":
		return db.MaxBatchInsertSize(new(issues_model.Issue))
	case "comment":
		return db.MaxBatchInsertSize(new(issues_model.Comment))
	case "milestone":
		return db.MaxBatchInsertSize(new(issues_model.Milestone))
	case "label":
		return db.MaxBatchInsertSize(new(issues_model.Label))
	case "release":
		return db.MaxBatchInsertSize(new(repo_model.Release))
	case "pullrequest":
		return db.MaxBatchInsertSize(new(issues_model.PullRequest))
	}
	return 10
}

// CreateRepo creates a repository
func (g *GiteaLocalUploader) CreateRepo(ctx context.Context, repo *base.Repository, opts base.MigrateOptions) error {
	owner, err := user_model.GetUserByName(ctx, g.repoOwner)
	if err != nil {
		return err
	}

	var r *repo_model.Repository
	if opts.MigrateToRepoID <= 0 {
		r, err = repo_service.CreateRepositoryDirectly(ctx, g.doer, owner, repo_service.CreateRepoOptions{
			Name:           g.repoName,
			Description:    repo.Description,
			Website:        repo.Website,
			OriginalURL:    repo.OriginalURL,
			GitServiceType: opts.GitServiceType,
			IsPrivate:      opts.Private || setting.Repository.ForcePrivate,
			IsMirror:       opts.Mirror,
		}, false)
	} else {
		r, err = repo_model.GetRepositoryByID(ctx, opts.MigrateToRepoID)
	}
	if err != nil {
		return err
	}
	r.DefaultBranch = repo.DefaultBranch
	r.Description = repo.Description
	r.Website = repo.Website

	g.cloneURL = repo.CloneURL
	r, err = repo_service.MigrateRepositoryGitData(ctx, owner, r, base.MigrateOptions{
		RepoName:       g.repoName,
		Description:    repo.Description,
		OriginalURL:    repo.OriginalURL,
		GitServiceType: opts.GitServiceType,
		Mirror:         repo.IsMirror,
		LFS:            opts.LFS,
		LFSEndpoint:    opts.LFSEndpoint,
		CloneAddr:      repo.CloneURL, // SECURITY: we will assume that this has already been checked
		Private:        repo.IsPrivate,
		Wiki:           opts.Wiki,
		Releases:       opts.Releases, // if didn't get releases, then sync them from tags
		MirrorInterval: opts.MirrorInterval,
		UseOwnerSSHKey: opts.UseOwnerSSHKey,
	}, getMigrationHTTPClient().Transport)

	g.sameApp = strings.HasPrefix(repo.OriginalURL, setting.AppURL)
	g.repo = r
	if err != nil {
		return err
	}
	g.gitRepo, err = git.OpenRepository(ctx, g.repo)
	if err != nil {
		return err
	}

	// detect object format from git repository and update to database
	objectFormat, err := g.gitRepo.GetObjectFormat(ctx)
	if err != nil {
		return err
	}
	g.repo.ObjectFormatName = objectFormat.Name()
	return repo_model.UpdateRepositoryColsNoAutoTime(ctx, g.repo, "description", "website", "object_format_name")
}

// Close closes this uploader
func (g *GiteaLocalUploader) Close() {
	if g.gitRepo != nil {
		g.gitRepo.Close()
	}
}

// CreateTopics creates topics
func (g *GiteaLocalUploader) CreateTopics(ctx context.Context, topics ...string) error {
	// Ignore topics too long for the db
	c := 0
	for _, topic := range topics {
		if len(topic) > 50 {
			continue
		}

		topics[c] = topic
		c++
	}
	topics = topics[:c]
	return repo_model.SaveTopics(ctx, g.repo.ID, topics...)
}

// CreateMilestones creates milestones
func (g *GiteaLocalUploader) CreateMilestones(ctx context.Context, milestones ...*base.Milestone) error {
	mss := make([]*issues_model.Milestone, 0, len(milestones))
	for _, milestone := range milestones {
		var deadline timeutil.TimeStamp
		if milestone.Deadline != nil {
			deadline = timeutil.TimeStamp(milestone.Deadline.Unix())
		}
		if deadline == 0 {
			deadline = timeutil.TimeStamp(time.Date(9999, 1, 1, 0, 0, 0, 0, setting.DefaultUILocation).Unix())
		}

		if milestone.Created.IsZero() {
			if milestone.Updated != nil {
				milestone.Created = *milestone.Updated
			} else if milestone.Deadline != nil {
				milestone.Created = *milestone.Deadline
			} else {
				milestone.Created = time.Now()
			}
		}
		if milestone.Updated == nil || milestone.Updated.IsZero() {
			milestone.Updated = &milestone.Created
		}

		ms := issues_model.Milestone{
			RepoID:       g.repo.ID,
			Name:         milestone.Title,
			Content:      milestone.Description,
			IsClosed:     milestone.State == "closed",
			CreatedUnix:  timeutil.TimeStamp(milestone.Created.Unix()),
			UpdatedUnix:  timeutil.TimeStamp(milestone.Updated.Unix()),
			DeadlineUnix: deadline,
		}
		if ms.IsClosed && milestone.Closed != nil {
			ms.ClosedDateUnix = timeutil.TimeStamp(milestone.Closed.Unix())
		}
		mss = append(mss, &ms)
	}

	err := issues_model.InsertMilestones(ctx, mss...)
	if err != nil {
		return err
	}

	for _, ms := range mss {
		g.milestones[ms.Name] = ms.ID
	}
	return nil
}

// CreateLabels creates labels
func (g *GiteaLocalUploader) CreateLabels(ctx context.Context, labels ...*base.Label) error {
	lbs := make([]*issues_model.Label, 0, len(labels))
	for _, l := range labels {
		if color, err := label.NormalizeColor(l.Color); err != nil {
			log.Warn("Invalid label color: #%s for label: %s in migration to %s/%s", l.Color, l.Name, g.repoOwner, g.repoName)
			l.Color = "#ffffff"
		} else {
			l.Color = color
		}

		lb := &issues_model.Label{
			RepoID:      g.repo.ID,
			Name:        l.Name,
			Exclusive:   l.Exclusive,
			Description: l.Description,
			Color:       l.Color,
		}
		lb.SetArchived(l.Archived)
		lbs = append(lbs, lb)
	}

	err := issues_model.NewLabels(ctx, lbs...)
	if err != nil {
		return err
	}
	for _, lb := range lbs {
		g.labels[lb.Name] = lb
	}
	return nil
}

// CreateReleases creates releases
func (g *GiteaLocalUploader) CreateReleases(ctx context.Context, releases ...*base.Release) error {
	rels := make([]*repo_model.Release, 0, len(releases))
	for _, release := range releases {
		if release.Created.IsZero() {
			if !release.Published.IsZero() {
				release.Created = release.Published
			} else {
				release.Created = time.Now()
			}
		}

		// SECURITY: The TagName must be a valid git ref
		if release.TagName != "" && !git.IsValidRefPattern(release.TagName) {
			release.TagName = ""
		}

		// SECURITY: The TargetCommitish must be a valid git ref
		if release.TargetCommitish != "" && !git.IsValidRefPattern(release.TargetCommitish) {
			release.TargetCommitish = ""
		}

		publishedAt := util.Iif(release.Published.IsZero(), release.Created, release.Published)

		rel := repo_model.Release{
			RepoID:        g.repo.ID,
			TagName:       release.TagName,
			Target:        release.TargetCommitish,
			Title:         release.Name,
			Note:          release.Body,
			IsDraft:       release.Draft,
			IsPrerelease:  release.Prerelease,
			IsTag:         false,
			CreatedUnix:   timeutil.TimeStamp(release.Created.Unix()),
			PublishedUnix: util.Iif(release.Draft, 0, timeutil.TimeStamp(publishedAt.Unix())),
		}

		if err := g.remapUser(ctx, release, &rel); err != nil {
			return err
		}

		// calc NumCommits if possible
		if rel.TagName != "" {
			commit, err := g.gitRepo.GetTagCommit(ctx, rel.TagName)
			if !git.IsErrNotExist(err) {
				if err != nil {
					return fmt.Errorf("GetTagCommit[%v]: %w", rel.TagName, err)
				}
				rel.Sha1 = commit.ID.String()
				rel.NumCommits, err = git.CommitsCountOfCommit(ctx, g.repo, commit.ID.String())
				if err != nil {
					return fmt.Errorf("CommitsCount: %w", err)
				}
				rel.CreatedUnix = timeutil.TimeStamp(commit.Committer.When.Unix()) // dated by its commit like createTag, which re-dates it on every edit anyway
			}
		}

		for _, asset := range release.Assets {
			if asset.Created.IsZero() {
				if !asset.Updated.IsZero() {
					asset.Created = asset.Updated
				} else {
					asset.Created = release.Created
				}
			}
			attach := repo_model.Attachment{
				UUID:          uuid.New().String(),
				RepoID:        g.repo.ID,
				Name:          asset.Name,
				DownloadCount: int64(*asset.DownloadCount),
				Size:          int64(*asset.Size),
				CreatedUnix:   timeutil.TimeStamp(asset.Created.Unix()),
			}

			// SECURITY: We cannot check the DownloadURL and DownloadFunc are safe here
			// ... we must assume that they are safe and simply download the attachment
			var rc io.ReadCloser
			var err error
			if asset.DownloadFunc != nil {
				rc, err = asset.DownloadFunc()
			} else if asset.DownloadURL != nil {
				// asset.DownloadURL maybe a local file
				// use the migration client so the fetch (including any redirect) is
				// validated against the migration host allow/block list
				rc, err = uri.OpenWithClient(*asset.DownloadURL, getMigrationHTTPClient())
			}
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				WarnAndNotice("Skipped asset %s of release %s: %v", asset.Name, release.TagName, err)
				continue
			}
			if rc != nil {
				hasher := sha256.New()
				attach.Size, err = storage.Attachments.Save(attach.RelativePath(), io.TeeReader(rc, hasher), util.Iif(*asset.Size > 0, int64(*asset.Size), -1)) // GitLab links and Forgejo external links report no size
				rc.Close()
				if err != nil {
					return fmt.Errorf("release %s asset %s: %w", release.TagName, asset.Name, err)
				}
				attach.HashSHA256 = hex.EncodeToString(hasher.Sum(nil))
			}

			rel.Attachments = append(rel.Attachments, &attach)
		}

		rels = append(rels, &rel)
		if release.Latest {
			g.latestRelease = &rel
		}
	}

	return repo_model.InsertReleases(ctx, rels...)
}

// SyncTags syncs releases with tags in the database
func (g *GiteaLocalUploader) SyncTags(ctx context.Context) error {
	if _, err := repo_module.SyncReleasesWithTags(ctx, g.repo, g.gitRepo); err != nil || g.latestRelease == nil {
		return err
	}
	newest, err := repo_model.GetLatestReleaseByRepoID(ctx, g.repo.ID)
	if repo_model.IsErrReleaseNotExist(err) {
		return nil
	} else if err != nil || newest.ID == g.latestRelease.ID { // pin only where the synced dates disagree, so a source picking by date stays automatic
		return err
	}
	return repo_model.SetLatestReleaseID(ctx, g.repo, g.latestRelease.ID)
}

// CreateIssues creates issues
func (g *GiteaLocalUploader) CreateIssues(ctx context.Context, issues ...*base.Issue) error {
	iss := make([]*issues_model.Issue, 0, len(issues))
	for _, issue := range issues {
		var labels []*issues_model.Label
		for _, label := range issue.Labels {
			lb, ok := g.labels[label.Name]
			if ok {
				labels = append(labels, lb)
			}
		}

		milestoneID := g.milestones[issue.Milestone]

		if issue.Created.IsZero() {
			if issue.Closed != nil {
				issue.Created = *issue.Closed
			} else {
				issue.Created = time.Now()
			}
		}
		if issue.Updated.IsZero() {
			if issue.Closed != nil {
				issue.Updated = *issue.Closed
			} else {
				issue.Updated = time.Now()
			}
		}

		// SECURITY: issue.Ref needs to be a valid reference
		if !git.IsValidRefPattern(issue.Ref) {
			log.Warn("Invalid issue.Ref[%s] in issue #%d in %s/%s", issue.Ref, issue.Number, g.repoOwner, g.repoName)
			issue.Ref = ""
		}

		is := issues_model.Issue{
			RepoID:      g.repo.ID,
			Repo:        g.repo,
			Index:       issue.Number,
			Title:       util.TruncateRunes(issue.Title, 255),
			Content:     issue.Content,
			Ref:         issue.Ref,
			IsClosed:    issue.State == "closed",
			IsLocked:    issue.IsLocked,
			MilestoneID: milestoneID,
			Labels:      labels,
			CreatedUnix: timeutil.TimeStamp(issue.Created.Unix()),
			UpdatedUnix: timeutil.TimeStamp(issue.Updated.Unix()),
		}

		if err := g.remapUser(ctx, issue, &is); err != nil {
			return err
		}

		if issue.Closed != nil {
			is.ClosedUnix = timeutil.TimeStamp(issue.Closed.Unix())
		}
		var err error
		if is.Reactions, err = g.convertReactions(ctx, issue.Reactions); err != nil {
			return err
		}
		iss = append(iss, &is)
	}

	if len(iss) > 0 {
		if err := issues_model.InsertIssues(ctx, iss...); err != nil {
			return err
		}

		for _, is := range iss {
			g.issues[is.Index] = is
		}
	}

	return nil
}

// CreateComments creates comments of issues
func (g *GiteaLocalUploader) CreateComments(ctx context.Context, comments ...*base.Comment) error {
	cms := make([]*issues_model.Comment, 0, len(comments))
	for _, comment := range comments {
		var issue *issues_model.Issue
		issue, ok := g.issues[comment.IssueIndex]
		if !ok {
			return fmt.Errorf("comment references non existent IssueIndex %d", comment.IssueIndex)
		}

		if comment.Created.IsZero() {
			comment.Created = time.Unix(int64(issue.CreatedUnix), 0)
		}
		if comment.Updated.IsZero() {
			comment.Updated = comment.Created
		}
		if comment.CommentType == "" {
			// if type field is missing, then assume a normal comment
			comment.CommentType = issues_model.CommentTypeComment.String()
		}
		cm := issues_model.Comment{
			IssueID:     issue.ID,
			Type:        issues_model.AsCommentType(comment.CommentType),
			Content:     comment.Content,
			CreatedUnix: timeutil.TimeStamp(comment.Created.Unix()),
			UpdatedUnix: timeutil.TimeStamp(comment.Updated.Unix()),
		}

		switch cm.Type {
		case issues_model.CommentTypeReopen:
			cm.Content = ""
		case issues_model.CommentTypeClose:
			cm.Content = ""
		case issues_model.CommentTypeAssignees:
			if assigneeID, ok := comment.Meta["AssigneeID"].(int); ok {
				cm.AssigneeID = int64(assigneeID)
			}
			if comment.Meta["RemovedAssigneeID"] != nil {
				cm.RemovedAssignee = true
			}
		case issues_model.CommentTypeChangeTitle:
			if comment.Meta["OldTitle"] != nil {
				cm.OldTitle = util.TruncateRunes(fmt.Sprint(comment.Meta["OldTitle"]), 255)
			}
			if comment.Meta["NewTitle"] != nil {
				cm.NewTitle = util.TruncateRunes(fmt.Sprint(comment.Meta["NewTitle"]), 255)
			}
		case issues_model.CommentTypeChangeTargetBranch:
			if comment.Meta["OldRef"] != nil && comment.Meta["NewRef"] != nil {
				cm.OldRef = util.TruncateRunes(fmt.Sprint(comment.Meta["OldRef"]), 255)
				cm.NewRef = util.TruncateRunes(fmt.Sprint(comment.Meta["NewRef"]), 255)
				cm.Content = ""
			}
		case issues_model.CommentTypeLabel:
			if name, ok := comment.Meta["LabelName"].(string); ok {
				if label, ok := g.labels[name]; ok {
					cm.LabelID = label.ID
				}
			}
			if cm.LabelID == 0 {
				continue // label_id 0 renders nothing and gitea doctor deletes it
			}
		case issues_model.CommentTypeMilestone:
			if title, ok := comment.Meta["MilestoneTitle"].(string); ok {
				if removed, _ := comment.Meta["Removed"].(bool); removed {
					cm.OldMilestoneID = g.milestones[title]
				} else {
					cm.MilestoneID = g.milestones[title]
				}
			}
			if oldTitle, ok := comment.Meta["OldMilestoneTitle"].(string); ok {
				cm.OldMilestoneID = g.milestones[oldTitle]
			}
			if cm.MilestoneID == 0 && cm.OldMilestoneID == 0 {
				continue
			}
		case issues_model.CommentTypeDeleteBranch:
			cm.OldRef = util.TruncateRunes(comment.Content, 255)
			cm.Content = ""
		case issues_model.CommentTypeMergePull:
			cm.Content = ""
		case issues_model.CommentTypePRScheduledToAutoMerge, issues_model.CommentTypePRUnScheduledToAutoMerge:
			cm.Content = ""
		default:
		}

		if err := g.remapUser(ctx, comment, &cm); err != nil {
			return err
		}

		var err error
		if cm.Reactions, err = g.convertReactions(ctx, comment.Reactions); err != nil {
			return err
		}

		cms = append(cms, &cm)
	}

	if len(cms) == 0 {
		return nil
	}
	return issues_model.InsertIssueComments(ctx, cms)
}

// CreatePullRequests creates pull requests
func (g *GiteaLocalUploader) CreatePullRequests(ctx context.Context, prs ...*base.PullRequest) error {
	gprs := make([]*issues_model.PullRequest, 0, len(prs))
	for _, pr := range prs {
		gpr, err := g.newPullRequest(ctx, pr)
		if err != nil {
			return err
		}

		if err := g.remapUser(ctx, pr, gpr.Issue); err != nil {
			return err
		}

		gprs = append(gprs, gpr)
	}
	if err := issues_model.InsertPullRequests(ctx, gprs...); err != nil {
		return err
	}
	for _, pr := range gprs {
		g.issues[pr.Issue.Index] = pr.Issue
		pull.StartPullRequestCheckImmediately(ctx, pr)
	}
	return nil
}

func (g *GiteaLocalUploader) commitExists(ctx context.Context, sha string) bool {
	_, _, err := gitcmd.NewCommand("rev-list", "--quiet", "-1").AddDynamicArguments(sha).WithRepo(g.repo).RunStdString(ctx)
	return err == nil
}

// fetchCommit tries to get a missing head commit of a closed pull request by its SHA from the head repository,
// e.g. a squash-merged pull request whose source branch is gone and which the host does not expose as a ref
func (g *GiteaLocalUploader) fetchCommit(ctx context.Context, pr *base.PullRequest) bool {
	remote := pr.Head.CloneURL
	if !pr.IsForkPullRequest() && g.cloneURL != "" {
		remote = g.cloneURL // the source repository itself, with the migration credentials
	}
	if remote == "" {
		return false
	}
	_, _, err := gitcmd.NewCommand("fetch", "--no-tags").AddDashesAndList(remote, pr.Head.SHA).WithRepo(g.repo).RunStdString(ctx)
	if err != nil {
		log.Warn("PR #%d fetching head commit %s failed: %v", pr.Number, pr.Head.SHA, util.SanitizeCredentialURLs(err.Error()))
		return false
	}
	return g.commitExists(ctx, pr.Head.SHA)
}

func (g *GiteaLocalUploader) updateGitForPullRequest(ctx context.Context, pr *base.PullRequest) (head string, err error) {
	// SECURITY: this pr must have been must have been ensured safe
	if !pr.EnsuredSafe {
		log.Error("PR #%d in %s/%s has not been checked for safety.", pr.Number, g.repoOwner, g.repoName)
		return "", fmt.Errorf("the PR[%d] was not checked for safety", pr.Number)
	}

	// Anonymous function to download the patch file (allows us to use defer)
	if err := func() error {
		// if the patchURL is empty there is nothing to download
		if pr.PatchURL == "" {
			return nil
		}

		// SECURITY: We will assume that the pr.PatchURL has been checked
		// pr.PatchURL maybe a local file - but note EnsureSafe should be asserting that this safe.
		// Use the migration client so an http(s) PatchURL (and any redirect it follows) is
		// validated against the migration host allow/block list at dial time.
		ret, err := uri.OpenWithClient(pr.PatchURL, getMigrationHTTPClient())
		if err != nil {
			return err
		}
		defer ret.Close()

		f, err := git.CreateRepoFile(ctx, g.repo, fmt.Sprintf("pulls/%d.patch", pr.Number))
		if err != nil {
			return err
		}
		defer f.Close()

		// TODO: Should there be limits on the size of this file?
		_, err = io.Copy(f, ret)

		return err
	}(); err != nil { // the patch is only a fallback for a missing head ref
		log.Warn("PR #%d in %s/%s: unable to download patch: %v", pr.Number, g.repoOwner, g.repoName, err)
	}

	head = "unknown repository"
	if pr.IsForkPullRequest() && pr.State != "closed" {
		if pr.Head.CloneURL == "" || pr.Head.Ref == "" {
			return head, nil
		}
		head = git.SanitizeRefPattern(pr.Head.OwnerName + "/" + pr.Head.Ref)

		// ... the head commit may already be in the repository (e.g. fetched by the mirror clone as a hidden
		// pull request ref), then no remote is needed and a private fork does not need credentials either
		if pr.Head.SHA == "" || !g.commitExists(ctx, pr.Head.SHA) {
			if err := fetchForkPullHead(ctx, g.gitRepo, pr); err != nil {
				log.Error("PR #%d in %s/%s unable to fetch head: %v", pr.Number, g.repoOwner, g.repoName, err)
				return head, nil
			}
		}

		if pr.Head.SHA == "" {
			headSha, err := g.gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
			if err != nil {
				log.Error("unable to get head SHA of local head for PR #%d from %s in %s/%s. Error: %v", pr.Number, pr.Head.Ref, g.repoOwner, g.repoName, err)
				return head, nil
			}
			pr.Head.SHA = headSha
		} else if err = git.UpdateRef(ctx, g.repo, pr.GetGitHeadRefName(), pr.Head.SHA); err != nil {
			return "", err
		}

		return head, nil
	}

	if pr.Head.Ref != "" {
		head = pr.Head.Ref
	}

	// Ensure the closed PR SHA still points to an existing ref
	if pr.Head.SHA == "" {
		// The SHA is empty
		log.Warn("Empty reference, no pull head for PR #%d in %s/%s", pr.Number, g.repoOwner, g.repoName)
	} else if !g.commitExists(ctx, pr.Head.SHA) && !g.fetchCommit(ctx, pr) {
		// Git update-ref remove bad references with a relative path
		log.Warn("Deprecated local head %s for PR #%d in %s/%s, removing  %s", pr.Head.SHA, pr.Number, g.repoOwner, g.repoName, pr.GetGitHeadRefName())
	} else if err = git.UpdateRef(ctx, g.repo, pr.GetGitHeadRefName(), pr.Head.SHA); err != nil {
		log.Error("unable to set %s as the local head for PR #%d from %s in %s/%s. Error: %v", pr.Head.SHA, pr.Number, pr.Head.Ref, g.repoOwner, g.repoName, err)
	}

	return head, nil
}

func (g *GiteaLocalUploader) newPullRequest(ctx context.Context, pr *base.PullRequest) (*issues_model.PullRequest, error) {
	var labels []*issues_model.Label
	for _, label := range pr.Labels {
		lb, ok := g.labels[label.Name]
		if ok {
			labels = append(labels, lb)
		}
	}

	milestoneID := g.milestones[pr.Milestone]

	head, err := g.updateGitForPullRequest(ctx, pr)
	if err != nil {
		return nil, fmt.Errorf("updateGitForPullRequest: %w", err)
	}

	// Now we may need to fix the mergebase
	if pr.Base.SHA == "" {
		if pr.Base.Ref != "" && pr.Head.SHA != "" {
			// A PR against a tag base does not make sense - therefore pr.Base.Ref must be a branch
			// TODO: should we be checking for the refs/heads/ prefix on the pr.Base.Ref? (i.e. are these actually branches or refs)
			pr.Base.SHA, err = git.MergeBase(ctx, g.repo, git.BranchPrefix+pr.Base.Ref, pr.Head.SHA)
			if err != nil {
				log.Error("Cannot determine the merge base for PR #%d in %s/%s. Error: %v", pr.Number, g.repoOwner, g.repoName, err)
			}
		} else {
			log.Error("Cannot determine the merge base for PR #%d in %s/%s. Not enough information", pr.Number, g.repoOwner, g.repoName)
		}
	}

	if pr.Created.IsZero() {
		if pr.Closed != nil {
			pr.Created = *pr.Closed
		} else if pr.MergedTime != nil {
			pr.Created = *pr.MergedTime
		} else {
			pr.Created = time.Now()
		}
	}
	if pr.Updated.IsZero() {
		pr.Updated = pr.Created
	}

	prTitle := pr.Title
	if pr.IsDraft && !issues_model.HasWorkInProgressPrefix(pr.Title) {
		prTitle = fmt.Sprintf("%s %s", setting.Repository.PullRequest.WorkInProgressPrefixes[0], pr.Title)
	}

	issue := issues_model.Issue{
		RepoID:      g.repo.ID,
		Repo:        g.repo,
		Title:       util.TruncateRunes(prTitle, 255),
		Index:       pr.Number,
		Content:     pr.Content,
		MilestoneID: milestoneID,
		IsPull:      true,
		IsClosed:    pr.State == "closed",
		IsLocked:    pr.IsLocked,
		Labels:      labels,
		CreatedUnix: timeutil.TimeStamp(pr.Created.Unix()),
		UpdatedUnix: timeutil.TimeStamp(pr.Updated.Unix()),
	}

	if err := g.remapUser(ctx, pr, &issue); err != nil {
		return nil, err
	}

	if issue.Reactions, err = g.convertReactions(ctx, pr.Reactions); err != nil {
		return nil, err
	}

	pullRequest := issues_model.PullRequest{
		HeadRepoID: g.repo.ID,
		HeadBranch: head,
		BaseRepoID: g.repo.ID,
		BaseBranch: pr.Base.Ref,
		MergeBase:  pr.Base.SHA,
		Index:      pr.Number,
		HasMerged:  pr.Merged,
		Flow:       util.Iif(pr.HasUntrustedHead(), issues_model.PullRequestFlowAGit, issues_model.PullRequestFlowGithub), // Actions identifies agit heads by the PR flow.

		Issue: &issue,
	}

	if pullRequest.Issue.IsClosed && pr.Closed != nil {
		pullRequest.Issue.ClosedUnix = timeutil.TimeStamp(pr.Closed.Unix())
	}
	if pullRequest.HasMerged {
		pullRequest.MergedCommitID = pr.MergeCommitSHA
		pullRequest.MergerID = g.doer.ID
		if pr.MergedTime != nil {
			pullRequest.MergedUnix = timeutil.TimeStamp(pr.MergedTime.Unix())
		}
	}

	// TODO: assignees

	return &pullRequest, nil
}

func convertReviewState(state string) issues_model.ReviewType {
	switch state {
	case base.ReviewStatePending:
		return issues_model.ReviewTypePending
	case base.ReviewStateApproved:
		return issues_model.ReviewTypeApprove
	case base.ReviewStateChangesRequested:
		return issues_model.ReviewTypeReject
	case base.ReviewStateCommented:
		return issues_model.ReviewTypeComment
	case base.ReviewStateRequestReview:
		return issues_model.ReviewTypeRequest
	default:
		return issues_model.ReviewTypePending
	}
}

type reviewedPull struct {
	mergeBase, head string
	roots           map[int64]*issues_model.Comment // first comment of a conversation by the source IDs of all its comments
}

func (g *GiteaLocalUploader) newReviewedPull(ctx context.Context, issueID int64) (*reviewedPull, error) {
	pr, err := issues_model.GetPullRequestByIssueIDWithNoAttributes(ctx, issueID)
	if err != nil {
		return nil, err
	}
	pull := &reviewedPull{mergeBase: pr.MergeBase, roots: make(map[int64]*issues_model.Comment)}
	if pr.MergeBase == "" {
		log.Warn("PR #%d in %s/%s: does not have a merge base, review comments will be added as plain comments", pr.Index, g.repoOwner, g.repoName)
	} else if pull.head, err = g.gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName()); err != nil {
		log.Warn("PR #%d GetRefCommitID[%s] in %s/%s: %v, review comments will be added as plain comments", pr.Index, pr.GetGitHeadRefName(), g.repoOwner, g.repoName, err)
	}
	return pull, nil
}

func (g *GiteaLocalUploader) convertReviewComment(ctx context.Context, issueID int64, review *base.Review, comment *base.ReviewComment) (_ *issues_model.Comment, err error) {
	if comment.PosterName == "" {
		comment.PosterID, comment.PosterName = review.ReviewerID, review.ReviewerName
	}
	createdAt := cmp.Or(comment.CreatedAt, review.CreatedAt)
	target := &issues_model.Comment{
		Type:        issues_model.CommentTypeComment,
		IssueID:     issueID,
		Content:     comment.Content,
		CreatedUnix: timeutil.TimeStamp(createdAt.Unix()),
		UpdatedUnix: timeutil.TimeStamp(cmp.Or(comment.UpdatedAt, createdAt).Unix()),
	}
	if target.Reactions, err = g.convertReactions(ctx, comment.Reactions); err != nil {
		return nil, err
	}
	return target, g.remapUser(ctx, comment, target)
}

func (g *GiteaLocalUploader) anchorReviewComment(ctx context.Context, pull *reviewedPull, source *base.ReviewComment, target *issues_model.Comment) {
	treePath := util.PathJoinRel(source.TreePath) // SECURITY: The TreePath must be cleaned! use relative path
	line := cmp.Or(source.Line, source.OriginalLine)
	if line == 0 {
		target.Content = fmt.Sprintf("Comment on `%s`:\n\n%s", treePath, target.Content)
		return
	} else if pull.head == "" {
		target.Content = fmt.Sprintf("Comment on `%s` line %d:\n\n%s", treePath, max(line, -line), target.Content)
		return
	}

	objectFormat, reviewedCommitID := git.ObjectFormatFromName(g.repo.ObjectFormatName), source.CommitID
	if !git.IsStringValidObjectID(objectFormat, reviewedCommitID, 7) {
		reviewedCommitID = objectFormat.EmptyObjectID().String()
	}
	codeLines := func(start, end int, headCommitID string) issues_model.CodeLines {
		return issues_model.CodeLines{CommitID: util.Iif(end < 0, pull.mergeBase, headCommitID), Start: int64(cmp.Or(start, end)), End: int64(end)}
	}
	current, original := codeLines(source.StartLine, source.Line, pull.head), codeLines(source.OriginalStartLine, source.OriginalLine, reviewedCommitID)
	if original.End == 0 {
		original = current
	}

	target.Type, target.TreePath, target.Line, target.CommitSHA = issues_model.CommentTypeCode, treePath, original.End, reviewedCommitID
	target.CommentMetaData = &issues_model.CommentMetaData{CodeCommitID: original.CommitID, CodeStartLine: original.Start}
	if source.Resolved {
		target.ResolveDoerID = g.doer.ID // the original resolver is unknown to the migration data
	}
	intact := true
	if source.Outdated {
		current = issues_model.CodeLines{}
	} else if current.End == 0 {
		var err error
		if current, intact, err = gitdiff.FollowCodeLines(ctx, g.gitRepo, target, util.Iif(original.End < 0, pull.mergeBase, pull.head)); err != nil {
			log.Warn("FollowCodeLines for comment %d in %s/%s: %v", source.ID, g.repoOwner, g.repoName, err)
		}
	}
	target.MoveCodeLines(current, intact)

	if target.Patch = gitdiff.GetCodeCommentPatchFromHunk(treePath, source.DiffHunk, original); target.Patch == "" {
		target.Patch, _ = gitdiff.GetCodeCommentPatch(ctx, g.gitRepo, pull.mergeBase, util.Iif(original.End < 0, pull.head, original.CommitID), treePath, original)
	}
}

// CreateReviews must get all reviews of a pull request in one call to join replies to their conversation
func (g *GiteaLocalUploader) CreateReviews(ctx context.Context, reviews ...*base.Review) error {
	type reply struct{ comment, root *issues_model.Comment }
	ctx = cache.WithCacheContext(ctx) // the comments of a file share its diff
	pulls := make(map[int64]*reviewedPull)
	targets := make([]*issues_model.Review, 0, len(reviews))
	var comments []*issues_model.Comment
	var replies []reply
	for _, review := range reviews {
		issue, ok := g.issues[review.IssueIndex]
		if !ok {
			return fmt.Errorf("review references non existent IssueIndex %d", review.IssueIndex)
		}
		pull, ok := pulls[issue.ID]
		if !ok {
			var err error
			if pull, err = g.newReviewedPull(ctx, issue.ID); err != nil {
				return err
			}
			pulls[issue.ID] = pull
		}
		if review.CreatedAt.IsZero() {
			review.CreatedAt = time.Unix(int64(issue.CreatedUnix), 0)
		}

		target := &issues_model.Review{
			Type:        convertReviewState(review.State),
			IssueID:     issue.ID,
			Content:     review.Content,
			Official:    review.Official,
			Dismissed:   review.Dismissed,
			CreatedUnix: timeutil.TimeStamp(review.CreatedAt.Unix()),
			UpdatedUnix: timeutil.TimeStamp(review.CreatedAt.Unix()),
		}
		if err := g.remapUser(ctx, review, target); err != nil {
			return err
		}

		for _, source := range review.Comments {
			comment, err := g.convertReviewComment(ctx, issue.ID, review, source)
			if err != nil {
				return err
			}
			root, isReply := pull.roots[source.InReplyTo]
			if !isReply {
				root = comment
				g.anchorReviewComment(ctx, pull, source, comment)
			}
			if source.ID != 0 {
				pull.roots[source.ID] = root
			}
			switch {
			case target.Type == issues_model.ReviewTypePending && (isReply || root.Type != issues_model.CommentTypeCode):
				// outside of its review a draft would be public
			case root.Type != issues_model.CommentTypeCode:
				comments = append(comments, comment)
			case isReply:
				replies = append(replies, reply{comment, root})
			default:
				target.Comments = append(target.Comments, comment)
			}
		}
		if target.Type != issues_model.ReviewTypeComment || target.Dismissed || target.Content != "" || len(target.Comments) > 0 {
			targets = append(targets, target)
		}
	}

	return db.WithTx(ctx, func(ctx context.Context) error {
		if err := issues_model.InsertReviews(ctx, targets); err != nil {
			return err
		}
		for _, reply := range replies {
			comment, root := reply.comment, reply.root
			comment.Type, comment.ReviewID, comment.TreePath, comment.Line = root.Type, root.ReviewID, root.TreePath, root.Line
			comment.CommitSHA, comment.Patch, comment.Invalidated = root.CommitSHA, root.Patch, root.Invalidated
			comment.CommentMetaData = new(*root.CommentMetaData)
			comment.CommentMetaData.CodeThreadID = root.ID
			comments = append(comments, comment)
		}
		return issues_model.InsertIssueComments(ctx, comments)
	})
}

// Rollback when migrating failed, this will rollback all the changes.
func (g *GiteaLocalUploader) Rollback() error {
	if g.repo != nil && g.repo.ID > 0 && g.gitRepo != nil {
		g.gitRepo.Close()

		// do not delete the repository, otherwise the end users won't be able to see the last error message
	}
	return nil
}

// Finish when migrating success, this will do some status update things.
func (g *GiteaLocalUploader) Finish(ctx context.Context) error {
	if g.repo == nil || g.repo.ID <= 0 {
		return ErrRepoNotCreated
	}

	// update issue_index
	if err := issues_model.RecalculateIssueIndexForRepo(ctx, g.repo.ID); err != nil {
		return err
	}

	if err := repostats.UpdateRepoStats(ctx, g.repo.ID); err != nil {
		return err
	}

	g.repo.Status = repo_model.RepositoryReady
	return repo_model.UpdateRepositoryColsWithAutoTime(ctx, g.repo, "status")
}

func (g *GiteaLocalUploader) convertReactions(ctx context.Context, reactions []*base.Reaction) ([]*issues_model.Reaction, error) {
	converted := make([]*issues_model.Reaction, 0, len(reactions))
	for _, reaction := range reactions {
		target := &issues_model.Reaction{Type: reaction.Content, CreatedUnix: timeutil.TimeStampNow()}
		if err := g.remapUser(ctx, reaction, target); err != nil {
			return nil, err
		}
		converted = append(converted, target)
	}
	return converted, nil
}

func (g *GiteaLocalUploader) remapUser(ctx context.Context, source user_model.ExternalUserMigrated, target user_model.ExternalUserRemappable) error {
	var userID int64
	var err error
	if g.sameApp {
		userID, err = g.remapLocalUser(ctx, source)
	} else {
		userID, err = g.remapExternalUser(ctx, source)
	}
	if err != nil {
		return err
	}

	if userID > 0 {
		return target.RemapExternalUser("", 0, userID)
	}
	return target.RemapExternalUser(source.GetExternalName(), source.GetExternalID(), g.doer.ID)
}

func (g *GiteaLocalUploader) remapLocalUser(ctx context.Context, source user_model.ExternalUserMigrated) (int64, error) {
	userid, ok := g.userMap[source.GetExternalID()]
	if !ok {
		user, err := user_model.GetUserByID(ctx, source.GetExternalID())
		if errors.Is(err, util.ErrNotExist) {
			g.userMap[source.GetExternalID()] = userid
			return 0, nil
		} else if err != nil {
			return 0, err
		}
		// let's not reuse an ID when the user was deleted or has a different username
		if !util.AsciiEqualFold(user.Name, source.GetExternalName()) {
			userid = 0
		} else {
			userid = source.GetExternalID()
		}
		g.userMap[source.GetExternalID()] = userid
	}
	return userid, nil
}

func (g *GiteaLocalUploader) remapExternalUser(ctx context.Context, source user_model.ExternalUserMigrated) (userid int64, err error) {
	userid, ok := g.userMap[source.GetExternalID()]
	if !ok {
		userid, err = user_model.GetUserIDByExternalUserID(ctx, g.gitServiceType.Name(), strconv.FormatInt(source.GetExternalID(), 10))
		if err != nil {
			log.Error("GetUserIDByExternalUserID: %v", err)
			return 0, err
		}
		g.userMap[source.GetExternalID()] = userid
	}
	return userid, nil
}
