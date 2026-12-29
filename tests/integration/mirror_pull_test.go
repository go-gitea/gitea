// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/egress/policy"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/migration"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	mirror_service "gitea.dev/services/mirror"
	release_service "gitea.dev/services/release"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMirrorPull(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		ctx := t.Context()
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		repoPath := fmt.Sprintf("%s%s/%s.git", u.String(), repo.OwnerName, repo.Name)

		opts := migration.MigrateOptions{
			RepoName:    "test_mirror",
			Description: "Test mirror",
			Private:     false,
			Mirror:      true,
			CloneAddr:   repoPath,
			Wiki:        true,
			Releases:    true,
		}

		mirrorRepo, err := repo_service.CreateRepositoryDirectly(ctx, user, user, repo_service.CreateRepoOptions{
			Name:        opts.RepoName,
			Description: opts.Description,
			IsPrivate:   opts.Private,
			IsMirror:    opts.Mirror,
		}, false)
		assert.NoError(t, err)
		assert.True(t, mirrorRepo.IsMirror, "expected pull-mirror repo to be marked as a mirror immediately after its creation")

		mirrorRepo, err = repo_service.MigrateRepositoryGitData(ctx, user, mirrorRepo, opts, nil)
		assert.NoError(t, err)

		// these units should have been enabled
		mirrorRepo.Units = nil
		require.NoError(t, mirrorRepo.LoadUnits(ctx))
		assert.True(t, slices.ContainsFunc(mirrorRepo.Units, func(u *repo_model.RepoUnit) bool { return u.Type == unit.TypeReleases }))
		assert.True(t, slices.ContainsFunc(mirrorRepo.Units, func(u *repo_model.RepoUnit) bool { return u.Type == unit.TypeWiki }))

		gitRepo, err := git.OpenRepository(ctx, repo)
		assert.NoError(t, err)
		defer gitRepo.Close()

		findOptions := repo_model.FindReleasesOptions{
			IncludeDrafts: true,
			IncludeTags:   true,
			RepoID:        mirrorRepo.ID,
		}
		initCount, err := db.Count[repo_model.Release](t.Context(), findOptions)
		assert.NoError(t, err)
		assert.Zero(t, initCount) // no sync yet, so even though there is a tag in source repo, the mirror's release table is still empty

		assert.NoError(t, release_service.CreateRelease(ctx, gitRepo, &repo_model.Release{
			RepoID:       repo.ID,
			Repo:         repo,
			PublisherID:  user.ID,
			Publisher:    user,
			TagName:      "v0.2",
			Target:       "master",
			Title:        "v0.2 is released",
			Note:         "v0.2 is released",
			IsDraft:      false,
			IsPrerelease: false,
			IsTag:        true,
		}, nil, "", ""))

		_, err = repo_model.GetMirrorByRepoID(ctx, mirrorRepo.ID)
		assert.NoError(t, err)

		ok := mirror_service.SyncPullMirror(ctx, mirrorRepo.ID)
		assert.True(t, ok)

		mirror := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: mirrorRepo.ID})
		assert.Equal(t, mirror.UpdatedUnix, mirror.LastSyncUnix)
		assert.Equal(t, mirror.LastSyncUnix, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: mirrorRepo.ID}).UpdatedUnix)

		// actually there is a tag in the source repo, so after "sync", that tag will also come into the mirror
		initCount++

		count, err := db.Count[repo_model.Release](t.Context(), findOptions)
		assert.NoError(t, err)
		assert.Equal(t, initCount+1, count)

		release, err := repo_model.GetRelease(t.Context(), repo.ID, "v0.2")
		assert.NoError(t, err)
		assert.NoError(t, release_service.DeleteReleaseByID(ctx, repo, release, user, true))

		ok = mirror_service.SyncPullMirror(ctx, mirrorRepo.ID)
		assert.True(t, ok)

		count, err = db.Count[repo_model.Release](t.Context(), findOptions)
		assert.NoError(t, err)
		assert.Equal(t, initCount, count)

		mirror = unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: mirrorRepo.ID})
		lastMirrorSync := mirror.LastSyncUnix
		defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()
		assert.NoError(t, mirror_service.UpdateAddress(ctx, user, mirror, strings.TrimSuffix(repoPath, ".git")+"-missing.git"))
		assert.NoError(t, mirror_service.UpdateAddress(ctx, user, mirror, strings.TrimSuffix(repoPath, ".git")+"-missing.git"))
		unittest.AssertCount(t, &audit_model.Event{Action: audit_model.RepositoryMirrorPullUpdate}, 1)

		ok = mirror_service.SyncPullMirror(ctx, mirrorRepo.ID)
		assert.False(t, ok)

		mirror = unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: mirrorRepo.ID})
		assert.Equal(t, lastMirrorSync, mirror.LastSyncUnix)

		// TestMirrorPullSSRFRevalidation ensures a pull mirror re-validates its remote URL against
		// the migration allow/block list on every sync, so a mirror whose (network) remote now
		// points at a disallowed internal host is never fetched.
		t.Run("SSRFRevalidation", func(t *testing.T) {
			ctx := t.Context()
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				http.Redirect(w, r, "http://"+strings.Replace(r.Host, "127.0.0.1", "0.0.0.0", 1)+r.URL.RequestURI(), http.StatusFound)
			}))
			defer server.Close()

			mirror := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: 5})
			require.NoError(t, mirror_service.UpdateAddress(ctx, user, mirror, server.URL+"/repo.git"))
			assert.False(t, mirror_service.SyncPullMirror(ctx, mirror.RepoID))
			assert.EqualValues(t, 1, requests.Load(), "the git proxy must deny the redirect to a reserved address")

			require.NoError(t, mirror_service.UpdateAddress(ctx, user, mirror, gitrepo.RepoLocalPath(repo)))
			assert.False(t, mirror_service.SyncPullMirror(ctx, mirror.RepoID), "a local path remote must be refused")
			require.NoError(t, mirror_service.UpdateAddress(ctx, user, mirror, server.URL+"/repo.git"))

			defer test.MockVariableValue(&setting.Egress, setting.Egress)()
			setting.Egress.Migrations = setting.EgressPolicy{Mode: policy.Lax}
			assert.False(t, mirror_service.SyncPullMirror(ctx, mirror.RepoID))
			assert.EqualValues(t, 1, requests.Load(), "the disallowed internal remote must not be reached")
		})

		t.Run("SettingsHideCredentials", func(t *testing.T) {
			mirror := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: 5})
			require.NoError(t, mirror_service.UpdateAddress(t.Context(), user, mirror, "https://mirror-user:mirror-password@example.com/repo.git"))
			mirror.LFSEndpoint = "https://lfs-user:lfs-password@lfs.example.com/store"
			require.NoError(t, repo_model.UpdateMirror(t.Context(), mirror))

			session := loginUser(t, "user2")
			resp := session.MakeRequest(t, NewRequest(t, "GET", "/org3/repo5/settings"), http.StatusOK)
			for _, credential := range []string{"mirror-user", "mirror-password", "lfs-user", "lfs-password"} {
				assert.NotContains(t, resp.Body.String(), credential)
			}
			html := NewHTMLParser(t, resp.Body)
			assert.Equal(t, "https://example.com/repo.git", html.GetInputValueByName("mirror_address"))
			assert.Equal(t, "(Unchanged)", html.Find("#mirror_username").AttrOr("placeholder", ""), "stored credentials are only indicated")
			assert.Equal(t, "https://lfs.example.com/store", html.GetInputValueByName("mirror_lfs_endpoint"))
		})

		t.Run("ConvertToNormal", func(t *testing.T) {
			ctx := t.Context()
			require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(ctx, &repo_model.Repository{ID: mirrorRepo.ID, Description: "updated concurrently"}, "description"))
			require.NoError(t, repo_service.ConvertMirrorToNormalRepository(ctx, mirrorRepo))

			converted := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: mirrorRepo.ID})
			assert.False(t, converted.IsMirror)
			assert.Equal(t, "updated concurrently", converted.Description)
			unittest.AssertNotExistsBean(t, &repo_model.Mirror{RepoID: mirrorRepo.ID})
			unittest.AssertCount(t, &audit_model.Event{Action: audit_model.RepositoryConvertMirror}, 1)

			_, err := git.GetRemoteAddress(ctx, converted, "origin")
			assert.True(t, git.IsRemoteNotExistError(err))
		})
	})
}

