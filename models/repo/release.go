// Copyright 2014 The Gogs Authors. All rights reserved.
// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"
	"fmt"
	"html/template"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// ErrReleaseAlreadyExist represents a "ReleaseAlreadyExist" kind of error.
type ErrReleaseAlreadyExist struct {
	TagName string
}

// IsErrReleaseAlreadyExist checks if an error is a ErrReleaseAlreadyExist.
func IsErrReleaseAlreadyExist(err error) bool {
	_, ok := err.(ErrReleaseAlreadyExist)
	return ok
}

func (err ErrReleaseAlreadyExist) Error() string {
	return fmt.Sprintf("release tag already exist [tag_name: %s]", err.TagName)
}

func (err ErrReleaseAlreadyExist) Unwrap() error {
	return util.ErrAlreadyExist
}

// ErrReleaseNotExist represents a "ReleaseNotExist" kind of error.
type ErrReleaseNotExist struct {
	ID      int64
	TagName string
}

// IsErrReleaseNotExist checks if an error is a ErrReleaseNotExist.
func IsErrReleaseNotExist(err error) bool {
	_, ok := err.(ErrReleaseNotExist)
	return ok
}

func (err ErrReleaseNotExist) Error() string {
	return fmt.Sprintf("release tag does not exist [id: %d, tag_name: %s]", err.ID, err.TagName)
}

func (err ErrReleaseNotExist) Unwrap() error {
	return util.ErrNotExist
}

// Release represents a release of repository.
type Release struct {
	ID               int64            `xorm:"pk autoincr"`
	RepoID           int64            `xorm:"INDEX UNIQUE(n)"`
	Repo             *Repository      `xorm:"-"`
	PublisherID      int64            `xorm:"INDEX"`
	Publisher        *user_model.User `xorm:"-"`
	TagName          string           `xorm:"INDEX UNIQUE(n)"`
	OriginalAuthor   string
	OriginalAuthorID int64 `xorm:"index"`
	Target           string
	TargetBehind     string `xorm:"-"` // to handle non-existing or empty target
	Title            string
	Sha1             string `xorm:"INDEX VARCHAR(64)"`
	NumCommits       int64
	NumCommitsBehind int64              `xorm:"-"`
	Note             string             `xorm:"TEXT"`
	RenderedNote     template.HTML      `xorm:"-"`
	IsDraft          bool               `xorm:"NOT NULL DEFAULT false"`
	IsPrerelease     bool               `xorm:"NOT NULL DEFAULT false"`
	IsTag            bool               `xorm:"NOT NULL DEFAULT false"` // will be true only if the record is a tag and has no related releases
	IsImmutable      bool               `xorm:"NOT NULL DEFAULT false"` // stays set on the tag row after the release is deleted
	Attachments      []*Attachment      `xorm:"-"`
	CreatedUnix      timeutil.TimeStamp `xorm:"INDEX"`
	PublishedUnix    timeutil.TimeStamp `xorm:"NOT NULL DEFAULT 0"`
}

func init() {
	db.RegisterModel(new(Release))
}

// LegacyAttachmentMissingRepoIDCutoff marks the date when repo_id started to be written during uploads
// (2026-01-16T00:00:00Z). Older rows might have repo_id=0 and should be tolerated once.
const LegacyAttachmentMissingRepoIDCutoff timeutil.TimeStamp = 1768521600

func (r *Release) LoadRepo(ctx context.Context) (err error) {
	if r.Repo != nil {
		return nil
	}

	r.Repo, err = GetRepositoryByID(ctx, r.RepoID)
	return err
}

// LoadAttributes load repo and publisher attributes for a release
func (r *Release) LoadAttributes(ctx context.Context) (err error) {
	if err := r.LoadRepo(ctx); err != nil {
		return err
	}

	if r.Publisher == nil {
		r.Publisher, err = user_model.GetUserByID(ctx, r.PublisherID)
		if err != nil {
			if user_model.IsErrUserNotExist(err) {
				r.Publisher = user_model.NewGhostUser()
			} else {
				return err
			}
		}
	}
	return GetReleaseAttachments(ctx, r)
}

