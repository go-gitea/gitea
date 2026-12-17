// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"
	attachment_service "gitea.dev/services/attachment"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsValidArtifactName(t *testing.T) {
	for _, name := range []string{"a", "login-page", "Test report 2.1", "é", "ä_1", strings.Repeat("a", 231)} {
		assert.True(t, IsValidArtifactName(name), name)
	}
	for _, name := range []string{"", "-a", "a-", "a.", " a", "a/b", "a\nb", "<b>", strings.Repeat("a", 232)} {
		assert.False(t, IsValidArtifactName(name), name)
	}
}

func TestParseArtifactNumber(t *testing.T) {
	number, ok := ParseArtifactNumber("42")
	assert.True(t, ok)
	assert.EqualValues(t, 42, number)
	for _, s := range []string{"", "a1", "1a", "-1", "+1", "1.0"} {
		_, ok := ParseArtifactNumber(s)
		assert.False(t, ok, s)
	}
}

func TestPublishArtifact(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Repository.PullRequest.ArtifactMaxVersions, 2)()
	ctx := t.Context()
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 3})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	other := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})

	art, created, err := PublishArtifact(ctx, nil, issue, doer, "Report", PublishArtifactOptions{Body: "v1"})
	require.NoError(t, err)
	assert.True(t, created)
	assert.EqualValues(t, 1, art.Number)
	assert.Equal(t, pull_model.ArtifactTypeGeneric, art.Type)

	_, _, err = PublishArtifact(ctx, nil, issue, doer, "report", PublishArtifactOptions{Type: pull_model.ArtifactTypeEmbeddedHTML, Body: "<p>"})
	assert.ErrorIs(t, err, util.ErrAlreadyExist, "the type cannot change, names are case-insensitive")
	_, _, err = PublishArtifact(ctx, nil, issue, doer, "123", PublishArtifactOptions{Body: "x"})
	assert.ErrorIs(t, err, util.ErrUnprocessableContent, "digits-only names would be read as numbers")

	otherArt, created, err := PublishArtifact(ctx, nil, issue, other, "Report", PublishArtifactOptions{Body: "other"})
	require.NoError(t, err)
	assert.True(t, created, "names are unique per creator")
	assert.EqualValues(t, 2, otherArt.Number)

	for _, body := range []string{"v2", "v3"} {
		_, created, err = PublishArtifact(ctx, nil, issue, doer, "Report", PublishArtifactOptions{Body: body})
		require.NoError(t, err)
		assert.False(t, created)
	}
	vers, hasNext, err := pull_model.FindArtifactVersions(ctx, art.ID, db.ListOptions{Page: 1, PageSize: 10})
	require.NoError(t, err)
	assert.False(t, hasNext)
	require.Len(t, vers, 2, "versions beyond the limit are pruned")
	assert.Equal(t, []string{"v3", "v2"}, []string{vers[0].Body, vers[1].Body})

	found, err := GetArtifactByIdentifier(ctx, issue.ID, other, "REPORT")
	require.NoError(t, err)
	assert.Equal(t, otherArt.ID, found.ID, "names only match the doer's own artifacts")

	require.NoError(t, UpdateArtifact(ctx, nil, art, doer, UpdateArtifactOptions{}))
	unittest.AssertCount(t, &pull_model.ArtifactVersion{ArtifactID: art.ID}, 2) // an empty edit adds no version

	// a publish racing a delete must not leave a version behind
	stale := *otherArt
	require.NoError(t, DeleteArtifact(ctx, otherArt))
	err = pull_model.AddArtifactVersion(ctx, &stale, 2, func(context.Context, int64) (*pull_model.ArtifactVersion, error) {
		return &pull_model.ArtifactVersion{Body: "orphan"}, nil
	})
	assert.ErrorIs(t, err, util.ErrNotExist)
	unittest.AssertNotExistsBean(t, &pull_model.ArtifactVersion{ArtifactID: stale.ID})
}

