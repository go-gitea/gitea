// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages_test

import (
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	pages_model "gitea.dev/models/pages"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	pages_content "gitea.dev/modules/pages"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"
	pages_service "gitea.dev/services/pages"

	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func registerPagesInstance(t *testing.T, rootURL string) *pages_model.Instance {
	t.Helper()
	instance, _, err := pages_service.CreateInstance(t.Context())
	require.NoError(t, err)
	instance, err = pages_service.RegisterInstanceRootURL(t.Context(), instance.ID, instance.TokenHash, rootURL)
	require.NoError(t, err)
	return instance
}

func createPagesSiteWithVersion(t *testing.T) (*pages_model.Site, *pages_model.Version) {
	t.Helper()
	site, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{Enabled: true, SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	version := &pages_model.Version{RepoID: site.RepoID, TarGzSHA256: strings.Repeat("a", 64), OriginType: pages_model.VersionOriginActions}
	require.NoError(t, pages_model.InsertVersion(t.Context(), version))
	site.CurrentVersionID = version.ID
	require.NoError(t, pages_model.UpdateSite(t.Context(), site))
	return site, version
}

func uploadPagesVersion(t *testing.T, content string) *pages_service.ContentCommitResult {
	t.Helper()
	archive := test.WriteTarCompression(gzip.NewWriter, map[string]string{"index.html": content})
	result, err := pages_service.CommitUploadContent(t.Context(), 1, archive)
	require.NoError(t, err)
	return result
}

func TestPagesContentCommitPreservesSource(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	_, err := pages_service.CommitUploadContent(t.Context(), 1, bytes.NewBufferString("not gzip"))
	require.ErrorIs(t, err, pages_content.ErrInvalidArchive)
	_, has, err := pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.False(t, has)

	first := uploadPagesVersion(t, "first site")
	resetLimit := test.MockVariableValue(&setting.Pages.MaxTarGzSize, int64(4))
	_, err = pages_service.CommitUploadContent(t.Context(), 1, bytes.NewBufferString("too large"))
	resetLimit()
	require.ErrorIs(t, err, pages_content.ErrArchiveTooLarge)
	site, has, err := pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, has)
	require.False(t, site.Enabled, "an initial upload selects the source but keeps the site closed")
	require.Equal(t, first.Version.ID, site.CurrentVersionID)

	site, err = pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{
		Enabled: true, SourceType: pages_model.PublishSourceBranch, SourceBranch: "master", SourcePath: "docs",
	})
	require.NoError(t, err)
	site.SourceCommitID = strings.Repeat("a", 40)
	site.SourceNextCheckUnix = 123
	require.NoError(t, pages_model.UpdateSite(t.Context(), site))

	uploaded := uploadPagesVersion(t, "manual version")
	require.Equal(t, pages_model.VersionOriginUpload, uploaded.Version.OriginType)
	site, has, err = pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, has)
	require.Equal(t, uploaded.Version.ID, site.CurrentVersionID)
	require.Equal(t, pages_model.PublishSourceBranch, site.SourceType)
	require.Equal(t, "master", site.SourceBranch)
	require.Equal(t, "docs", site.SourcePath)
	require.Equal(t, strings.Repeat("a", 40), site.SourceCommitID)
	require.Equal(t, int64(123), site.SourceNextCheckUnix)

	settings := pages_service.SiteSettings{SourceType: site.SourceType, SourceBranch: site.SourceBranch, SourcePath: site.SourcePath}
	_, err = pages_service.SaveSiteSettings(t.Context(), 1, settings)
	require.NoError(t, err)
	settings.Enabled = true
	site, err = pages_service.SaveSiteSettings(t.Context(), 1, settings)
	require.NoError(t, err)
	require.Zero(t, site.SourceNextCheckUnix)
	require.Equal(t, strings.Repeat("a", 40), site.SourceCommitID)
}