// APIURL the api url for a release. release must have attributes loaded
func (r *Release) APIURL() string {
	return r.Repo.APIURL() + "/releases/" + strconv.FormatInt(r.ID, 10)
}

// ZipURL the zip url for a release. release must have attributes loaded
func (r *Release) ZipURL() string {
	return r.Repo.HTMLURL() + "/archive/" + util.PathEscapeSegments(r.TagName) + ".zip"
}

// TarURL the tar.gz url for a release. release must have attributes loaded
func (r *Release) TarURL() string {
	return r.Repo.HTMLURL() + "/archive/" + util.PathEscapeSegments(r.TagName) + ".tar.gz"
}

// HTMLURL the url for a release on the web UI. release must have attributes loaded
func (r *Release) HTMLURL() string {
	return r.Repo.HTMLURL() + "/releases/tag/" + util.PathEscapeSegments(r.TagName)
}

// APIUploadURL the api url to upload assets to a release. release must have attributes loaded
func (r *Release) APIUploadURL() string {
	return r.APIURL() + "/assets"
}

// Link the relative url for a release on the web UI. release must have attributes loaded
func (r *Release) Link() string {
	return r.Repo.Link() + "/releases/tag/" + util.PathEscapeSegments(r.TagName)
}

// IsReleaseExist returns true if release with given tag name already exists.
func IsReleaseExist(ctx context.Context, repoID int64, tagName string) (bool, error) {
	if len(tagName) == 0 {
		return false, nil
	}

	return db.GetEngine(ctx).Exist(&Release{RepoID: repoID, TagName: tagName})
}

// seen collects lowercased names, only a case variant reaches IsReleaseExist, which folds case on case-insensitive collations
func IsTagNameTakenByCaseVariant(ctx context.Context, repo *Repository, seen container.Set[string], tagName string) (bool, error) {
	if seen.Add(strings.ToLower(tagName)) {
		return false, nil
	}
	exist, err := IsReleaseExist(ctx, repo.ID, tagName)
	if exist {
		log.Warn("Skipping tag %q of %s, a case variant holds its name in the case-insensitive database collation", tagName, repo.FullName())
	}
	return exist, err
}

// UpdateRelease updates all columns of a release
func UpdateRelease(ctx context.Context, rel *Release) error {
	rel.Title = util.EllipsisDisplayString(rel.Title, 255)
	_, err := db.GetEngine(ctx).ID(rel.ID).AllCols().Update(rel)
	return err
}

func UpdateReleaseNumCommits(ctx context.Context, rel *Release) error {
	_, err := db.GetEngine(ctx).ID(rel.ID).Cols("num_commits").Update(rel)
	return err
}

// AddReleaseAttachments adds a release attachments
func AddReleaseAttachments(ctx context.Context, releaseID int64, attachmentUUIDs []string) (err error) {
	rel, err := GetReleaseByID(ctx, releaseID)
	if err != nil {
		return err
	}

	// Check attachments
	attachments, err := GetAttachmentsByUUIDs(ctx, attachmentUUIDs)
	if err != nil {
		return fmt.Errorf("GetAttachmentsByUUIDs [uuids: %v]: %w", attachmentUUIDs, err)
	}

	for i := range attachments {
		if attachments[i].IssueID != 0 || attachments[i].CommentID != 0 || attachments[i].ReleaseID != 0 {
			return util.NewPermissionDeniedErrorf("attachment is already linked")
		}

		if attachments[i].RepoID == 0 && attachments[i].CreatedUnix < LegacyAttachmentMissingRepoIDCutoff {
			attachments[i].RepoID = rel.RepoID
			if _, err = db.GetEngine(ctx).ID(attachments[i].ID).Cols("repo_id").Update(attachments[i]); err != nil {
				return fmt.Errorf("update attachment repo_id [%d]: %w", attachments[i].ID, err)
			}
		}

		if attachments[i].RepoID != rel.RepoID {
			return util.NewPermissionDeniedErrorf("attachment belongs to different repository")
		}
		attachments[i].ReleaseID = releaseID
		// No assign value could be 0, so ignore AllCols().
		if _, err = db.GetEngine(ctx).ID(attachments[i].ID).Cols("release_id").Update(attachments[i]); err != nil {
			return fmt.Errorf("update attachment [%d]: %w", attachments[i].ID, err)
		}
	}

	return err
}

