// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"testing"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

func TestGetCommitFileStatusMerges(t *testing.T) {
	bareRepo6 := mockRepository("repo6_merge")

	commitFileStatus, err := GetCommitFileStatus(t.Context(), bareRepo6, "022f4ce6214973e018f02bf363bf8a2e3691f699")
	assert.NoError(t, err)

	expected := CommitFileStatus{
		[]string{
			"add_file.txt",
		},
		[]string{
			"to_remove.txt",
		},
		[]string{
			"to_modify.txt",
		},
	}

	assert.Equal(t, expected.Added, commitFileStatus.Added)
	assert.Equal(t, expected.Removed, commitFileStatus.Removed)
	assert.Equal(t, expected.Modified, commitFileStatus.Modified)

	defer test.MockVariableValue(&maxCommitFileStatusSize, len(expected.Added[0])+16)()
	commitFileStatus, err = GetCommitFileStatus(t.Context(), bareRepo6, "022f4ce6214973e018f02bf363bf8a2e3691f699")
	assert.ErrorIs(t, err, ErrTooManyChangedFiles)
	assert.Equal(t, &CommitFileStatus{Added: expected.Added, Removed: []string{}, Modified: []string{}}, commitFileStatus) // the partial list is still returned
}

func TestGetCommitFileStatusMergesSha256(t *testing.T) {
	bareRepo6Sha256 := mockRepository("repo6_merge_sha256")

	for _, tc := range []struct {
		commitID string
		expected CommitFileStatus
	}{
		{
			"d2e5609f630dd8db500f5298d05d16def282412e3e66ed68cc7d0833b29129a1",
			CommitFileStatus{[]string{"add_file.txt"}, []string{}, []string{"to_modify.txt"}},
		},
		{
			"da1ded40dc8e5b7c564171f4bf2fc8370487decfb1cb6a99ef28f3ed73d09172",
			CommitFileStatus{[]string{}, []string{"to_remove.txt"}, []string{}},
		},
	} {
		commitFileStatus, err := GetCommitFileStatus(t.Context(), bareRepo6Sha256, tc.commitID)
		assert.NoError(t, err)
		assert.Equal(t, tc.expected.Added, commitFileStatus.Added)
		assert.Equal(t, tc.expected.Removed, commitFileStatus.Removed)
		assert.Equal(t, tc.expected.Modified, commitFileStatus.Modified)
	}
}
