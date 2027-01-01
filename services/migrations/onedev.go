// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gitea.dev/modules/json"
	"gitea.dev/modules/log"
	base "gitea.dev/modules/migration"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/util"

	"github.com/hashicorp/go-version"
)

const OneDevRequiredVersion = "12.0.1"

var (
	_ base.Downloader        = &OneDevDownloader{}
	_ base.DownloaderFactory = &OneDevDownloaderFactory{}
)

func init() {
	RegisterDownloaderFactory(&OneDevDownloaderFactory{})
}

// OneDevDownloaderFactory defines a downloader factory
type OneDevDownloaderFactory struct{}

// New returns a downloader related to this factory according MigrateOptions
func (f *OneDevDownloaderFactory) New(ctx context.Context, opts base.MigrateOptions) (base.Downloader, error) {
	u, err := url.Parse(opts.CloneAddr)
	if err != nil {
		return nil, err
	}

	repoPath := strings.Trim(u.Path, "/")

	u.Path = ""
	u.Fragment = ""

	log.Trace("Create onedev downloader. BaseURL: %v RepoPath: %s", u, repoPath)

	return NewOneDevDownloader(ctx, u, opts.AuthUsername, opts.AuthPassword, repoPath), nil
}

// GitServiceType returns the type of git service
func (f *OneDevDownloaderFactory) GitServiceType() structs.GitServiceType {
	return structs.OneDevService
}

type onedevUser struct {
	ID    int64
	Name  string
	Email string
}

// OneDevDownloader implements a Downloader interface to get repository information
// from OneDev
type OneDevDownloader struct {
	base.NullDownloader
	client        *http.Client
	baseURL       *url.URL
	repoPath      string
	repoID        int64
	maxIssueIndex int64
	userMap       map[int64]*onedevUser
	milestoneMap  map[int64]string

	cachedServerVersion *version.Version
}

// NewOneDevDownloader creates a new downloader
func NewOneDevDownloader(_ context.Context, baseURL *url.URL, username, password, repoPath string) *OneDevDownloader {
	return &OneDevDownloader{
		baseURL:  baseURL,
		repoPath: repoPath,

		client:       newMigrationHTTPClient(baseURL.String(), basicAuthorization(username, password)),
		userMap:      make(map[int64]*onedevUser),
		milestoneMap: make(map[int64]string),
	}
}

// String implements Stringer
func (d *OneDevDownloader) String() string {
	return fmt.Sprintf("migration from oneDev server %s [%d]/%s", d.baseURL, d.repoID, d.repoPath)
}

func (d *OneDevDownloader) LogString() string {
	if d == nil {
		return "<OneDevDownloader nil>"
	}
	return fmt.Sprintf("<OneDevDownloader %s [%d]/%s>", d.baseURL, d.repoID, d.repoPath)
}

func (d *OneDevDownloader) makeRequest(ctx context.Context, endpoint string, parameter map[string]string) (*http.Response, error) {
	u, err := d.baseURL.Parse(endpoint)
	if err != nil {
		return nil, err
	}

	if parameter != nil {
		query := u.Query()
		for k, v := range parameter {
			query.Set(k, v)
		}
		u.RawQuery = query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	return d.client.Do(req)
}

func (d *OneDevDownloader) callAPI(ctx context.Context, endpoint string, parameter map[string]string, result any) error {
	resp, err := d.makeRequest(ctx, endpoint, parameter)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return util.NewNotExistErrorf("OneDev has no %s", endpoint)
	}
	return json.NewDecoder(resp.Body).Decode(result)
}