func TestPagesVersionRetentionSettingPreservesDeploymentState(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	site, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{
		Enabled: true, SourceType: pages_model.PublishSourceArtifact,
	})
	require.NoError(t, err)
	require.Equal(t, pages_model.DefaultVersionRetentionCount, site.VersionRetentionCount)
	previousUpdate := site.PagesUpdatedUnixNano

	retentionCount := 2
	site, err = pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{
		Enabled: true, SourceType: pages_model.PublishSourceArtifact, VersionRetentionCount: &retentionCount,
	})
	require.NoError(t, err)
	require.Equal(t, retentionCount, site.VersionRetentionCount)
	require.Equal(t, previousUpdate, site.PagesUpdatedUnixNano)

	for _, invalid := range []int{pages_model.MinVersionRetentionCount - 1, pages_model.MaxVersionRetentionCount + 1} {
		_, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{
			Enabled: true, SourceType: pages_model.PublishSourceArtifact, VersionRetentionCount: &invalid,
		})
		require.Error(t, err)
	}
}

func TestPagesPrivateRepositoryCanExplicitlyPublishPublicSite(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2, IsPrivate: true})
	_, err := pages_service.SaveSiteSettings(t.Context(), repo.ID, pages_service.SiteSettings{Enabled: true, SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	stored := unittest.AssertExistsAndLoadBean(t, &pages_model.Site{RepoID: repo.ID}, unittest.OrderBy("repo_id"))
	require.True(t, stored.Enabled)
}

func TestPagesInstanceRegistrationAndAuthentication(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	instance, token, err := pages_service.CreateInstance(t.Context())
	require.NoError(t, err)
	require.Len(t, token, 43)
	require.Len(t, instance.TokenHash, 64)

	authenticated, err := pages_service.AuthenticateInstance(t.Context(), "bEaReR\t"+token)
	require.NoError(t, err)
	require.Equal(t, instance.ID, authenticated.ID)
	_, err = pages_service.AuthenticateInstance(t.Context(), "Bearer wrong")
	require.ErrorIs(t, err, util.ErrNotExist)
	_, err = pages_service.AuthenticateInstance(t.Context(), "Bearer "+token+" extra")
	require.ErrorIs(t, err, util.ErrNotExist)

	registered, err := pages_service.RegisterInstanceRootURL(t.Context(), instance.ID, instance.TokenHash, "https://pages.example.test")
	require.NoError(t, err)
	require.NotZero(t, registered.RootUpdatedUnixNano)
	originalRootTime := registered.RootUpdatedUnixNano
	same, err := pages_service.RegisterInstanceRootURL(t.Context(), instance.ID, instance.TokenHash, "https://pages.example.test")
	require.NoError(t, err)
	require.Equal(t, registered.RootUpdatedUnixNano, same.RootUpdatedUnixNano)

	second, secondToken, err := pages_service.CreateInstance(t.Context())
	require.NoError(t, err)
	second, err = pages_service.RegisterInstanceRootURL(t.Context(), second.ID, second.TokenHash, "https://PAGES.example.test/")
	require.NoError(t, err)
	require.Equal(t, registered.RootURL, second.RootURL)
	authenticatedSecond, err := pages_service.AuthenticateInstance(t.Context(), "Bearer "+secondToken)
	require.NoError(t, err)
	require.Equal(t, second.ID, authenticatedSecond.ID)

	require.NoError(t, pages_model.InsertInstanceResult(t.Context(), &pages_model.InstanceResult{
		InstanceID: instance.ID, RepoID: 1, AppliedRootUpdatedUnixNano: originalRootTime,
	}))
	nextToken, err := pages_service.ResetInstanceCredential(t.Context(), instance.ID)
	require.NoError(t, err)
	require.NotEqual(t, token, nextToken)
	_, err = pages_service.AuthenticateInstance(t.Context(), "Bearer "+token)
	require.ErrorIs(t, err, util.ErrNotExist)
	resetInstance, err := pages_service.AuthenticateInstance(t.Context(), "Bearer "+nextToken)
	require.NoError(t, err)
	require.Greater(t, resetInstance.RootUpdatedUnixNano, originalRootTime)
	require.Zero(t, resetInstance.LastCommunicationUnix)
	authenticated.LastCommunicationUnix = 0
	require.NoError(t, pages_service.RecordInstanceCommunication(t.Context(), authenticated))
	resetInstance, has, err := pages_model.GetInstanceByID(t.Context(), instance.ID)
	require.NoError(t, err)
	require.True(t, has)
	require.Zero(t, resetInstance.LastCommunicationUnix, "an in-flight request with the old credential must not update the reset instance")
	_, has, err = pages_model.GetInstanceResult(t.Context(), instance.ID, 1)
	require.NoError(t, err)
	require.False(t, has)
	reregistered, err := pages_service.RegisterInstanceRootURL(t.Context(), instance.ID, resetInstance.TokenHash, "https://pages.example.test")
	require.NoError(t, err)
	require.Equal(t, resetInstance.RootUpdatedUnixNano, reregistered.RootUpdatedUnixNano)
}

func TestPagesDomainConflicts(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.AppDomain, "Gitea.Example.Test")()

	instance, _, err := pages_service.CreateInstance(t.Context())
	require.NoError(t, err)
	for _, rootURL := range []string{
		"https://gitea.example.test",
		"https://example.test",
		"https://pages.gitea.example.test",
	} {
		_, err := pages_service.RegisterInstanceRootURL(t.Context(), instance.ID, instance.TokenHash, rootURL)
		require.ErrorIs(t, err, pages_service.ErrDomainConflict, rootURL)
	}

	registerPagesInstance(t, "https://pages.example.org")
	for _, rootURL := range []string{"http://pages.example.org", "https://sub.pages.example.org", "https://example.org"} {
		_, err := pages_service.RegisterInstanceRootURL(t.Context(), instance.ID, instance.TokenHash, rootURL)
		require.ErrorIs(t, err, pages_service.ErrDomainConflict, rootURL)
	}

	_, err = pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	for _, host := range []string{"gitea.example.test", "example.test", "docs.gitea.example.test", "pages.example.org"} {
		_, err := pages_service.AddDomain(t.Context(), 1, host)
		require.ErrorIs(t, err, pages_service.ErrDomainConflict, host)
	}

	_, err = pages_service.SaveSiteSettings(t.Context(), 2, pages_service.SiteSettings{SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	_, err = pages_service.AddDomain(t.Context(), 1, "docs.example.net")
	require.NoError(t, err)
	_, err = pages_service.AddDomain(t.Context(), 2, "preview.docs.example.net")
	require.NoError(t, err)
	for _, host := range []string{"example.net", "docs.example.net", "sub.docs.example.net"} {
		_, err = pages_service.RegisterInstanceRootURL(t.Context(), instance.ID, instance.TokenHash, "https://"+host)
		require.ErrorIs(t, err, pages_service.ErrDomainConflict, host)
	}
	_, err = pages_service.RegisterInstanceRootURL(t.Context(), instance.ID, instance.TokenHash, "https://otherdocs.example.net")
	require.NoError(t, err)
}

func TestPagesDefaultSiteURL(t *testing.T) {
	for _, test := range []struct{ owner, repo, expected string }{
		{"alice", ".pages", "https://alice.pages.example.test/"},
		{"alice", "docs", "https://alice.pages.example.test/docs/"},
		{"team.docs", "docs", "https://x-25q6w3iheo.pages.example.test/docs/"},
		{"team_docs", "docs", "https://x-25q6w51cps.pages.example.test/docs/"},
		{"x-pages", "docs", "https://x-1xpbv8j4.pages.example.test/docs/"},
	} {
		actual, err := pages_service.DefaultSiteURL("https://pages.example.test", test.owner, test.repo)
		require.NoError(t, err)
		require.Equal(t, test.expected, actual)
	}
}

func TestPagesFullPaginationCatchesConcurrentUpdate(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	instance := registerPagesInstance(t, "http://pages.example.test")
	for _, repoID := range []int64{1, 2} {
		_, err := pages_service.SaveSiteSettings(t.Context(), repoID, pages_service.SiteSettings{SourceType: pages_model.PublishSourceArtifact})
		require.NoError(t, err)
	}
	first, err := pages_service.ListSitesForSync(t.Context(), instance, pages_service.SyncOptions{Full: true, Limit: 1})
	require.NoError(t, err)
	require.Equal(t, setting.Pages.MaxTarGzSize, first.ArchiveLimits.MaxTarGzBytes)
	require.Equal(t, setting.Pages.MaxSiteSize, first.ArchiveLimits.MaxSiteBytes)
	require.Equal(t, setting.Pages.MaxFileSize, first.ArchiveLimits.MaxFileBytes)
	require.Equal(t, setting.Pages.MaxEntries, first.ArchiveLimits.MaxEntries)
	require.Equal(t, setting.Pages.RequireGiteaTXTRecord, first.RequireGiteaTXTRecord)
	require.Len(t, first.Sites, 1)
	require.NotNil(t, first.NextCursor)
	require.NotEmpty(t, first.Sites[0].Owner)

	require.EqualValues(t, 1, first.Sites[0].RepoID)
	const secondSite int64 = 2
	_, err = pages_service.SaveSiteSettings(t.Context(), secondSite, pages_service.SiteSettings{SourceType: pages_model.PublishSourceBranch, SourceBranch: "main"})
	require.NoError(t, err)
	second, err := pages_service.ListSitesForSync(t.Context(), instance, pages_service.SyncOptions{
		Full: true, Limit: 1, Until: first.Until,
		AfterTime: first.NextCursor.PagesUpdatedUnixNano, AfterRepo: first.NextCursor.RepoID,
	})
	require.NoError(t, err)
	require.Empty(t, second.Sites)
	updates, err := pages_service.ListSitesForSync(t.Context(), instance, pages_service.SyncOptions{
		Full: false, Since: first.Until, Limit: 100,
	})
	require.NoError(t, err)
	require.Len(t, updates.Sites, 1)
	require.Equal(t, secondSite, updates.Sites[0].RepoID)
	require.Greater(t, updates.Until, first.Until)
}

func TestPagesSyncRejectsMultipleActiveDomains(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	instance := registerPagesInstance(t, "http://pages.example.test")
	_, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	for id, host := range []string{"first.example.test", "second.example.test"} {
		require.NoError(t, pages_model.InsertDomain(t.Context(), &pages_model.Domain{
			RepoID: 1, Host: host, TXTToken: host, State: pages_model.DomainStateActive,
			TXTResult: pages_model.TXTResultValid, CreatedUnixNano: int64(id + 1),
		}))
	}
	_, err = pages_service.ListSitesForSync(t.Context(), instance, pages_service.SyncOptions{Full: true, Limit: 100})
	require.ErrorContains(t, err, "multiple active domains")
}

func TestPagesSyncFiltersSettledDeletionsOnlyFromFullListing(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	instance := registerPagesInstance(t, "http://pages.example.test")
	_, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	base := time.Now().UnixNano()
	require.NoError(t, pages_model.InsertSite(t.Context(), &pages_model.Site{RepoID: 9998, Deleted: true, PagesUpdatedUnixNano: base + 1}))
	require.NoError(t, pages_model.InsertSite(t.Context(), &pages_model.Site{RepoID: 9999, Deleted: true, PagesUpdatedUnixNano: base + 2}))
	require.NoError(t, pages_model.InsertDomain(t.Context(), &pages_model.Domain{
		RepoID: 9998, Host: "old.example.test", TXTToken: "unused", State: pages_model.DomainStateReleasing, TXTResult: pages_model.TXTResultInvalid, CreatedUnixNano: base,
	}))
	full, err := pages_service.ListSitesForSync(t.Context(), instance, pages_service.SyncOptions{Full: true, Limit: 10})
	require.NoError(t, err)
	require.Len(t, full.Sites, 2)
	require.Equal(t, int64(1), full.Sites[0].RepoID)
	require.Equal(t, int64(9998), full.Sites[1].RepoID)
	require.True(t, full.Sites[1].Deleted)
	require.Empty(t, full.Sites[1].Owner)

	updates, err := pages_service.ListSitesForSync(t.Context(), instance, pages_service.SyncOptions{Since: base, Limit: 10})
	require.NoError(t, err)
	require.Len(t, updates.Sites, 2)
	require.Equal(t, int64(9998), updates.Sites[0].RepoID)
	require.Equal(t, int64(9999), updates.Sites[1].RepoID, "an existing instance must receive a default-route deletion")
}

func TestPagesLateResultCannotReplaceCurrentResult(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	instance := registerPagesInstance(t, "http://pages.example.test")
	_, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	site, has, err := pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, has)
	result := pages_service.ResultRequest{
		RepoID: 1, AppliedPagesUpdatedUnixNano: site.PagesUpdatedUnixNano,
		AppliedRootUpdatedUnixNano: instance.RootUpdatedUnixNano,
		ConfigApplied:              true, DefaultPublished: false,
	}
	require.NoError(t, pages_service.AcceptInstanceResult(t.Context(), instance.ID, instance.TokenHash, result))
	_, err = pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{SourceType: pages_model.PublishSourceBranch, SourceBranch: "main"})
	require.NoError(t, err)
	result.DefaultPublished = true
	require.ErrorIs(t, pages_service.AcceptInstanceResult(t.Context(), instance.ID, instance.TokenHash, result), pages_service.ErrStateChanged)
	stored, has, err := pages_model.GetInstanceResult(t.Context(), instance.ID, 1)
	require.NoError(t, err)
	require.True(t, has)
	require.False(t, stored.DefaultPublished)
	require.Equal(t, site.PagesUpdatedUnixNano, stored.AppliedPagesUpdatedUnixNano)
}