// GetRelease returns release by given ID.
func GetRelease(ctx context.Context, repoID int64, tagName string) (*Release, error) {
	rel, has, err := db.Get[Release](ctx, builder.Eq{"repo_id": repoID, "tag_name": tagName})
	if err != nil {
		return nil, err
	} else if !has || rel.TagName != tagName { // case-insensitive collations also match case variants
		return nil, ErrReleaseNotExist{0, tagName}
	}
	return rel, nil
}

// GetReleaseByID returns release with given ID.
func GetReleaseByID(ctx context.Context, id int64) (*Release, error) {
	rel := new(Release)
	has, err := db.GetEngine(ctx).
		ID(id).
		Get(rel)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, ErrReleaseNotExist{id, ""}
	}

	return rel, nil
}

// GetReleaseForRepoByID returns release with given ID.
func GetReleaseForRepoByID(ctx context.Context, repoID, id int64) (*Release, error) {
	rel := new(Release)
	has, err := db.GetEngine(ctx).
		Where("id=? AND repo_id=?", id, repoID).
		Get(rel)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, ErrReleaseNotExist{id, ""}
	}

	return rel, nil
}

// FindReleasesOptions describes the conditions to Find releases
type FindReleasesOptions struct {
	db.ListOptions
	RepoID        int64
	IncludeDrafts bool
	IncludeTags   bool
	IsPreRelease  optional.Option[bool]
	TagNames      []string
	HasSha1       optional.Option[bool] // useful to find draft releases which are created with existing tags
	NamePattern   optional.Option[string]
}

func (opts FindReleasesOptions) ToConds() builder.Cond {
	var cond builder.Cond = builder.Eq{"repo_id": opts.RepoID}

	if !opts.IncludeDrafts {
		cond = cond.And(builder.Eq{"is_draft": false})
	}
	if !opts.IncludeTags {
		cond = cond.And(builder.Eq{"is_tag": false})
	}
	if len(opts.TagNames) > 0 {
		cond = cond.And(builder.In("tag_name", opts.TagNames))
	}
	if opts.IsPreRelease.Has() {
		cond = cond.And(builder.Eq{"is_prerelease": opts.IsPreRelease.Value()})
	}
	if opts.HasSha1.Has() {
		if opts.HasSha1.Value() {
			cond = cond.And(builder.Neq{"sha1": ""})
		} else {
			cond = cond.And(builder.Eq{"sha1": ""})
		}
	}

	if opts.NamePattern.Has() && opts.NamePattern.Value() != "" {
		cond = cond.And(db.BuildCaseInsensitiveLike("tag_name", opts.NamePattern.Value()))
	}
	return cond
}

func (opts FindReleasesOptions) ToOrders() string {
	return "created_unix DESC, id DESC"
}

type ReleaseListOptions struct {
	db.ListOptions
	RepoID        int64
	IncludeDrafts bool
	IsDraft       optional.Option[bool]
	IsPreRelease  optional.Option[bool]
	TagFilter     string
}