func (d *OneDevDownloader) getServerVersionByEndpoint(ctx context.Context, endpoint string) (*version.Version, error) {
	resp, err := d.makeRequest(ctx, endpoint, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OneDev server version request failed: %s", resp.Status)
	}
	// This patch doesn't change the situation, "decoder.Decode(&result)" in callAPI still reads the entire body.
	// Also, the methods like GetMilestones can read plenty of responses into memory even if each single is small.
	bytes, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if err != nil {
		return nil, err
	}
	ver, err := version.NewVersion(string(bytes))
	if err != nil {
		return nil, fmt.Errorf("failed to parse OneDev server version %q: %w", string(bytes), err)
	}
	return ver, nil
}

// getServerVersion reads the OneDev server version.
func (d *OneDevDownloader) getServerVersion(ctx context.Context) (_ *version.Version, retErr error) {
	if d.cachedServerVersion != nil {
		return d.cachedServerVersion, nil
	}
	// OneDev moved the endpoint from /~api/version/server to /~api/server/version in 16.8, so both are tried, the new first.
	oneDevVersionEndpoints := []string{"/~api/server/version", "/~api/version/server"}
	for _, endpoint := range oneDevVersionEndpoints {
		ver, err := d.getServerVersionByEndpoint(ctx, endpoint)
		if err == nil {
			d.cachedServerVersion = ver
			return ver, nil
		}
		retErr = errors.Join(err, fmt.Errorf("failed to get OneDev server version via %s: %w", endpoint, err))
	}
	return nil, retErr
}

// GetRepoInfo returns repository information
func (d *OneDevDownloader) GetRepoInfo(ctx context.Context) (*base.Repository, error) {
	// check OneDev server version
	serverVersion, err := d.getServerVersion(ctx)
	if err != nil {
		return nil, fmt.Errorf("OneDev %s or newer is required: %w", OneDevRequiredVersion, err)
	}
	requiredVersion, _ := version.NewVersion(OneDevRequiredVersion)
	if serverVersion.LessThan(requiredVersion) {
		return nil, fmt.Errorf("OneDev version %s is too old, %s or newer is required", serverVersion, OneDevRequiredVersion)
	}

	info := make([]struct {
		ID          int64  `json:"id"`
		Name        string `json:"name"`
		Path        string `json:"path"`
		Description string `json:"description"`
	}, 0, 1)

	err = d.callAPI(
		ctx,
		"/~api/projects",
		map[string]string{
			"query":  `"Path" is "` + d.repoPath + `"`,
			"offset": "0",
			"count":  "1",
		},
		&info,
	)
	if err != nil {
		return nil, err
	}
	if len(info) != 1 {
		return nil, fmt.Errorf("Project %s not found", d.repoPath)
	}

	d.repoID = info[0].ID

	cloneURL, err := d.baseURL.Parse(info[0].Path)
	if err != nil {
		return nil, err
	}

	return &base.Repository{
		Name:        info[0].Name,
		Description: info[0].Description,
		CloneURL:    cloneURL.String(),
		OriginalURL: cloneURL.String(),
	}, nil
}

// GetMilestones returns milestones
func (d *OneDevDownloader) GetMilestones(ctx context.Context) ([]*base.Milestone, error) {
	endpoint := fmt.Sprintf("/~api/projects/%d/iterations", d.repoID)

	milestones := make([]*base.Milestone, 0, 100)
	offset := 0
	for {
		rawMilestones := make([]struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			Description string `json:"description"`
			DueDay      int64  `json:"dueDay"`
			Closed      bool   `json:"closed"`
		}, 0, 100)

		err := d.callAPI(
			ctx,
			endpoint,
			map[string]string{
				"offset": strconv.Itoa(offset),
				"count":  "100",
			},
			&rawMilestones,
		)
		if err != nil {
			return nil, err
		}
		if len(rawMilestones) == 0 {
			break
		}
		offset += 100

		for _, milestone := range rawMilestones {
			d.milestoneMap[milestone.ID] = milestone.Name

			var dueDate *time.Time
			if milestone.DueDay != 0 {
				d := time.Unix(milestone.DueDay*24*60*60, 0)
				dueDate = &d
			}

			var closedDate *time.Time
			state := "open"
			if milestone.Closed {
				closedDate = dueDate
				state = "closed"
			}

			milestones = append(milestones, &base.Milestone{
				Title:       milestone.Name,
				Description: milestone.Description,
				Deadline:    dueDate,
				Closed:      closedDate,
				State:       state,
			})
		}
	}
	return milestones, nil
}