func TestPagesResultRejectsPublishedDifferentContent(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	instance := registerPagesInstance(t, "http://pages.example.test")
	site, _ := createPagesSiteWithVersion(t)

	err := pages_service.AcceptInstanceResult(t.Context(), instance.ID, instance.TokenHash, pages_service.ResultRequest{
		RepoID: 1, AppliedPagesUpdatedUnixNano: site.PagesUpdatedUnixNano,
		AppliedRootUpdatedUnixNano: instance.RootUpdatedUnixNano,
		ConfigApplied:              true, ActualTarGzSHA256: strings.Repeat("b", 64), DefaultPublished: true,
	})
	require.ErrorIs(t, err, pages_service.ErrInvalidResult)
	_, has, err := pages_model.GetInstanceResult(t.Context(), instance.ID, 1)
	require.NoError(t, err)
	require.False(t, has)
}

func TestPagesDomainReleaseWaitsForCurrentInstanceConfiguration(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Pages.RequireGiteaTXTRecord, false)()
	instance := registerPagesInstance(t, "http://pages.example.test")
	second := registerPagesInstance(t, instance.RootURL)
	_, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{Enabled: true, SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	domain, err := pages_service.AddDomain(t.Context(), 1, "site.example.test")
	require.NoError(t, err)
	require.Equal(t, pages_model.DomainStateActive, domain.State)
	site, has, err := pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, has)
	result := pages_service.ResultRequest{
		RepoID: 1, AppliedPagesUpdatedUnixNano: site.PagesUpdatedUnixNano,
		AppliedRootUpdatedUnixNano: instance.RootUpdatedUnixNano, AppliedRequireGiteaTXTRecord: true, ConfigApplied: true,
	}
	require.ErrorIs(t, pages_service.AcceptInstanceResult(t.Context(), instance.ID, instance.TokenHash, result), pages_service.ErrStateChanged)
	require.NoError(t, pages_service.RemoveDomain(t.Context(), 1, domain.ID))
	stillReserved, has, err := pages_model.GetDomainByHost(t.Context(), "site.example.test")
	require.NoError(t, err)
	require.True(t, has)
	require.Equal(t, pages_model.DomainStateReleasing, stillReserved.State)

	site, has, err = pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, has)
	result.AppliedPagesUpdatedUnixNano = site.PagesUpdatedUnixNano
	result.AppliedRequireGiteaTXTRecord = false
	require.NoError(t, pages_service.AcceptInstanceResult(t.Context(), instance.ID, instance.TokenHash, result))
	_, has, err = pages_model.GetDomainByHost(t.Context(), "site.example.test")
	require.NoError(t, err)
	require.True(t, has)
	setting.Pages.RequireGiteaTXTRecord = true
	result.AppliedRequireGiteaTXTRecord = true
	result.AppliedRootUpdatedUnixNano = second.RootUpdatedUnixNano
	require.NoError(t, pages_service.AcceptInstanceResult(t.Context(), second.ID, second.TokenHash, result))
	_, has, err = pages_model.GetDomainByHost(t.Context(), "site.example.test")
	require.NoError(t, err)
	require.False(t, has)
}

