// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	pages_model "gitea.dev/models/pages"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/require"
)

func TestListDomainsDueForVerificationUsesConfiguredInterval(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Pages.RequireGiteaTXTRecord, true)()
	defer test.MockVariableValue(&setting.Pages.DomainVerificationInterval, 15*time.Minute)()
	now := timeutil.TimeStampNow()
	domains := []*pages_model.Domain{
		{RepoID: 1, Host: "first.example.test", TXTToken: "first", State: pages_model.DomainStatePending, TXTResult: pages_model.TXTResultPending, CreatedUnixNano: time.Now().UnixNano()},
		{RepoID: 2, Host: "due.example.test", TXTToken: "due", State: pages_model.DomainStateActive, TXTResult: pages_model.TXTResultValid, TXTLastCheckUnix: now.AddDuration(-20 * time.Minute), CreatedUnixNano: time.Now().UnixNano()},
		{RepoID: 3, Host: "fresh.example.test", TXTToken: "fresh", State: pages_model.DomainStateActive, TXTResult: pages_model.TXTResultValid, TXTLastCheckUnix: now.AddDuration(-10 * time.Minute), CreatedUnixNano: time.Now().UnixNano()},
	}
	for _, domain := range domains {
		require.NoError(t, pages_model.InsertDomain(t.Context(), domain))
	}

	due, err := listDomainsDueForVerification(t.Context(), 10)
	require.NoError(t, err)
	require.Len(t, due, 2)
	require.Equal(t, domains[0].ID, due[0].ID)
	require.Equal(t, domains[1].ID, due[1].ID)
}

func TestPagesTXTResolverUsesConfiguredAddress(t *testing.T) {
	defer test.MockVariableValue(&setting.Pages.DNSResolver, "127.0.0.1:5353")()
	resolver := pagesTXTResolver()
	require.NotNil(t, resolver.Dial)
	connection, err := resolver.Dial(t.Context(), "udp", "127.0.0.1:53")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, connection.Close()) })
	require.Equal(t, setting.Pages.DNSResolver, connection.RemoteAddr().String())
}

func TestVerifyDomainRecordsTXTChanges(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Pages.RequireGiteaTXTRecord, true)()
	site, err := SaveSiteSettings(t.Context(), 1, SiteSettings{Enabled: true, SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	domain, err := AddDomain(t.Context(), site.RepoID, "check.example.test")
	require.NoError(t, err)

	var lastSuccess timeutil.TimeStampNano
	for _, tc := range []struct {
		name    string
		records []string
		err     error
		result  pages_model.TXTResult
		state   pages_model.DomainState
		changed bool
	}{
		{"absent", nil, fmt.Errorf("lookup: %w", &net.DNSError{IsNotFound: true}), pages_model.TXTResultInvalid, pages_model.DomainStatePending, false},
		{"timeout", nil, &net.DNSError{IsTimeout: true}, pages_model.TXTResultTemporaryError, pages_model.DomainStatePending, false},
		{"verified", []string{"other", domain.TXTToken}, nil, pages_model.TXTResultValid, pages_model.DomainStateActive, true},
		{"still valid", []string{domain.TXTToken}, nil, pages_model.TXTResultValid, pages_model.DomainStateActive, false},
		{"mismatch", []string{"other"}, nil, pages_model.TXTResultInvalid, pages_model.DomainStateActive, true},
		{"still invalid", nil, nil, pages_model.TXTResultInvalid, pages_model.DomainStateActive, false},
		{"recovered", []string{domain.TXTToken}, nil, pages_model.TXTResultValid, pages_model.DomainStateActive, true},
	} {
		t.Log(tc.name)
		previousUpdate := site.PagesUpdatedUnixNano
		require.NoError(t, verifyDomain(t.Context(), domain, func(_ context.Context, host string) ([]string, error) {
			require.Equal(t, "_gitea-pages.check.example.test", host)
			return tc.records, tc.err
		}))
		domain, _, err = pages_model.GetDomainByID(t.Context(), domain.ID)
		require.NoError(t, err)
		require.Equal(t, tc.result, domain.TXTResult)
		require.Equal(t, tc.state, domain.State)
		require.Positive(t, domain.TXTLastCheckUnix)
		if tc.result == pages_model.TXTResultValid {
			require.Greater(t, domain.TXTLastSuccessUnixNano, lastSuccess)
			lastSuccess = domain.TXTLastSuccessUnixNano
		} else {
			require.Equal(t, lastSuccess, domain.TXTLastSuccessUnixNano)
		}
		site, _, err = pages_model.GetSiteByRepoID(t.Context(), site.RepoID)
		require.NoError(t, err)
		require.Equal(t, tc.changed, site.PagesUpdatedUnixNano > previousUpdate)
	}
}
