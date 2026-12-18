// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	unit_model "gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	issue_indexer "gitea.dev/modules/indexer/issues"
	"gitea.dev/modules/optional"
	api "gitea.dev/modules/structs"
	mirror_service "gitea.dev/services/mirror"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// getRepoEditOptionFromRepo gets the options for an existing repo exactly as is
func getRepoEditOptionFromRepo(repo *repo_model.Repository) *api.EditRepoOption {
	ctx := context.TODO()
	name := repo.Name
	description := repo.Description
	website := repo.Website
	private := repo.IsPrivate
	hasIssues := false
	var internalTracker *api.InternalTracker
	var externalTracker *api.ExternalTracker
	if unit, err := repo.GetUnit(ctx, unit_model.TypeIssues); err == nil {
		config := unit.IssuesConfig()
		hasIssues = true
		internalTracker = &api.InternalTracker{
			EnableTimeTracker:                config.EnableTimetracker,
			AllowOnlyContributorsToTrackTime: config.AllowOnlyContributorsToTrackTime,
			EnableIssueDependencies:          config.EnableDependencies,
		}
	}
	if unit, err := repo.GetUnit(ctx, unit_model.TypeExternalTracker); err == nil {
		config := unit.ExternalTrackerConfig()
		hasIssues = true
		externalTracker = &api.ExternalTracker{
			ExternalTrackerURL:           config.ExternalTrackerURL,
			ExternalTrackerFormat:        config.ExternalTrackerFormat,
			ExternalTrackerStyle:         config.ExternalTrackerStyle,
			ExternalTrackerRegexpPattern: config.ExternalTrackerRegexpPattern,
		}
	}
	hasWiki := false
	var externalWiki *api.ExternalWiki
	if _, err := repo.GetUnit(ctx, unit_model.TypeWiki); err == nil {
		hasWiki = true
	} else if unit, err := repo.GetUnit(ctx, unit_model.TypeExternalWiki); err == nil {
		hasWiki = true
		externalWiki = &api.ExternalWiki{
			ExternalWikiURL: unit.ExternalWikiConfig().ExternalWikiURL,
		}
	}
	defaultBranch := repo.DefaultBranch
	hasPullRequests := false
	ignoreWhitespaceConflicts := false
	allowMerge := false
	allowRebase := false
	allowRebaseMerge := false
	allowSquash := false
	allowFastForwardOnly := false
	allowMergeUpdate := false
	allowRebaseUpdate := false
	defaultUpdateStyle := string(repo_model.UpdateStyleMerge)
	if unit, err := repo.GetUnit(ctx, unit_model.TypePullRequests); err == nil {
		config := unit.PullRequestsConfig()
		hasPullRequests = true
		ignoreWhitespaceConflicts = config.IgnoreWhitespaceConflicts
		allowMerge = config.AllowMerge
		allowRebase = config.AllowRebase
		allowRebaseMerge = config.AllowRebaseMerge
		allowSquash = config.AllowSquash
		allowFastForwardOnly = config.AllowFastForwardOnly
		allowMergeUpdate = config.AllowMergeUpdate
		allowRebaseUpdate = config.AllowRebaseUpdate
		defaultUpdateStyle = string(config.DefaultUpdateStyle)
	}
	archived := repo.IsArchived
	hasProjects := false
	var projectsMode *string
	if unit, err := repo.GetUnit(ctx, unit_model.TypeProjects); err == nil && unit != nil {
		hasProjects = true
		pm := string(unit.ProjectsConfig().ProjectsMode)
		projectsMode = &pm
	}
	hasCode := repo.UnitEnabled(ctx, unit_model.TypeCode)
	hasPackages := repo.UnitEnabled(ctx, unit_model.TypePackages)
	hasReleases := repo.UnitEnabled(ctx, unit_model.TypeReleases)
	hasActions := false
	if unit, err := repo.GetUnit(ctx, unit_model.TypeActions); err == nil && unit != nil {
		hasActions = true
		// TODO: expose action config of repo to api
		// actionsConfig = &api.RepoActionsConfig{
		// 	DisabledWorkflows: unit.ActionsConfig().DisabledWorkflows,
		// }
	}
	return &api.EditRepoOption{
		Name:                      &name,
		Description:               &description,
		Website:                   &website,
		Private:                   &private,
		HasIssues:                 &hasIssues,
		HasProjects:               &hasProjects,
		ProjectsMode:              projectsMode,
		HasCode:                   &hasCode,
		HasPackages:               &hasPackages,
		HasReleases:               &hasReleases,
		HasActions:                &hasActions,
		ExternalTracker:           externalTracker,
		InternalTracker:           internalTracker,
		HasWiki:                   &hasWiki,
		ExternalWiki:              externalWiki,
		DefaultBranch:             &defaultBranch,
		HasPullRequests:           &hasPullRequests,
		IgnoreWhitespaceConflicts: &ignoreWhitespaceConflicts,
		AllowMerge:                &allowMerge,
		AllowRebase:               &allowRebase,
		AllowRebaseMerge:          &allowRebaseMerge,
		AllowSquash:               &allowSquash,
		AllowFastForwardOnly:      &allowFastForwardOnly,
		AllowMergeUpdate:          &allowMergeUpdate,
		AllowRebaseUpdate:         &allowRebaseUpdate,
		DefaultUpdateStyle:        &defaultUpdateStyle,
		Archived:                  &archived,
	}
}