// GetLabels returns labels
func (d *OneDevDownloader) GetLabels(_ context.Context) ([]*base.Label, error) {
	return []*base.Label{
		{
			Name:  "Bug",
			Color: "f64e60",
		},
		{
			Name:  "Build Failure",
			Color: "f64e60",
		},
		{
			Name:  "Discussion",
			Color: "8950fc",
		},
		{
			Name:  "Improvement",
			Color: "1bc5bd",
		},
		{
			Name:  "New Feature",
			Color: "1bc5bd",
		},
		{
			Name:  "Support Request",
			Color: "8950fc",
		},
	}, nil
}

type onedevIssueContext struct {
	IsPullRequest bool
}

// GetIssues returns issues
func (d *OneDevDownloader) GetIssues(ctx context.Context, page, perPage int) ([]*base.Issue, bool, error) {
	type Field struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	rawIssues := make([]struct {
		ID          int64     `json:"id"`
		Number      int64     `json:"number"`
		State       string    `json:"state"`
		Title       string    `json:"title"`
		Description string    `json:"description"`
		SubmitterID int64     `json:"submitterId"`
		SubmitDate  time.Time `json:"submitDate"`
		Fields      []Field   `json:"fields"`
	}, 0, perPage)

	err := d.callAPI(
		ctx,
		"/~api/issues",
		map[string]string{
			"query":      `"Project" is "` + d.repoPath + `"`,
			"offset":     strconv.Itoa((page - 1) * perPage),
			"count":      strconv.Itoa(perPage),
			"withFields": "true",
		},
		&rawIssues,
	)
	if err != nil {
		return nil, false, err
	}

	issues := make([]*base.Issue, 0, len(rawIssues))
	for _, issue := range rawIssues {
		var label *base.Label
		for _, field := range issue.Fields {
			if field.Name == "Type" {
				label = &base.Label{Name: field.Value}
				break
			}
		}

		milestones := make([]struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		}, 0, 10)
		err = d.callAPI(
			ctx,
			fmt.Sprintf("/~api/issues/%d/iterations", issue.ID),
			nil,
			&milestones,
		)
		if err != nil {
			return nil, false, err
		}
		milestoneID := int64(0)
		if len(milestones) > 0 {
			milestoneID = milestones[0].ID
		}

		state := strings.ToLower(issue.State)
		if state == "released" {
			state = "closed"
		}
		poster := d.tryGetUser(ctx, issue.SubmitterID)
		issues = append(issues, &base.Issue{
			Title:        issue.Title,
			Number:       issue.Number,
			PosterName:   poster.Name,
			PosterEmail:  poster.Email,
			Content:      issue.Description,
			Milestone:    d.milestoneMap[milestoneID],
			State:        state,
			Created:      issue.SubmitDate,
			Updated:      issue.SubmitDate,
			Labels:       []*base.Label{label},
			ForeignIndex: issue.ID,
			Context:      onedevIssueContext{IsPullRequest: false},
		})

		if d.maxIssueIndex < issue.Number {
			d.maxIssueIndex = issue.Number
		}
	}

	return issues, len(issues) == 0, nil
}

