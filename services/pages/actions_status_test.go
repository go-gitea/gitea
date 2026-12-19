// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages_test

import (
	"strings"
	"testing"

	pages_model "gitea.dev/models/pages"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	pages_service "gitea.dev/services/pages"

	"github.com/stretchr/testify/require"
)

func TestActionsDeploymentStatus(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	site, version := createPagesSiteWithVersion(t)
	checkStatus := func(want pages_service.ActionsDeploymentStatus) {
		t.Helper()
		status, err := pages_service.GetActionsDeploymentStatus(t.Context(), site.RepoID, version.TarGzSHA256)
		require.NoError(t, err)
		require.Equal(t, want, status)
	}
	checkStatus(pages_service.ActionsDeploymentStatusInProgress)
	first := registerPagesInstance(t, "https://pages.example.test")
	checkStatus(pages_service.ActionsDeploymentStatusInProgress)
	report := pages_service.ResultRequest{
		RepoID: site.RepoID, AppliedPagesUpdatedUnixNano: site.PagesUpdatedUnixNano,
		AppliedRootUpdatedUnixNano: first.RootUpdatedUnixNano, ActualTarGzSHA256: version.TarGzSHA256,
		ConfigApplied: true, DefaultPublished: true, ErrorCode: pages_model.InstanceErrorACMEFailed,
	}
	require.NoError(t, pages_service.AcceptInstanceResult(t.Context(), first.ID, first.TokenHash, report))
	checkStatus(pages_service.ActionsDeploymentStatusSuccess)

	second := registerPagesInstance(t, first.RootURL)
	checkStatus(pages_service.ActionsDeploymentStatusInProgress)
	report.AppliedRootUpdatedUnixNano = second.RootUpdatedUnixNano
	report.DefaultPublished = false
	report.ErrorCode = pages_model.InstanceErrorContentDownloadFailed
	require.NoError(t, pages_service.AcceptInstanceResult(t.Context(), second.ID, second.TokenHash, report))
	checkStatus(pages_service.ActionsDeploymentStatusFailure)
	report.DefaultPublished = true
	report.ErrorCode = ""
	require.NoError(t, pages_service.AcceptInstanceResult(t.Context(), second.ID, second.TokenHash, report))
	checkStatus(pages_service.ActionsDeploymentStatusSuccess)

	_, err := pages_service.RegisterInstanceRootURL(t.Context(), second.ID, second.TokenHash, "https://new.example.test")
	require.NoError(t, err)
	checkStatus(pages_service.ActionsDeploymentStatusInProgress)
	require.NoError(t, pages_service.RemoveInstance(t.Context(), second.ID))
	checkStatus(pages_service.ActionsDeploymentStatusSuccess)
	_, err = pages_service.SaveSiteSettings(t.Context(), site.RepoID, pages_service.SiteSettings{
		Enabled: true, SourceType: pages_model.PublishSourceBranch, SourceBranch: "main",
	})
	require.NoError(t, err)
	checkStatus(pages_service.ActionsDeploymentStatusInProgress)
	_, err = pages_service.SaveSiteSettings(t.Context(), site.RepoID, pages_service.SiteSettings{SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	checkStatus(pages_service.ActionsDeploymentStatusCancelled)
}

func TestDeploymentTargetsIsolateAddressFailures(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Pages.RequireGiteaTXTRecord, false)()
	site, version := createPagesSiteWithVersion(t)
	repo, err := repo_model.GetRepositoryByID(t.Context(), site.RepoID)
	require.NoError(t, err)
	require.NoError(t, pages_model.InsertDomain(t.Context(), &pages_model.Domain{
		RepoID: site.RepoID, Host: "docs.example.test", TXTToken: "token",
		State: pages_model.DomainStateActive, TXTResult: pages_model.TXTResultValid, CreatedUnixNano: 1,
	}))
	for _, root := range []string{"https://pages.example.test", "http://backup.example.test"} {
		instance := registerPagesInstance(t, root)
		require.NoError(t, pages_service.AcceptInstanceResult(t.Context(), instance.ID, instance.TokenHash, pages_service.ResultRequest{
			RepoID: site.RepoID, AppliedPagesUpdatedUnixNano: site.PagesUpdatedUnixNano,
			AppliedRootUpdatedUnixNano: instance.RootUpdatedUnixNano, ActualTarGzSHA256: version.TarGzSHA256,
			ConfigApplied: true, DefaultPublished: true, CustomPublished: true,
		}))
	}
	setting.Pages.RequireGiteaTXTRecord = true
	targets, err := pages_service.GetDeploymentTargets(t.Context(), repo, site, version.TarGzSHA256)
	require.NoError(t, err)
	require.Len(t, targets, 4)
	require.Equal(t, "https://docs.example.test/", targets[2].URL)
	require.Equal(t, "http://docs.example.test/", targets[3].URL)
	for _, target := range targets[:2] {
		require.Equal(t, pages_service.DeploymentStatusPublished, target.Status)
	}
	for _, target := range targets[2:] {
		require.Equal(t, pages_service.DeploymentStatusPublishing, target.Status)
	}

	longRoot := "https://" + strings.Repeat(strings.Repeat("a", 55)+".", 4) + "test"
	registerPagesInstance(t, longRoot)
	repo.OwnerName = strings.Repeat("a", 30)
	targets, err = pages_service.GetDeploymentTargets(t.Context(), repo, site, version.TarGzSHA256)
	require.NoError(t, err)
	require.Len(t, targets, 5)
	require.Empty(t, targets[2].URL)
	require.Equal(t, pages_service.DeploymentStatusFailed, targets[2].Status)
	require.Equal(t, "https://docs.example.test/", targets[3].URL)
	require.Len(t, targets[3].Instances, 2)
}