// getNewRepoEditOption Gets the options to change everything about an existing repo by adding to strings or changing
// the boolean
func getNewRepoEditOption(opts *api.EditRepoOption) *api.EditRepoOption {
	// Gives a new property to everything
	name := *opts.Name + "renamed"
	description := "new description"
	website := "http://wwww.newwebsite.com"
	private := !*opts.Private
	hasIssues := !*opts.HasIssues
	hasWiki := !*opts.HasWiki
	hasProjects := !*opts.HasProjects
	hasCode := !*opts.HasCode
	hasPackages := !*opts.HasPackages
	hasReleases := !*opts.HasReleases
	hasActions := !*opts.HasActions
	defaultBranch := "master"
	hasPullRequests := !*opts.HasPullRequests
	ignoreWhitespaceConflicts := !*opts.IgnoreWhitespaceConflicts
	allowMerge := !*opts.AllowMerge
	allowRebase := !*opts.AllowRebase
	allowRebaseMerge := !*opts.AllowRebaseMerge
	allowSquash := !*opts.AllowSquash
	allowMergeUpdate := false
	allowRebaseUpdate := true
	defaultUpdateStyle := string(repo_model.UpdateStyleRebase)
	archived := !*opts.Archived

	return &api.EditRepoOption{
		Name:                      &name,
		Description:               &description,
		Website:                   &website,
		Private:                   &private,
		DefaultBranch:             &defaultBranch,
		HasIssues:                 &hasIssues,
		HasWiki:                   &hasWiki,
		HasProjects:               &hasProjects,
		HasCode:                   &hasCode,
		HasPackages:               &hasPackages,
		HasReleases:               &hasReleases,
		HasActions:                &hasActions,
		HasPullRequests:           &hasPullRequests,
		IgnoreWhitespaceConflicts: &ignoreWhitespaceConflicts,
		AllowMerge:                &allowMerge,
		AllowRebase:               &allowRebase,
		AllowRebaseMerge:          &allowRebaseMerge,
		AllowSquash:               &allowSquash,
		AllowMergeUpdate:          &allowMergeUpdate,
		AllowRebaseUpdate:         &allowRebaseUpdate,
		DefaultUpdateStyle:        &defaultUpdateStyle,
		Archived:                  &archived,
	}
}