func (opts ReleaseListOptions) cond() builder.Cond {
	var cond builder.Cond = builder.Eq{"repo_id": opts.RepoID, "is_tag": false}
	if !opts.IncludeDrafts {
		cond = cond.And(builder.Eq{"is_draft": false})
	}
	if opts.IsDraft.Has() {
		cond = cond.And(builder.Eq{"is_draft": opts.IsDraft.Value()})
	}
	if opts.IsPreRelease.Has() {
		cond = cond.And(builder.Eq{"is_prerelease": opts.IsPreRelease.Value()})
	}
	if opts.TagFilter != "" {
		pattern := strings.ReplaceAll(opts.TagFilter, "\\", "\\\\")
		pattern = strings.ReplaceAll(pattern, "_", "\\_")
		pattern = strings.ReplaceAll(pattern, "%", "\\%")
		pattern = strings.ReplaceAll(pattern, "*", "%")
		cond = cond.And(db.BuildCaseInsensitiveLike("tag_name", pattern))
	}
	return cond
}

// FindReleaseList sorts like GitHub, since a patch tagged on an old branch can predate the commits of earlier releases
func FindReleaseList(ctx context.Context, opts ReleaseListOptions) ([]*Release, error) {
	sess := db.GetEngine(ctx).Where(opts.cond()).Desc("is_draft", "published_unix", "created_unix", "id")
	if opts.PageSize > 0 {
		sess.Limit(opts.PageSize, (max(opts.Page, 1)-1)*opts.PageSize)
	}
	var rels []*Release
	err := sess.Find(&rels)
	return rels, err
}

func CountReleaseList(ctx context.Context, opts ReleaseListOptions) (int64, error) {
	return db.GetEngine(ctx).Where(opts.cond()).Count(new(Release))
}

// GetTagNamesByRepoID returns a list of release tag names of repository.
func GetTagNamesByRepoID(ctx context.Context, repoID int64) ([]string, error) {
	opts := FindReleasesOptions{
		ListOptions:   db.ListOptionsAll,
		IncludeDrafts: true,
		IncludeTags:   true,
		HasSha1:       optional.Some(true),
		RepoID:        repoID,
	}

	tags := make([]string, 0)
	sess := db.GetEngine(ctx).
		Table("release").
		Desc("created_unix", "id").
		Where(opts.ToConds()).
		Cols("tag_name")

	return tags, sess.Find(&tags)
}

func (r *Release) CanBeLatest() bool {
	return !r.IsDraft && !r.IsPrerelease && !r.IsTag
}

func latestReleaseCond(repoID int64) builder.Cond {
	return FindReleasesOptions{RepoID: repoID, IsPreRelease: optional.Some(false)}.ToConds()
}

func GetLatestReleaseID(ctx context.Context, repo *Repository) int64 {
	return repo.MustGetUnit(ctx, unit.TypeReleases).ReleasesConfig().LatestReleaseID
}

func GetLatestRelease(ctx context.Context, repo *Repository) (*Release, error) {
	if latestReleaseID := GetLatestReleaseID(ctx, repo); latestReleaseID != 0 {
		rel, has, err := db.Get[Release](ctx, latestReleaseCond(repo.ID).And(builder.Eq{"id": latestReleaseID}))
		if err != nil {
			return nil, err
		} else if has {
			return rel, nil
		}
	}
	return GetLatestReleaseByRepoID(ctx, repo.ID)
}

// GetLatestReleaseByRepoID returns the newest published stable release of a repository by date
func GetLatestReleaseByRepoID(ctx context.Context, repoID int64) (*Release, error) {
	rel := new(Release)
	has, err := db.GetEngine(ctx).
		Desc("created_unix", "id").
		Where(latestReleaseCond(repoID)).
		Get(rel)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, ErrReleaseNotExist{0, "latest"}
	}

	return rel, nil
}

func SetLatestReleaseID(ctx context.Context, repo *Repository, releaseID int64) error {
	return setLatestReleaseID(ctx, repo, releaseID, builder.NewCond())
}

