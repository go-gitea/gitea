// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	pages_model "gitea.dev/models/pages"
	pages_service "gitea.dev/services/pages"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminPagesInstances(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	session := loginUser(t, "user1")
	const adminPagesURL = "/-/admin/pages"

	resp := session.MakeRequest(t, NewRequest(t, "GET", adminPagesURL), http.StatusOK)
	doc := NewHTMLParser(t, resp.Body)
	assert.Contains(t, doc.Find("h4.ui.header").Text(), "Pages instances (Total: 0)")
	assert.Equal(t, "No Pages instances have been created.", strings.TrimSpace(doc.Find("table tbody").Text()))
	createButton := doc.Find(`input[name="action"][value="create"]`).Closest("form").Find(`button[type="submit"]`)
	assert.Equal(t, "Create Pages instance?", createButton.AttrOr("data-modal-confirm-header", ""))
	assert.Equal(t, "A new instance credential will be generated and shown once.", createButton.AttrOr("data-modal-confirm-content", ""))

	session.MakeRequest(t, NewRequestWithValues(t, "POST", adminPagesURL, map[string]string{"action": "create"}), http.StatusSeeOther)
	resp = session.MakeRequest(t, NewRequest(t, "GET", adminPagesURL), http.StatusOK)
	doc = NewHTMLParser(t, resp.Body)
	credentialInput := doc.Find(`input[aria-label="Instance credential"]`)
	require.Equal(t, 1, credentialInput.Length())
	credential, exists := credentialInput.Attr("value")
	require.True(t, exists)
	assert.Len(t, credential, 43)
	assert.Equal(t, credential, doc.Find(`button[data-clipboard-text]`).AttrOr("data-clipboard-text", ""))
	assert.Contains(t, doc.Find("table tbody").Text(), "Waiting for the Pages service to connect")
	assert.Contains(t, doc.Find("table tbody").Text(), "Never")
	assert.Contains(t, doc.Find("h4.ui.header").Text(), "Pages instances (Total: 1)")
	assert.Equal(t, 1, doc.Find(`table tbody a[data-url*="action=reset"]`).Length())
	assert.Equal(t, 1, doc.Find(`table tbody a[data-url*="action=remove"]`).Length())

	resp = session.MakeRequest(t, NewRequest(t, "GET", adminPagesURL), http.StatusOK)
	doc = NewHTMLParser(t, resp.Body)
	assert.Equal(t, 0, doc.Find(`input[aria-label="Instance credential"]`).Length())
	assert.NotContains(t, resp.Body.String(), credential)

	first, err := pages_service.AuthenticateInstance(t.Context(), "Bearer "+credential)
	require.NoError(t, err)
	_, err = pages_service.RegisterInstanceRootURL(t.Context(), first.ID, first.TokenHash, "http://pages-instance.example.test")
	require.NoError(t, err)
	require.NoError(t, pages_service.RecordInstanceCommunication(t.Context(), first))

	second, _, err := pages_service.CreateInstance(t.Context())
	require.NoError(t, err)
	_, err = pages_service.RegisterInstanceRootURL(t.Context(), second.ID, second.TokenHash, "http://pages-instance.example.test")
	require.NoError(t, err)
	resp = session.MakeRequest(t, NewRequest(t, "GET", adminPagesURL), http.StatusOK)
	doc = NewHTMLParser(t, resp.Body)
	rows := doc.Find("table tbody tr")
	require.Equal(t, 2, rows.Length())
	for i, id := range []int64{first.ID, second.ID} {
		row := rows.Eq(i)
		assert.Equal(t, strconv.FormatInt(id, 10), strings.TrimSpace(row.Find("td").First().Text()))
		assert.Equal(t, "http://pages-instance.example.test", row.Find("a").First().AttrOr("href", ""))
	}
	assert.Equal(t, 1, rows.First().Find("relative-time").Length())
	assert.Contains(t, rows.Last().Text(), "Never")

	session.MakeRequest(t, NewRequestWithValues(t, "POST", adminPagesURL, map[string]string{
		"action":      "reset",
		"instance_id": strconv.FormatInt(first.ID, 10),
	}), http.StatusSeeOther)
	resp = session.MakeRequest(t, NewRequest(t, "GET", adminPagesURL), http.StatusOK)
	doc = NewHTMLParser(t, resp.Body)
	resetCredential := doc.Find(`input[aria-label="Instance credential"]`).AttrOr("value", "")
	assert.NotEmpty(t, resetCredential)
	assert.NotEqual(t, credential, resetCredential)
	reset, err := pages_service.AuthenticateInstance(t.Context(), "Bearer "+resetCredential)
	require.NoError(t, err)
	assert.Equal(t, first.ID, reset.ID)
	assert.Zero(t, reset.LastCommunicationUnix)
	assert.Contains(t, doc.Find("table tbody tr").First().Text(), "Never")

	resp = session.MakeRequest(t, NewRequest(t, "GET", adminPagesURL), http.StatusOK)
	assert.NotContains(t, resp.Body.String(), resetCredential)

	session.MakeRequest(t, NewRequestWithValues(t, "POST", adminPagesURL, map[string]string{
		"action":      "remove",
		"instance_id": strconv.FormatInt(first.ID, 10),
	}), http.StatusSeeOther)
	instances, err := pages_model.ListInstances(t.Context())
	require.NoError(t, err)
	require.Len(t, instances, 1)
	assert.Equal(t, second.ID, instances[0].ID)
}
