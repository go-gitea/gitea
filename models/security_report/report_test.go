// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package security_report_test

import (
	"slices"
	"testing"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	security_report_model "gitea.dev/models/security_report"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStateTransitions(t *testing.T) {
	assert.True(t, security_report_model.StateNew.CanTransitionTo(security_report_model.StateDuplicate))
	assert.True(t, security_report_model.StateNeedsMoreInfo.CanTransitionTo(security_report_model.StateNew))
	assert.True(t, security_report_model.StateResolved.CanTransitionTo(security_report_model.StateTriaged))
	assert.True(t, security_report_model.StateSpam.CanTransitionTo(security_report_model.StateNew))
	assert.False(t, security_report_model.StateResolved.CanTransitionTo(security_report_model.StateNew), "a fixed report reopens as triaged")
	assert.False(t, security_report_model.StateTriaged.CanTransitionTo(security_report_model.StateNew))
	assert.False(t, security_report_model.StateSpam.CanTransitionTo(security_report_model.StateResolved), "closed reports must be reopened first")
	assert.True(t, security_report_model.StateNeedsMoreInfo.CanSelfClose())
	assert.False(t, security_report_model.StateTriaged.CanSelfClose())
}

func TestVisibility(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	user := func(id int64) *user_model.User { return unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: id}) }
	reporter, guest, reader, triager := user(4), user(5), user(8), user(2)

	own := &security_report_model.Report{RepoID: 1, ReporterID: reporter.ID, Title: "own"}
	invited := &security_report_model.Report{RepoID: 1, ReporterID: 10, Title: "invited"}
	disclosed := &security_report_model.Report{RepoID: 1, ReporterID: 10, Title: "disclosed"}
	for _, report := range []*security_report_model.Report{own, invited, disclosed} {
		require.NoError(t, security_report_model.CreateReport(ctx, report))
	}
	assert.EqualValues(t, 3, disclosed.Index)
	_, err := security_report_model.AddGuest(ctx, &security_report_model.Guest{ReportID: invited.ID, UserID: guest.ID, DoerID: triager.ID})
	require.NoError(t, err)
	_, err = db.GetEngine(ctx).ID(disclosed.ID).Cols("disclosed_unix").Update(&security_report_model.Report{DisclosedUnix: 1})
	require.NoError(t, err)

	all := []int64{own.ID, invited.ID, disclosed.ID}
	for _, tc := range []struct {
		name      string
		viewer    security_report_model.Viewer
		visible   []int64
		commentOn []int64
	}{
		{"Reporter", security_report_model.Viewer{Doer: reporter, CanRead: true}, []int64{own.ID, disclosed.ID}, []int64{own.ID}},
		{"Guest", security_report_model.Viewer{Doer: guest, CanRead: true}, []int64{invited.ID, disclosed.ID}, []int64{invited.ID}},
		{"Reader", security_report_model.Viewer{Doer: reader, CanRead: true}, []int64{disclosed.ID}, nil},
		{"Anonymous", security_report_model.Viewer{CanRead: true}, []int64{disclosed.ID}, nil},
		{"Triager", security_report_model.Viewer{Doer: triager, CanRead: true, IsTriager: true}, all, all},
		{"NoUnitAccess", security_report_model.Viewer{Doer: reporter}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reports, err := db.Find[security_report_model.Report](ctx, security_report_model.FindReportsOptions{RepoID: 1, Viewer: tc.viewer})
			require.NoError(t, err)
			var listed []int64
			for _, report := range reports {
				listed = append(listed, report.ID)
			}
			assert.ElementsMatch(t, tc.visible, listed)

			for _, id := range all {
				report := unittest.AssertExistsAndLoadBean(t, &security_report_model.Report{ID: id})
				perms, err := tc.viewer.Permissions(ctx, report)
				require.NoError(t, err)
				assert.Equal(t, slices.Contains(tc.visible, id), perms.CanView, "report %d", id)
				assert.Equal(t, slices.Contains(tc.commentOn, id), perms.CanComment, "report %d", id)
			}
		})
	}
}

func TestLoadActivityRefs(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	activities := []*security_report_model.Activity{
		{Type: security_report_model.ActivityLabelAdded, RefID: 1},
		{Type: security_report_model.ActivityLabelAdded, RefID: 3}, // label of another owner, as after a transfer
		{Type: security_report_model.ActivityLabelRemoved, RefID: 999},
		{Type: security_report_model.ActivityGuestAdded, RefID: 5},
	}
	activities, refs, err := security_report_model.LoadActivityRefs(t.Context(), repo, activities)
	require.NoError(t, err)
	require.Len(t, activities, 2)
	assert.Equal(t, "label1", refs.Labels[activities[0].RefID].Name)
	assert.Equal(t, "user5", refs.Guests[activities[1].RefID].Name)
}