func UnsetLatestReleaseID(ctx context.Context, repo *Repository, releaseID int64) error {
	if releaseID == 0 {
		return nil
	}
	pin := fmt.Sprintf(`"LatestReleaseID":%d`, releaseID)
	column := util.Iif(setting.Database.Type.IsPostgreSQL(), "config::text", "config") // the column is json in databases from Gitea 1.0
	return setLatestReleaseID(ctx, repo, 0, builder.Or(builder.Like{column, pin + ","}, builder.Like{column, pin + "}"}))
}

func setLatestReleaseID(ctx context.Context, repo *Repository, releaseID int64, cond builder.Cond) error {
	cfg := *repo.MustGetUnit(ctx, unit.TypeReleases).ReleasesConfig()
	cfg.LatestReleaseID = releaseID
	repo.Units = nil
	_, err := db.GetEngine(ctx).Where(builder.Eq{"repo_id": repo.ID, "type": unit.TypeReleases}.And(cond)).
		Cols("config").Update(&RepoUnit{Config: &cfg})
	return err
}

type releaseMetaSearch struct {
	IDs      []int64
	Releases []*Release
}

func (s releaseMetaSearch) Len() int {
	return len(s.IDs)
}

func (s releaseMetaSearch) Swap(i, j int) {
	s.IDs[i], s.IDs[j] = s.IDs[j], s.IDs[i]
	s.Releases[i], s.Releases[j] = s.Releases[j], s.Releases[i]
}

func (s releaseMetaSearch) Less(i, j int) bool {
	return s.IDs[i] < s.IDs[j]
}

func hasDuplicateName(attaches []*Attachment) bool {
	attachSet := container.Set[string]{}
	for _, attachment := range attaches {
		if attachSet.Contains(attachment.Name) {
			return true
		}
		attachSet.Add(attachment.Name)
	}
	return false
}

// GetReleaseAttachments retrieves the attachments for releases
func GetReleaseAttachments(ctx context.Context, rels ...*Release) (err error) {
	if len(rels) == 0 {
		return nil
	}

	// To keep this efficient as possible sort all releases by id,
	//    select attachments by release id,
	//    then merge join them

	// Sort
	sortedRels := releaseMetaSearch{IDs: make([]int64, 0, len(rels)), Releases: make([]*Release, 0, len(rels))}
	var attachments []*Attachment
	for _, rel := range rels {
		// if a provided "Release" has no ID, don't query it, otherwise, the "IN" query will return all other attachments for the repo
		if rel.ID == 0 {
			continue
		}
		rel.Attachments = []*Attachment{}
		sortedRels.IDs = append(sortedRels.IDs, rel.ID)
		sortedRels.Releases = append(sortedRels.Releases, rel)
	}
	if len(sortedRels.IDs) == 0 {
		return nil
	}
	sort.Sort(sortedRels)

	// Select attachments
	err = db.GetEngine(ctx).
		Asc("release_id", "name").
		In("release_id", sortedRels.IDs).
		Find(&attachments)
	if err != nil {
		return err
	}

	// merge join
	currentIndex := 0
	for _, attachment := range attachments {
		for sortedRels.IDs[currentIndex] < attachment.ReleaseID {
			currentIndex++
		}
		sortedRels.Releases[currentIndex].Attachments = append(sortedRels.Releases[currentIndex].Attachments, attachment)
	}

	// Makes URL's predictable
	for _, release := range sortedRels.Releases {
		// If we have no Repo, we don't need to execute this loop
		if release.Repo == nil {
			continue
		}

		// If the names unique, use the URL with the Name instead of the UUID
		if !hasDuplicateName(release.Attachments) {
			for _, attachment := range release.Attachments {
				attachment.CustomDownloadURL = release.Repo.HTMLURL(ctx) + "/releases/download/" + url.PathEscape(release.TagName) + "/" + url.PathEscape(attachment.Name)
			}
		}
	}

	return err
}