// GetComments returns comments
func (d *OneDevDownloader) GetComments(ctx context.Context, commentable base.Commentable) ([]*base.Comment, bool, error) {
	context, ok := commentable.GetContext().(onedevIssueContext)
	if !ok {
		return nil, false, fmt.Errorf("unexpected context: %+v", commentable.GetContext())
	}

	rawComments := make([]struct {
		ID      int64     `json:"id"`
		Date    time.Time `json:"date"`
		UserID  int64     `json:"userId"`
		Content string    `json:"content"`
	}, 0, 100)

	var endpoint string
	if context.IsPullRequest {
		endpoint = fmt.Sprintf("/~api/pulls/%d/comments", commentable.GetForeignIndex())
	} else {
		endpoint = fmt.Sprintf("/~api/issues/%d/comments", commentable.GetForeignIndex())
	}

	err := d.callAPI(
		ctx,
		endpoint,
		nil,
		&rawComments,
	)
	if err != nil {
		return nil, false, err
	}

	rawChanges := make([]struct {
		Date   time.Time `json:"date"`
		UserID int64     `json:"userId"`
		Data   struct {
			Content json.Value `json:"content"`
			Comment json.Value `json:"comment"`
		} `json:"data"`
	}, 0, 100)

	if context.IsPullRequest {
		endpoint = fmt.Sprintf("/~api/pulls/%d/changes", commentable.GetForeignIndex())
	} else {
		endpoint = fmt.Sprintf("/~api/issues/%d/changes", commentable.GetForeignIndex())
	}

	err = d.callAPI(
		ctx,
		endpoint,
		nil,
		&rawChanges,
	)
	if err != nil {
		return nil, false, err
	}

	comments := make([]*base.Comment, 0, len(rawComments)+len(rawChanges))
	for _, comment := range rawComments {
		if len(comment.Content) == 0 {
			continue
		}
		poster := d.tryGetUser(ctx, comment.UserID)
		comments = append(comments, &base.Comment{
			IssueIndex:  commentable.GetLocalIndex(),
			Index:       comment.ID,
			PosterID:    poster.ID,
			PosterName:  poster.Name,
			PosterEmail: poster.Email,
			Content:     comment.Content,
			Created:     comment.Date,
			Updated:     comment.Date,
		})
	}
	for _, change := range rawChanges {
		rawContent := change.Data.Content
		if rawContent == nil {
			rawContent = change.Data.Comment
		}
		var content string
		if err := json.Unmarshal(rawContent, &content); err != nil || content == "" {
			continue
		}

		poster := d.tryGetUser(ctx, change.UserID)
		comments = append(comments, &base.Comment{
			IssueIndex:  commentable.GetLocalIndex(),
			PosterID:    poster.ID,
			PosterName:  poster.Name,
			PosterEmail: poster.Email,
			Content:     content,
			Created:     change.Date,
			Updated:     change.Date,
		})
	}

	return comments, true, nil
}