func TestMirrorPullUpstreamDefaultBranchRenamed(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		ctx := t.Context()
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		diskPath := gitrepo.RepoLocalPath(repo)
		repoPath := fmt.Sprintf("%s%s/%s.git", u.String(), repo.OwnerName, repo.Name)

		opts := migration.MigrateOptions{RepoName: "test_mirror_rename", Mirror: true, CloneAddr: repoPath}
		mirrorRepo, err := repo_service.CreateRepositoryDirectly(ctx, user, user, repo_service.CreateRepoOptions{Name: opts.RepoName, IsMirror: true}, false)
		require.NoError(t, err)
		mirrorRepo, err = repo_service.MigrateRepositoryGitData(ctx, user, mirrorRepo, opts, nil)
		require.NoError(t, err)
		require.Equal(t, "master", mirrorRepo.DefaultBranch)

		require.NoError(t, gitcmd.NewCommand("branch", "-m", "master", "main").WithDir(diskPath).Run(ctx))
		require.NoError(t, gitcmd.NewCommand("symbolic-ref", "HEAD", "refs/heads/main").WithDir(diskPath).Run(ctx))

		require.True(t, mirror_service.SyncPullMirror(ctx, mirrorRepo.ID))

		mirrorRepo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: mirrorRepo.ID})
		assert.Equal(t, "main", mirrorRepo.DefaultBranch)
		gitDefault, err := git.GetDefaultBranch(ctx, mirrorRepo)
		require.NoError(t, err)
		assert.Equal(t, "main", gitDefault)

		require.True(t, mirror_service.SyncPullMirror(ctx, mirrorRepo.ID))
		assert.Equal(t, "main", unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: mirrorRepo.ID}).DefaultBranch)

		// An older mirror already synced the rename but kept the deleted branch as its default.
		mirrorRepo.DefaultBranch = "master"
		require.NoError(t, repo_model.UpdateRepositoryColsWithAutoTime(ctx, mirrorRepo, "default_branch"))
		require.NoError(t, git.SetDefaultBranch(ctx, mirrorRepo, "master"))
		require.True(t, mirror_service.SyncPullMirror(ctx, mirrorRepo.ID))
		assert.Equal(t, "main", unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: mirrorRepo.ID}).DefaultBranch)
		gitDefault, err = git.GetDefaultBranch(ctx, mirrorRepo)
		require.NoError(t, err)
		assert.Equal(t, "main", gitDefault)

		// Keep an existing default chosen locally even if it differs from upstream.
		mirrorRepo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: mirrorRepo.ID})
		require.NoError(t, repo_service.SetRepoDefaultBranch(ctx, mirrorRepo, "branch2"))
		require.True(t, mirror_service.SyncPullMirror(ctx, mirrorRepo.ID))
		assert.Equal(t, "branch2", unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: mirrorRepo.ID}).DefaultBranch)
	})
}