// UpdateReleasesMigrationsByType updates all migrated repositories' releases from gitServiceType to replace originalAuthorID to posterID
func UpdateReleasesMigrationsByType(ctx context.Context, gitServiceType structs.GitServiceType, originalAuthorID string, posterID int64) error {
	_, err := db.GetEngine(ctx).Table("release").
		Where("repo_id IN (SELECT id FROM repository WHERE original_service_type = ?)", gitServiceType).
		And("original_author_id = ?", originalAuthorID).
		Update(map[string]any{
			"publisher_id":       posterID,
			"original_author":    "",
			"original_author_id": 0,
		})
	return err
}

// PushUpdateDeleteTags updates a number of delete tags with context
func PushUpdateDeleteTags(ctx context.Context, repo *Repository, tags []string) error {
	// chunk to stay within the DB's max query parameters (e.g. 2100 for MSSQL)
	for chunk := range slices.Chunk(tags, db.DefaultMaxInSize) {
		if err := pushUpdateDeleteTags(ctx, repo, chunk); err != nil {
			return err
		}
	}
	return nil
}

func pushUpdateDeleteTags(ctx context.Context, repo *Repository, tags []string) error {
	rels, err := db.Find[Release](ctx, FindReleasesOptions{RepoID: repo.ID, TagNames: tags, IncludeDrafts: true, IncludeTags: true})
	if err != nil {
		return fmt.Errorf("pushUpdateDeleteTags: %w", err)
	}
	var ids []int64
	for _, rel := range rels {
		if slices.Contains(tags, rel.TagName) { // case-insensitive collations also match case variants
			ids = append(ids, rel.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}

	if _, err := db.GetEngine(ctx).
		Where("is_tag = ?", true).
		In("id", ids).
		Delete(new(Release)); err != nil {
		return fmt.Errorf("pushUpdateDeleteTags: %w", err)
	}

	if _, err := db.GetEngine(ctx).
		Where("is_tag = ? AND is_immutable = ?", false, false).
		In("id", ids).
		Cols("is_draft", "num_commits", "sha1", "published_unix").
		Update(&Release{
			IsDraft: true,
		}); err != nil {
		return fmt.Errorf("pushUpdateDeleteTags: %w", err)
	}
	return nil
}

// RemapExternalUser ExternalUserRemappable interface
func (r *Release) RemapExternalUser(externalName string, externalID, userID int64) error {
	r.OriginalAuthor = externalName
	r.OriginalAuthorID = externalID
	r.PublisherID = userID
	return nil
}

// UserID ExternalUserRemappable interface
func (r *Release) GetUserID() int64 { return r.PublisherID }

// ExternalName ExternalUserRemappable interface
func (r *Release) GetExternalName() string { return r.OriginalAuthor }

// ExternalID ExternalUserRemappable interface
func (r *Release) GetExternalID() int64 { return r.OriginalAuthorID }

// InsertReleases migrates release
func InsertReleases(ctx context.Context, rels ...*Release) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		for _, rel := range rels {
			if _, err := db.GetEngine(ctx).NoAutoTime().Insert(rel); err != nil {
				return err
			}

			if len(rel.Attachments) > 0 {
				for i := range rel.Attachments {
					rel.Attachments[i].ReleaseID = rel.ID
				}

				if _, err := db.GetEngine(ctx).NoAutoTime().Insert(rel.Attachments); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func FindTagsByCommitIDs(ctx context.Context, repoID int64, commitIDs ...string) (map[string][]*Release, error) {
	releases := make([]*Release, 0, len(commitIDs))
	if err := db.GetEngine(ctx).Where("repo_id=?", repoID).
		In("sha1", commitIDs).
		Find(&releases); err != nil {
		return nil, err
	}
	res := make(map[string][]*Release, len(releases))
	for _, r := range releases {
		res[r.Sha1] = append(res[r.Sha1], r)
	}
	return res, nil
}