// GetPullRequests returns pull requests
func (d *OneDevDownloader) GetPullRequests(ctx context.Context, page, perPage int) ([]*base.PullRequest, bool, error) {
	rawPullRequests := make([]struct {
		ID             int64      `json:"id"`
		Number         int64      `json:"number"`
		Title          string     `json:"title"`
		SubmitterID    int64      `json:"submitterId"`
		SubmitDate     time.Time  `json:"submitDate"`
		Description    string     `json:"description"`
		TargetBranch   string     `json:"targetBranch"`
		SourceBranch   string     `json:"sourceBranch"`
		TargetProject  int64      `json:"targetProjectId"`
		SourceProject  int64      `json:"sourceProjectId"`
		BaseCommitHash string     `json:"baseCommitHash"`
		CloseDate      *time.Time `json:"closeDate"`
		Status         string     `json:"status"` // Possible values: OPEN, MERGED, DISCARDED
	}, 0, perPage)

	err := d.callAPI(
		ctx,
		"/~api/pulls",
		map[string]string{
			"query":  `"Target Project" is "` + d.repoPath + `"`,
			"offset": strconv.Itoa((page - 1) * perPage),
			"count":  strconv.Itoa(perPage),
		},
		&rawPullRequests,
	)
	if err != nil {
		return nil, false, err
	}

	pullRequests := make([]*base.PullRequest, 0, len(rawPullRequests))
	for _, pr := range rawPullRequests {
		var mergePreview struct {
			TargetHeadCommitHash string `json:"targetHeadCommitHash"`
			HeadCommitHash       string `json:"headCommitHash"`
			MergeStrategy        string `json:"mergeStrategy"`
			MergeCommitHash      string `json:"mergeCommitHash"`
		}
		err := d.callAPI(
			ctx,
			fmt.Sprintf("/~api/pulls/%d/merge-preview", pr.ID),
			nil,
			&mergePreview,
		)
		if err != nil {
			return nil, false, err
		}

		state := "open"
		merged := false
		var closeTime *time.Time
		var mergedTime *time.Time
		if pr.Status != "OPEN" {
			state = "closed"
			closeTime = pr.CloseDate
			if pr.Status == "MERGED" { // "DISCARDED"
				merged = true
				mergedTime = pr.CloseDate
			}
		}
		poster := d.tryGetUser(ctx, pr.SubmitterID)

		number := pr.Number + d.maxIssueIndex
		pullRequests = append(pullRequests, &base.PullRequest{
			Title:      pr.Title,
			Number:     number,
			PosterName: poster.Name,
			PosterID:   poster.ID,
			Content:    pr.Description,
			State:      state,
			Created:    pr.SubmitDate,
			Updated:    pr.SubmitDate,
			Closed:     closeTime,
			Merged:     merged,
			MergedTime: mergedTime,
			Head: base.PullRequestBranch{
				Ref:      pr.SourceBranch,
				SHA:      mergePreview.HeadCommitHash,
				RepoName: d.repoPath,
			},
			Base: base.PullRequestBranch{
				Ref:      pr.TargetBranch,
				SHA:      mergePreview.TargetHeadCommitHash,
				RepoName: d.repoPath,
			},
			ForeignIndex:  pr.ID,
			Context:       onedevIssueContext{IsPullRequest: true},
			HeadUntrusted: pr.SourceProject != pr.TargetProject,
		})

		// SECURITY: Ensure that the PR is safe
		_ = CheckAndEnsureSafePR(pullRequests[len(pullRequests)-1], d.baseURL.String(), d)
	}

	return pullRequests, len(pullRequests) == 0, nil
}

type onedevCodeComment struct {
	ID         int64     `json:"id"`
	Content    string    `json:"content"`
	Date       time.Time `json:"createDate"`
	UserID     int64     `json:"userId"`
	Resolved   bool      `json:"resolved"`
	ReplyCount int       `json:"replyCount"`
	Mark       struct {
		CommitHash string `json:"commitHash"`
		Path       string `json:"path"`
		Range      *struct {
			FromRow int `json:"fromRow"`
			ToRow   int `json:"toRow"`
		} `json:"range"`
	} `json:"mark"`
	CompareContext struct {
		NewCommitHash string `json:"newCommitHash"`
	} `json:"compareContext"`
}

