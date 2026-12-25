// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"testing"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeTestComments(startID, count int64) issues_model.CommentList {
	comments := make(issues_model.CommentList, 0, count)
	for i := range count {
		comments = append(comments, &issues_model.Comment{ID: startID + i})
	}
	return comments
}

func TestBuildInitialTimelineSegments(t *testing.T) {
	// Disabled when pagingNum <= 0
	comments := makeTestComments(1, 50)
	segs := buildInitialTimelineSegments(comments, 0)
	require.Len(t, segs, 1)
	assert.Len(t, segs[0].Comments, 50)
	assert.Nil(t, segs[0].CollapsedRange)

	// No collapsing when within pagingNum
	segs = buildInitialTimelineSegments(makeTestComments(1, 30), 30)
	require.Len(t, segs, 1)
	assert.Len(t, segs[0].Comments, 30)
	assert.Nil(t, segs[0].CollapsedRange)

	// Collapses middle items when exceeding pagingNum
	segs = buildInitialTimelineSegments(comments, 30)
	require.Len(t, segs, 2)
	assert.Len(t, segs[0].Comments, 5)
	assert.Equal(t, int64(1), segs[0].Comments[0].ID)
	assert.Equal(t, int64(5), segs[0].Comments[4].ID)
	require.NotNil(t, segs[0].CollapsedRange)
	assert.Equal(t, &timelineCollapsedRange{
		AfterID:     5,
		BeforeID:    26,
		HiddenCount: 20,
	}, segs[0].CollapsedRange)
	assert.Len(t, segs[1].Comments, 25)
	assert.Equal(t, int64(26), segs[1].Comments[0].ID)
	assert.Equal(t, int64(50), segs[1].Comments[24].ID)
	assert.Nil(t, segs[1].CollapsedRange)

	// Small pagingNum scales headCount proportionally
	segs = buildInitialTimelineSegments(makeTestComments(1, 10), 6)
	require.Len(t, segs, 2)
	assert.Len(t, segs[0].Comments, 2)
	assert.Equal(t, &timelineCollapsedRange{
		AfterID:     2,
		BeforeID:    7,
		HiddenCount: 4,
	}, segs[0].CollapsedRange)
	assert.Len(t, segs[1].Comments, 4)
}

func TestBuildBatchTimelineSegments(t *testing.T) {
	ctx, _ := contexttest.MockContext(t, "/")
	issue := &issues_model.Issue{ID: 1}
	gap := makeTestComments(10, 30) // IDs 10..39

	// Empty gap
	assert.Nil(t, buildBatchTimelineSegments(ctx, issue, nil, 5, 50, 10, ""))

	// Load all (limit == 0)
	segs := buildBatchTimelineSegments(ctx, issue, gap, 5, 50, 0, "")
	require.Len(t, segs, 1)
	assert.Len(t, segs[0].Comments, 30)
	assert.Nil(t, segs[0].CollapsedRange)

	// Sequential batch
	segs = buildBatchTimelineSegments(ctx, issue, gap, 5, 50, 10, "")
	require.Len(t, segs, 1)
	assert.Len(t, segs[0].Comments, 10)
	assert.Equal(t, int64(10), segs[0].Comments[0].ID)
	assert.Equal(t, int64(19), segs[0].Comments[9].ID)
	assert.Equal(t, &timelineCollapsedRange{
		AfterID:     19,
		BeforeID:    50,
		HiddenCount: 20,
	}, segs[0].CollapsedRange)

	// Around target in middle of gap
	segs = buildBatchTimelineSegments(ctx, issue, gap, 5, 50, 10, "issuecomment-25")
	require.Len(t, segs, 2)
	assert.Empty(t, segs[0].Comments)
	assert.Equal(t, &timelineCollapsedRange{
		AfterID:     5,
		BeforeID:    20,
		HiddenCount: 10,
	}, segs[0].CollapsedRange)
	assert.Len(t, segs[1].Comments, 10)
	assert.Equal(t, int64(20), segs[1].Comments[0].ID)
	assert.Equal(t, int64(29), segs[1].Comments[9].ID)
	assert.Equal(t, &timelineCollapsedRange{
		AfterID:     29,
		BeforeID:    50,
		HiddenCount: 10,
	}, segs[1].CollapsedRange)

	// Around target near start of gap (no leading collapsed range)
	segs = buildBatchTimelineSegments(ctx, issue, gap, 5, 50, 10, "issuecomment-11")
	require.Len(t, segs, 1)
	assert.Len(t, segs[0].Comments, 10)
	assert.Equal(t, int64(10), segs[0].Comments[0].ID)
	assert.Equal(t, &timelineCollapsedRange{
		AfterID:     19,
		BeforeID:    50,
		HiddenCount: 20,
	}, segs[0].CollapsedRange)

	// Around target near end of gap (no trailing collapsed range)
	segs = buildBatchTimelineSegments(ctx, issue, gap, 5, 50, 10, "issuecomment-38")
	require.Len(t, segs, 2)
	assert.Equal(t, &timelineCollapsedRange{
		AfterID:     5,
		BeforeID:    30,
		HiddenCount: 20,
	}, segs[0].CollapsedRange)
	assert.Len(t, segs[1].Comments, 10)
	assert.Equal(t, int64(30), segs[1].Comments[0].ID)
	assert.Equal(t, int64(39), segs[1].Comments[9].ID)
	assert.Nil(t, segs[1].CollapsedRange)

	// Around pullrequestreview anchor
	gap[15].ReviewID = 999
	segs = buildBatchTimelineSegments(ctx, issue, gap, 5, 50, 10, "pullrequestreview-999")
	require.Len(t, segs, 2)
	assert.Equal(t, int64(20), segs[1].Comments[0].ID)
	assert.Equal(t, int64(29), segs[1].Comments[9].ID)
}