func TestAPIRepoEdit(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		bFalse, bTrue := false, true

		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})         // owner of the repo1 & repo16
		org3 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})          // owner of the repo3, is an org
		user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})         // owner of neither repos
		repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})   // public repo
		repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})   // public repo
		repo15 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 15}) // empty repo
		repo16 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 16}) // private repo

		// Get user2's token
		session := loginUser(t, user2.Name)
		token2 := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
		// Get user4's token
		session = loginUser(t, user4.Name)
		token4 := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

		// Test editing a repo1 which user2 owns, changing name and many properties
		origRepoEditOption := getRepoEditOptionFromRepo(repo1)
		assert.True(t, *origRepoEditOption.HasCode)
		assert.True(t, *origRepoEditOption.HasPackages)
		assert.True(t, *origRepoEditOption.HasProjects)
		assert.True(t, *origRepoEditOption.HasReleases)
		assert.True(t, *origRepoEditOption.HasActions)
		repoEditOption := getNewRepoEditOption(origRepoEditOption)
		req := NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, repo1.Name), &repoEditOption).
			AddTokenAuth(token2)
		resp := MakeRequest(t, req, http.StatusOK)
		repo := DecodeJSON(t, resp, &api.Repository{})
		assert.NotNil(t, repo)
		// check response
		assert.Equal(t, *repoEditOption.Name, repo.Name)
		assert.Equal(t, *repoEditOption.Description, repo.Description)
		assert.Equal(t, *repoEditOption.Website, repo.Website)
		assert.Equal(t, *repoEditOption.Archived, repo.Archived)
		// check repo1 from database
		repo1edited := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		repo1editedOption := getRepoEditOptionFromRepo(repo1edited)
		assert.Equal(t, *repoEditOption.Name, *repo1editedOption.Name)
		assert.Equal(t, *repoEditOption.Description, *repo1editedOption.Description)
		assert.Equal(t, *repoEditOption.Website, *repo1editedOption.Website)
		assert.Equal(t, *repoEditOption.Archived, *repo1editedOption.Archived)
		assert.Equal(t, *repoEditOption.Private, *repo1editedOption.Private)
		assert.Equal(t, *repoEditOption.HasWiki, *repo1editedOption.HasWiki)
		assert.Equal(t, *repoEditOption.HasCode, *repo1editedOption.HasCode)
		assert.Equal(t, *repoEditOption.HasPackages, *repo1editedOption.HasPackages)
		assert.Equal(t, *repoEditOption.HasProjects, *repo1editedOption.HasProjects)
		assert.Equal(t, *repoEditOption.HasReleases, *repo1editedOption.HasReleases)
		assert.Equal(t, *repoEditOption.HasActions, *repo1editedOption.HasActions)

		// Test editing repo1 to use internal issue and wiki (default)
		*repoEditOption.HasIssues = true
		repoEditOption.ExternalTracker = nil
		repoEditOption.InternalTracker = &api.InternalTracker{
			EnableTimeTracker:                false,
			AllowOnlyContributorsToTrackTime: false,
			EnableIssueDependencies:          false,
		}
		*repoEditOption.HasWiki = true
		repoEditOption.ExternalWiki = nil
		url := fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, *repoEditOption.Name)
		req = NewRequestWithJSON(t, "PATCH", url, &repoEditOption).
			AddTokenAuth(token2)
		resp = MakeRequest(t, req, http.StatusOK)
		repo = DecodeJSON(t, resp, &api.Repository{})
		assert.NotNil(t, repo)
		// check repo1 was written to database
		repo1edited = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		repo1editedOption = getRepoEditOptionFromRepo(repo1edited)
		assert.True(t, *repo1editedOption.HasIssues)
		assert.Nil(t, repo1editedOption.ExternalTracker)
		assert.Equal(t, *repo1editedOption.InternalTracker, *repoEditOption.InternalTracker)
		assert.True(t, *repo1editedOption.HasWiki)
		assert.Nil(t, repo1editedOption.ExternalWiki)

		// Test editing repo1 to use external issue and wiki
		repoEditOption.ExternalTracker = &api.ExternalTracker{
			ExternalTrackerURL:    "http://www.somewebsite.com",
			ExternalTrackerFormat: "http://www.somewebsite.com/{user}/{repo}?issue={index}",
			ExternalTrackerStyle:  "alphanumeric",
		}
		repoEditOption.ExternalWiki = &api.ExternalWiki{
			ExternalWikiURL: "http://www.somewebsite.com",
		}
		req = NewRequestWithJSON(t, "PATCH", url, &repoEditOption).
			AddTokenAuth(token2)
		resp = MakeRequest(t, req, http.StatusOK)
		repo = DecodeJSON(t, resp, &api.Repository{})
		assert.NotNil(t, repo)
		// check repo1 was written to database
		repo1edited = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		repo1editedOption = getRepoEditOptionFromRepo(repo1edited)
		assert.True(t, *repo1editedOption.HasIssues)
		assert.Equal(t, *repo1editedOption.ExternalTracker, *repoEditOption.ExternalTracker)
		assert.True(t, *repo1editedOption.HasWiki)
		assert.Equal(t, *repo1editedOption.ExternalWiki, *repoEditOption.ExternalWiki)
		assert.False(t, *repo1editedOption.HasCode)
		assert.False(t, *repo1editedOption.HasPackages)
		assert.False(t, *repo1editedOption.HasProjects)
		assert.False(t, *repo1editedOption.HasReleases)
		assert.False(t, *repo1editedOption.HasActions)

		repoEditOption.ExternalTracker.ExternalTrackerStyle = "regexp"
		repoEditOption.ExternalTracker.ExternalTrackerRegexpPattern = `(\d+)`
		req = NewRequestWithJSON(t, "PATCH", url, &repoEditOption).
			AddTokenAuth(token2)
		resp = MakeRequest(t, req, http.StatusOK)
		repo = DecodeJSON(t, resp, &api.Repository{})
		assert.NotNil(t, repo)
		repo1edited = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		repo1editedOption = getRepoEditOptionFromRepo(repo1edited)
		assert.True(t, *repo1editedOption.HasIssues)
		assert.Equal(t, *repo1editedOption.ExternalTracker, *repoEditOption.ExternalTracker)

		// Do some tests with invalid URL for external tracker and wiki
		repoEditOption.ExternalTracker.ExternalTrackerURL = "htp://www.somewebsite.com"
		req = NewRequestWithJSON(t, "PATCH", url, &repoEditOption).
			AddTokenAuth(token2)
		MakeRequest(t, req, http.StatusUnprocessableEntity)
		repoEditOption.ExternalTracker.ExternalTrackerURL = "http://www.somewebsite.com"
		repoEditOption.ExternalTracker.ExternalTrackerFormat = "http://www.somewebsite.com/{user/{repo}?issue={index}"
		req = NewRequestWithJSON(t, "PATCH", url, &repoEditOption).
			AddTokenAuth(token2)
		MakeRequest(t, req, http.StatusUnprocessableEntity)
		repoEditOption.ExternalTracker.ExternalTrackerFormat = "http://www.somewebsite.com/" + strings.Repeat("{index}", 40)
		req = NewRequestWithJSON(t, "PATCH", url, &repoEditOption).
			AddTokenAuth(token2)
		resp = MakeRequest(t, req, http.StatusUnprocessableEntity)
		assert.Equal(t, "[ExternalTrackerFormat]: MaxSize", DecodeJSON(t, resp, &api.APIError{}).Message)
		repoEditOption.ExternalTracker.ExternalTrackerFormat = "http://www.somewebsite.com/{user}/{repo}?issue={index}"
		repoEditOption.ExternalWiki.ExternalWikiURL = "htp://www.somewebsite.com"
		req = NewRequestWithJSON(t, "PATCH", url, &repoEditOption).
			AddTokenAuth(token2)
		MakeRequest(t, req, http.StatusUnprocessableEntity)

		// Test small repo change through API with issue and wiki option not set; They shall not be touched.
		*repoEditOption.Description = "small change"
		repoEditOption.HasIssues = nil
		repoEditOption.ExternalTracker = nil
		repoEditOption.HasWiki = nil
		repoEditOption.ExternalWiki = nil
		req = NewRequestWithJSON(t, "PATCH", url, &repoEditOption).
			AddTokenAuth(token2)
		resp = MakeRequest(t, req, http.StatusOK)
		repo = DecodeJSON(t, resp, &api.Repository{})
		assert.NotNil(t, repo)
		// check repo1 was written to database
		repo1edited = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		repo1editedOption = getRepoEditOptionFromRepo(repo1edited)
		assert.Equal(t, *repo1editedOption.Description, *repoEditOption.Description)
		assert.True(t, *repo1editedOption.HasIssues)
		assert.NotNil(t, *repo1editedOption.ExternalTracker)
		assert.True(t, *repo1editedOption.HasWiki)
		assert.NotNil(t, *repo1editedOption.ExternalWiki)
		assert.False(t, *repo1editedOption.HasCode)
		assert.False(t, *repo1editedOption.HasPackages)
		assert.False(t, *repo1editedOption.HasProjects)
		assert.False(t, *repo1editedOption.HasReleases)
		assert.False(t, *repo1editedOption.HasActions)

		// reset repo in db
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, *repoEditOption.Name), &origRepoEditOption).
			AddTokenAuth(token2)
		_ = MakeRequest(t, req, http.StatusOK)

		// Test editing a non-existing repo
		name := "repodoesnotexist"
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, name), &api.EditRepoOption{Name: &name}).
			AddTokenAuth(token2)
		_ = MakeRequest(t, req, http.StatusNotFound)

		// Test editing repo16 by user4 who does not have write access
		origRepoEditOption = getRepoEditOptionFromRepo(repo16)
		repoEditOption = getNewRepoEditOption(origRepoEditOption)
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, repo16.Name), &repoEditOption).
			AddTokenAuth(token4)
		MakeRequest(t, req, http.StatusNotFound)

		// Tests a repo with no token given so will fail
		origRepoEditOption = getRepoEditOptionFromRepo(repo16)
		repoEditOption = getNewRepoEditOption(origRepoEditOption)
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, repo16.Name), &repoEditOption)
		_ = MakeRequest(t, req, http.StatusNotFound)

		// Test using access token for a private repo that the user of the token owns
		origRepoEditOption = getRepoEditOptionFromRepo(repo16)
		repoEditOption = getNewRepoEditOption(origRepoEditOption)
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, repo16.Name), &repoEditOption).
			AddTokenAuth(token2)
		_ = MakeRequest(t, req, http.StatusOK)
		// reset repo in db
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, *repoEditOption.Name), &origRepoEditOption).
			AddTokenAuth(token2)
		_ = MakeRequest(t, req, http.StatusOK)

		// Test making a repo public that is private
		repo16 = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 16})
		assert.True(t, repo16.IsPrivate)
		repoEditOption = &api.EditRepoOption{
			Private: &bFalse,
		}
		url = fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, repo16.Name)
		req = NewRequestWithJSON(t, "PATCH", url, &repoEditOption).
			AddTokenAuth(token2)
		_ = MakeRequest(t, req, http.StatusOK)
		repo16 = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 16})
		assert.False(t, repo16.IsPrivate)
		// Make it private again
		repoEditOption.Private = &bTrue
		req = NewRequestWithJSON(t, "PATCH", url, &repoEditOption).
			AddTokenAuth(token2)
		_ = MakeRequest(t, req, http.StatusOK)

		// Test to change empty repo
		assert.False(t, repo15.IsArchived)
		url = fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, repo15.Name)
		req = NewRequestWithJSON(t, "PATCH", url, &api.EditRepoOption{
			Archived: &bTrue,
		}).AddTokenAuth(token2)
		_ = MakeRequest(t, req, http.StatusOK)
		repo15 = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 15})
		assert.True(t, repo15.IsArchived)
		req = NewRequestWithJSON(t, "PATCH", url, &api.EditRepoOption{
			Archived: &bFalse,
		}).AddTokenAuth(token2)
		_ = MakeRequest(t, req, http.StatusOK)

		// Test using org repo "org3/repo3" where user2 is a collaborator
		origRepoEditOption = getRepoEditOptionFromRepo(repo3)
		repoEditOption = getNewRepoEditOption(origRepoEditOption)
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", org3.Name, repo3.Name), &repoEditOption).
			AddTokenAuth(token2)
		MakeRequest(t, req, http.StatusOK)
		// reset repo in db
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", org3.Name, *repoEditOption.Name), &origRepoEditOption).
			AddTokenAuth(token2)
		_ = MakeRequest(t, req, http.StatusOK)

		// Test using org repo "org3/repo3" with no user token
		origRepoEditOption = getRepoEditOptionFromRepo(repo3)
		repoEditOption = getNewRepoEditOption(origRepoEditOption)
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", org3.Name, repo3.Name), &repoEditOption)
		MakeRequest(t, req, http.StatusNotFound)

		// Test using repo "user2/repo1" where user4 is a NOT collaborator
		origRepoEditOption = getRepoEditOptionFromRepo(repo1)
		repoEditOption = getNewRepoEditOption(origRepoEditOption)
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, repo1.Name), &repoEditOption).
			AddTokenAuth(token4)
		MakeRequest(t, req, http.StatusForbidden)

		// Test updating pull request settings without setting has_pull_requests
		repo1 = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		url = fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, repo1.Name)
		req = NewRequestWithJSON(t, "PATCH", url, &api.EditRepoOption{
			DefaultDeleteBranchAfterMerge: &bTrue,
		}).AddTokenAuth(token2)
		resp = MakeRequest(t, req, http.StatusOK)
		repo = DecodeJSON(t, resp, &api.Repository{})
		assert.True(t, repo.DefaultDeleteBranchAfterMerge)
		// reset
		req = NewRequestWithJSON(t, "PATCH", url, &api.EditRepoOption{
			DefaultDeleteBranchAfterMerge: &bFalse,
		}).AddTokenAuth(token2)
		_ = MakeRequest(t, req, http.StatusOK)

		// Test updating mirror password without changing the existing username
		ctx := t.Context()
		mirrorRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})
		mirror := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: 5})
		newPassword := "updated-password"

		require.NoError(t, mirror_service.UpdateAddress(ctx, user2, mirror, "https://existing-user:existing-password@127.0.0.1/user2/repo1.git"))
		mirrorRepo.OriginalURL = "https://localhost/user2/repo1"
		require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(ctx, mirrorRepo, "original_url"))

		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", mirrorRepo.OwnerName, mirrorRepo.Name), &api.EditRepoOption{
			MirrorPassword: &newPassword,
		}).AddTokenAuth(token2)
		MakeRequest(t, req, http.StatusOK)

		updatedMirror := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: mirrorRepo.ID})
		assert.Equal(t, "https://127.0.0.1/user2/repo1.git", updatedMirror.RemoteAddress)

		updatedRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: mirrorRepo.ID})
		assert.Equal(t, mirrorRepo.OriginalURL, updatedRepo.OriginalURL)

		remoteURL, err := git.ParseRemoteAddressURL(ctx, updatedRepo, updatedMirror.GetRemoteName())
		require.NoError(t, err)
		assert.Equal(t, "127.0.0.1", remoteURL.Host)
		require.NotNil(t, remoteURL.User)
		assert.Equal(t, "existing-user", remoteURL.User.Username())
		password, ok := remoteURL.User.Password()
		require.True(t, ok)
		assert.Equal(t, newPassword, password)

		// Test updating mirror token without guessing a username
		token := "mirror-token-value"

		require.NoError(t, mirror_service.UpdateAddress(ctx, user2, mirror, "https://127.0.0.1/user2/repo1.git"))

		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", mirrorRepo.OwnerName, mirrorRepo.Name), &api.EditRepoOption{
			MirrorToken: &token,
		}).AddTokenAuth(token2)
		MakeRequest(t, req, http.StatusOK)

		updatedMirror = unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: mirrorRepo.ID})
		assert.Equal(t, "https://127.0.0.1/user2/repo1.git", updatedMirror.RemoteAddress)

		updatedRepo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: mirrorRepo.ID})
		assert.Equal(t, "https://127.0.0.1/user2/repo1.git", updatedRepo.OriginalURL)

		remoteURL, err = git.ParseRemoteAddressURL(ctx, updatedRepo, updatedMirror.GetRemoteName())
		require.NoError(t, err)
		require.NotNil(t, remoteURL.User)
		assert.Empty(t, remoteURL.User.Username())
		password, ok = remoteURL.User.Password()
		require.True(t, ok)
		assert.Equal(t, token, password)
	})
}