func TestPagesTXTDisabledActivatesPendingDomain(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Pages.RequireGiteaTXTRecord, true)()
	_, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{Enabled: true, SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	domain, err := pages_service.AddDomain(t.Context(), 1, "pending.example.test")
	require.NoError(t, err)
	require.Equal(t, pages_model.DomainStatePending, domain.State)

	setting.Pages.RequireGiteaTXTRecord = false
	require.NoError(t, pages_service.VerifyDueDomains(t.Context(), 1))
	domain, has, err := pages_model.GetDomainByID(t.Context(), domain.ID)
	require.NoError(t, err)
	require.True(t, has)
	require.Equal(t, pages_model.DomainStateActive, domain.State)
}

func TestPagesBranchSourcePreparesCurrentContent(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	_, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{
		Enabled: true, SourceType: pages_model.PublishSourceBranch, SourceBranch: "sub-home-md-img-check", SourcePath: "docs",
	})
	require.NoError(t, err)
	require.NoError(t, pages_service.UpdateDueBranchSources(t.Context(), 10))
	site, has, err := pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, has)
	require.Empty(t, site.SourceErrorCode)
	version, has, err := pages_model.GetCurrentVersion(t.Context(), site)
	require.NoError(t, err)
	require.True(t, has)
	object, size, err := pages_service.OpenCurrentContent(t.Context(), 1, version.TarGzSHA256)
	require.NoError(t, err)
	require.Positive(t, size)
	files, err := test.ReadAllTarGzContent(object)
	require.NoError(t, object.Close())
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Contains(t, files["README.md"], "# repo1")
	instance := registerPagesInstance(t, "http://pages.example.test")
	syncResult, err := pages_service.ListSitesForSync(t.Context(), instance, pages_service.SyncOptions{Full: true, Limit: 100})
	require.NoError(t, err)
	require.Len(t, syncResult.Sites, 1)
	require.Equal(t, site.RepoID, syncResult.Sites[0].RepoID)
	require.Equal(t, version.TarGzSHA256, syncResult.Sites[0].TarGzSHA256)
}

func TestOpenCurrentContentChecksLazyStorageObject(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	site, version := createPagesSiteWithVersion(t)

	object := &statFailureObject{}
	defer test.MockVariableValue(&storage.Pages, storage.ObjectStorage(statFailureStorage{object: object}))()
	_, _, err := pages_service.OpenCurrentContent(t.Context(), site.RepoID, version.TarGzSHA256)
	require.ErrorContains(t, err, "stat failed")
	require.True(t, object.closed)
}

type statFailureStorage struct {
	storage.ObjectStorage
	object *statFailureObject
}

func (s statFailureStorage) Open(string) (storage.Object, error) { return s.object, nil }

type statFailureObject struct {
	storage.Object
	closed bool
}

func (o *statFailureObject) Close() error             { o.closed = true; return nil }
func (*statFailureObject) Stat() (os.FileInfo, error) { return nil, errors.New("stat failed") }
