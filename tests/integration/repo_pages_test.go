// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	pages_model "gitea.dev/models/pages"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"
	pages_service "gitea.dev/services/pages"
	"gitea.dev/tests"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/require"
)

func TestPagesDeploymentDetails(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	version := &pages_model.Version{
		RepoID: 1, TarGzSHA256: strings.Repeat("a", 64), OriginType: pages_model.VersionOriginUpload,
	}
	require.NoError(t, pages_model.InsertVersion(t.Context(), version))
	site := &pages_model.Site{
		RepoID: 1, Enabled: true, SourceType: pages_model.PublishSourceArtifact,
		CurrentVersionID: version.ID, PagesUpdatedUnixNano: 1,
	}
	require.NoError(t, pages_model.InsertSite(t.Context(), site))
	session := loginUser(t, "user2")
	deploymentDetails := func() *goquery.Selection {
		t.Helper()
		resp := session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/settings/pages/versions"), http.StatusOK)
		return NewHTMLParser(t, resp.Body).Find("#pages-current-deployment-modal")
	}
	require.Contains(t, deploymentDetails().Text(), "Waiting for a Pages instance")

	require.NoError(t, pages_model.InsertDomain(t.Context(), &pages_model.Domain{
		RepoID: 1, Host: "docs.example.test", TXTToken: "token", State: pages_model.DomainStateActive,
		TXTResult: pages_model.TXTResultValid, CreatedUnixNano: 1,
	}))
	instances := make([]*pages_model.Instance, 0, 3)
	for _, target := range []struct {
		rootURL             string
		defaultOK, customOK bool
		errorCode           pages_model.InstanceErrorCode
	}{
		{"https://pages.example.test", true, false, pages_model.InstanceErrorACMEFailed},
		{"https://pages.example.test", false, false, pages_model.InstanceErrorContentInstallFailed},
		{"https://pages-backup.example.test", true, true, ""},
	} {
		instance, _, err := pages_service.CreateInstance(t.Context())
		require.NoError(t, err)
		instance, err = pages_service.RegisterInstanceRootURL(t.Context(), instance.ID, instance.TokenHash, target.rootURL)
		require.NoError(t, err)
		require.NoError(t, pages_service.AcceptInstanceResult(t.Context(), instance.ID, instance.TokenHash, pages_service.ResultRequest{
			RepoID: 1, AppliedPagesUpdatedUnixNano: site.PagesUpdatedUnixNano,
			AppliedRootUpdatedUnixNano: instance.RootUpdatedUnixNano, AppliedRequireGiteaTXTRecord: setting.Pages.RequireGiteaTXTRecord,
			ConfigApplied: true, ActualTarGzSHA256: version.TarGzSHA256,
			DefaultPublished: target.defaultOK, CustomPublished: target.customOK, ErrorCode: target.errorCode,
		}))
		instances = append(instances, instance)
	}
	groups := deploymentDetails().Find("section")
	require.Equal(t, 3, groups.Length())
	for i, address := range []string{
		"https://user2.pages.example.test/repo1/",
		"https://user2.pages-backup.example.test/repo1/",
		"https://docs.example.test/",
	} {
		require.Equal(t, address, groups.Eq(i).Find("a").AttrOr("href", ""))
	}
	shared := groups.Eq(0)
	require.Contains(t, shared.Find("header").Text(), "Failed")
	require.Contains(t, shared.Find("header").Text(), "1/2 published")
	rows := shared.Find("li")
	require.Equal(t, 2, rows.Length())
	require.Contains(t, rows.First().Text(), fmt.Sprintf("Instance #%d", instances[0].ID))
	require.Contains(t, rows.First().Text(), "Published")
	require.Contains(t, rows.Last().Text(), fmt.Sprintf("Instance #%d", instances[1].ID))
	require.Contains(t, rows.Last().Text(), "This instance could not install the website files.")
	require.NotContains(t, shared.Text(), "This instance could not issue or renew its certificate.")
	require.Contains(t, groups.Eq(1).Find("header").Text(), "1/1 published")
	custom := groups.Eq(2)
	require.Contains(t, custom.Find("header").Text(), "1/3 published")
	require.Contains(t, custom.Find("li").First().Text(), "This instance could not issue or renew its certificate.")

	_, err := pages_service.RegisterInstanceRootURL(t.Context(), instances[1].ID, instances[1].TokenHash, "https://pages-new.example.test")
	require.NoError(t, err)
	groups = deploymentDetails().Find("section")
	require.Equal(t, 4, groups.Length())
	require.Contains(t, groups.First().Find("header").Text(), "1/1 published")
	require.Equal(t, "https://user2.pages-new.example.test/repo1/", groups.Eq(1).Find("a").AttrOr("href", ""))
	require.Contains(t, groups.Eq(1).Find("header").Text(), "Publishing")
	require.NotContains(t, groups.Eq(1).Text(), "This instance could not install the website files.")

	_, err = pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	groups = deploymentDetails().Find("section")
	require.Equal(t, 4, groups.Length())
	for i := range groups.Length() {
		require.Contains(t, groups.Eq(i).Find("header").Text(), "Not published")
	}
}

func TestPagesDomainVerification(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&setting.Pages.RequireGiteaTXTRecord, true)()
	_, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	domain, err := pages_service.AddDomain(t.Context(), 1, "docs.example.test")
	require.NoError(t, err)
	session := loginUser(t, "user2")
	settings := func() *goquery.Selection {
		t.Helper()
		resp := session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/settings/pages"), http.StatusOK)
		return NewHTMLParser(t, resp.Body).Find(".repo-setting-content")
	}
	page := settings()
	require.Contains(t, page.Text(), "The first TXT check is pending.")
	require.Equal(t, []string{domain.TXTName(), domain.TXTToken}, page.Find("[data-clipboard-text]").Map(func(_ int, button *goquery.Selection) string {
		return button.AttrOr("data-clipboard-text", "")
	}))
	domain.State, domain.TXTResult = pages_model.DomainStateActive, pages_model.TXTResultInvalid
	domain.TXTLastCheckUnix = 1_700_000_000
	domain.TXTLastSuccessUnixNano = timeutil.TimeStampNano(time.Unix(1_699_999_900, 0).UnixNano())
	require.NoError(t, pages_model.UpdateDomain(t.Context(), domain))
	page = settings()
	require.Contains(t, page.Text(), "The TXT record is missing or invalid.")
	times := page.Find(".warning.message relative-time")
	require.Equal(t, 2, times.Length())
	for i, unix := range []int64{1_700_000_000, 1_699_999_900} {
		stamp, err := time.Parse(time.RFC3339, times.Eq(i).AttrOr("datetime", ""))
		require.NoError(t, err)
		require.Equal(t, unix, stamp.Unix())
	}
}