// GetReviews returns pull requests reviews
func (d *OneDevDownloader) GetReviews(ctx context.Context, reviewable base.Reviewable) ([]*base.Review, error) {
	rawReviews := make([]struct {
		ID     int64  `json:"id"`
		UserID int64  `json:"userId"`
		Status string `json:"status"` // Possible values: PENDING, APPROVED, REQUESTED_FOR_CHANGES, EXCLUDED
	}, 0, 100)

	err := d.callAPI(
		ctx,
		fmt.Sprintf("/~api/pulls/%d/reviews", reviewable.GetForeignIndex()),
		nil,
		&rawReviews,
	)
	if err != nil {
		return nil, err
	}

	reviews := make([]*base.Review, 0, len(rawReviews))
	for _, review := range rawReviews {
		state := base.ReviewStatePending
		content := ""
		switch review.Status {
		case "APPROVED":
			state = base.ReviewStateApproved
		case "REQUESTED_FOR_CHANGES":
			state = base.ReviewStateChangesRequested
		}

		poster := d.tryGetUser(ctx, review.UserID)
		reviews = append(reviews, &base.Review{
			IssueIndex:   reviewable.GetLocalIndex(),
			ReviewerID:   poster.ID,
			ReviewerName: poster.Name,
			Content:      content,
			State:        state,
		})
	}

	var rawComments []onedevCodeComment
	err = d.callAPI(ctx, fmt.Sprintf("/~api/pulls/%d/code-comments", reviewable.GetForeignIndex()), nil, &rawComments)
	if err != nil && !errors.Is(err, util.ErrNotExist) { // added in OneDev 16.8
		return nil, err
	}
	for _, source := range rawComments {
		poster := d.tryGetUser(ctx, source.UserID)
		comment := &base.ReviewComment{
			ID:         source.ID,
			Content:    source.Content,
			TreePath:   source.Mark.Path,
			CommitID:   source.CompareContext.NewCommitHash,
			PosterID:   poster.ID,
			PosterName: poster.Name,
			Resolved:   source.Resolved,
			CreatedAt:  source.Date,
			UpdatedAt:  source.Date,
		}
		if rows := source.Mark.Range; rows != nil {
			sign := util.Iif(source.Mark.CommitHash == source.CompareContext.NewCommitHash, 1, -1)
			comment.OriginalStartLine, comment.OriginalLine = sign*(rows.FromRow+1), sign*(rows.ToRow+1)
		}
		reviews = append(reviews, newCommentReview(reviewable.GetLocalIndex(), comment))

		if source.ReplyCount <= 0 {
			continue
		}
		var replies []struct {
			Date    time.Time `json:"date"`
			Content string    `json:"content"`
			UserID  int64     `json:"userId"`
		}
		if err := d.callAPI(ctx, fmt.Sprintf("/~api/code-comments/%d/replies", source.ID), nil, &replies); err != nil {
			return nil, err
		}
		for _, reply := range replies {
			poster := d.tryGetUser(ctx, reply.UserID)
			reviews = append(reviews, newCommentReview(reviewable.GetLocalIndex(), &base.ReviewComment{
				InReplyTo:  source.ID,
				Content:    reply.Content,
				PosterID:   poster.ID,
				PosterName: poster.Name,
				CreatedAt:  reply.Date,
				UpdatedAt:  reply.Date,
			}))
		}
	}

	return reviews, nil
}

// GetTopics return repository topics
func (d *OneDevDownloader) GetTopics(_ context.Context) ([]string, error) {
	return []string{}, nil
}

func (d *OneDevDownloader) tryGetUser(ctx context.Context, userID int64) *onedevUser {
	user, ok := d.userMap[userID]
	if !ok {
		// get user name
		type RawUser struct {
			Name string `json:"name"`
		}
		var rawUser RawUser
		err := d.callAPI(
			ctx,
			fmt.Sprintf("/~api/users/%d", userID),
			nil,
			&rawUser,
		)
		var userName string
		if err == nil {
			userName = rawUser.Name
		} else {
			userName = fmt.Sprintf("User %d", userID)
		}

		// get (primary) user Email address
		rawEmailAddresses := make([]struct {
			Value   string `json:"value"`
			Primary bool   `json:"primary"`
		}, 0, 10)
		err = d.callAPI(
			ctx,
			fmt.Sprintf("/~api/users/%d/email-addresses", userID),
			nil,
			&rawEmailAddresses,
		)
		var userEmail string
		if err == nil {
			for _, email := range rawEmailAddresses {
				if userEmail == "" || email.Primary {
					userEmail = email.Value
				}
				if email.Primary {
					break
				}
			}
		}

		user = &onedevUser{
			ID:    userID,
			Name:  userName,
			Email: userEmail,
		}
		d.userMap[userID] = user
	}

	return user
}