func TestFindSelectedArtifactVersions(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 3})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	const head, old = "985f0301dba5e7b34be866819cd15ad3d8f508ee", "5c050d3b6d2db231ab1f64e324f1b6b9a0b181c2"

	publish := func(name string, commits ...string) *pull_model.Artifact {
		art := &pull_model.Artifact{RepoID: issue.RepoID, IssueID: issue.ID, CreatorID: doer.ID, Name: name, LowerName: name, Type: pull_model.ArtifactTypeGeneric}
		require.NoError(t, pull_model.CreateArtifact(ctx, art, &pull_model.ArtifactVersion{Body: commits[0], CommitOID: commits[0], ActorID: doer.ID}))
		for _, commit := range commits[1:] {
			require.NoError(t, pull_model.AddArtifactVersion(ctx, art, 10, func(context.Context, int64) (*pull_model.ArtifactVersion, error) {
				return &pull_model.ArtifactVersion{Body: commit, CommitOID: commit, ActorID: doer.ID}, nil
			}))
		}
		return art
	}
	current := publish("current", head, "")   // newest version has no commit, the head version wins
	noCommit := publish("no-commit", old, "") // only the version without a commit matches
	stale := publish("stale", old)            // left out
	arts := []*pull_model.Artifact{current, noCommit, stale}

	vers, err := pull_model.FindSelectedArtifactVersions(ctx, arts, pull_model.ArtifactVersionSelector{CommitOID: head})
	require.NoError(t, err)
	require.Len(t, vers, 2)
	assert.Equal(t, head, vers[current.ID].Body)
	assert.Empty(t, vers[noCommit.ID].Body)

	vers, err = pull_model.FindSelectedArtifactVersions(ctx, arts, pull_model.ArtifactVersionSelector{All: true})
	require.NoError(t, err)
	require.Len(t, vers, 3)
	assert.Equal(t, old, vers[stale.ID].CommitOID)
	assert.Empty(t, vers[current.ID].CommitOID, "the newest version is shown")
}

func TestArtifactFiles(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx := t.Context()
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 3})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	art, _, err := PublishArtifact(ctx, nil, issue, doer, "screens", PublishArtifactOptions{Body: "![](a.png)"})
	require.NoError(t, err)

	png := []byte("\x89PNG\r\n\x1a\n")
	upload := func(content []byte) *repo_model.Attachment {
		attach, err := UploadArtifactFile(ctx, art, doer, "a.png", attachment_service.NewLimitedUploaderKnownSize(bytes.NewReader(content), int64(len(content))))
		require.NoError(t, err)
		return attach
	}
	first := upload(png)
	second := upload(append(png, 0))
	unittest.AssertNotExistsBean(t, &repo_model.Attachment{ID: first.ID}) // uploading the same name replaces the file

	// deleting the uploader removes their unlinked attachments, which must not include artifact files
	unlinked, err := repo_model.GetUnlinkedAttachmentsByUserID(ctx, doer.ID)
	require.NoError(t, err)
	for _, a := range unlinked {
		assert.NotEqual(t, second.ID, a.ID)
	}

	// a failed replace can leave an older copy, which deleting the file must remove too
	leftover := &repo_model.Attachment{UUID: "c0ffee00-0000-4000-8000-000000000001", Name: "a.png", RepoID: art.RepoID, PullArtifactID: art.ID, UploaderID: doer.ID}
	require.NoError(t, db.Insert(ctx, leftover))
	require.NoError(t, DeleteArtifactFile(ctx, art, "a.png"))
	unittest.AssertNotExistsBean(t, &repo_model.Attachment{ID: leftover.ID})
	unittest.AssertNotExistsBean(t, &repo_model.Attachment{ID: second.ID})
	second = upload(png)

	// a known file UUID must not be re-linked elsewhere, where deleting the comment or release would delete the file
	assert.ErrorIs(t, issues_model.UpdateIssueAttachments(ctx, issue.ID, []string{second.UUID}), util.ErrPermissionDenied)
	release := unittest.AssertExistsAndLoadBean(t, &repo_model.Release{RepoID: issue.RepoID}, unittest.OrderBy("id"))
	assert.ErrorIs(t, repo_model.AddReleaseAttachments(ctx, release.ID, []string{second.UUID}), util.ErrPermissionDenied)

	_, err = UploadArtifactFile(ctx, art, doer, "../a.png", attachment_service.NewLimitedUploaderKnownSize(bytes.NewReader(png), int64(len(png))))
	assert.ErrorIs(t, err, util.ErrUnprocessableContent)

	require.NoError(t, DeleteArtifact(ctx, art))
	unittest.AssertNotExistsBean(t, &repo_model.Attachment{ID: second.ID})
	unittest.AssertNotExistsBean(t, &pull_model.ArtifactVersion{ArtifactID: art.ID})
}

func TestGetArtifactCommitStatus(t *testing.T) {
	unittest.PrepareTestEnv(t)
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	const head = "985f0301dba5e7b34be866819cd15ad3d8f508ee"
	for _, c := range []struct {
		commit   string
		expected ArtifactCommitStatus
	}{
		{head, ArtifactCommitStatus{IsHead: true}},
		{"5c050d3b6d2db231ab1f64e324f1b6b9a0b181c2", ArtifactCommitStatus{CommitsBehind: 1}},
		{"65f1bf27bc3bf70f64657658635e66094edbcb4d", ArtifactCommitStatus{CommitsBehind: 2}},
		{"4a357436d925b5c974181ff12a994538ddc5a269", ArtifactCommitStatus{NotInHistory: true}},
		{"0000000000000000000000000000000000000001", ArtifactCommitStatus{NotInHistory: true}},
	} {
		status, err := GetArtifactCommitStatus(t.Context(), repo, head, c.commit)
		require.NoError(t, err)
		assert.Equal(t, c.expected, status, c.commit)
	}
}