func TestAPIRepoEditArchivedIssueIndexer(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	token := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteRepository)
	for _, archived := range []bool{true, false} {
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/user2/repo1", &api.EditRepoOption{Archived: new(archived)}).AddTokenAuth(token), http.StatusOK)
		require.Eventually(t, func() bool {
			ids, _, err := issue_indexer.SearchIssues(t.Context(), &issue_indexer.SearchOptions{Keyword: "issue1", RepoIDs: []int64{1}, IsArchived: optional.Some(archived)})
			return err == nil && slices.Contains(ids, 1)
		}, 10*time.Second, 10*time.Millisecond)
	}
}

func TestAPIRepoEditPullSettings(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	session := loginUser(t, user2.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	repoURL := fmt.Sprintf("/api/v1/repos/%s/%s", user2.Name, repo1.Name)

	allowMergeUpdate := false
	allowRebaseUpdate := false
	req := NewRequestWithJSON(t, "PATCH", repoURL, &api.EditRepoOption{
		AllowMergeUpdate:  &allowMergeUpdate,
		AllowRebaseUpdate: &allowRebaseUpdate,
	}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusBadRequest)

	allowRebaseUpdate = true
	defaultUpdateStyle := string(repo_model.UpdateStyleMerge)
	req = NewRequestWithJSON(t, "PATCH", repoURL, &api.EditRepoOption{
		AllowMergeUpdate:   &allowMergeUpdate,
		AllowRebaseUpdate:  &allowRebaseUpdate,
		DefaultUpdateStyle: &defaultUpdateStyle,
	}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusBadRequest)

	req = NewRequestWithJSON(t, "PATCH", repoURL, &api.EditRepoOption{
		SquashMergeCommitMessage: new("invalid"),
	}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusBadRequest)

	req = NewRequestWithJSON(t, "PATCH", repoURL, &api.EditRepoOption{
		SquashMergeCommitMessage: new(string(repo_model.SquashMergeMessageBlank)),
	}).AddTokenAuth(token)
	assert.Equal(t, string(repo_model.SquashMergeMessageBlank), DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.Repository{}).SquashMergeCommitMessage)
}
