// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepository_GetTagInfos(t *testing.T) {
	bareRepo1Path := filepath.Join(testReposDir, "repo1_bare")
	bareRepo1, err := OpenRepositoryLocal(t.Context(), bareRepo1Path)
	if err != nil {
		assert.NoError(t, err)
		return
	}
	defer bareRepo1.Close()

	tags, total, err := bareRepo1.GetTagInfos(t.Context(), 0, 0)
	if err != nil {
		assert.NoError(t, err)
		return
	}
	assert.Len(t, tags, 2)
	assert.Len(t, tags, total)
	assert.Equal(t, "signed-tag", tags[0].Name)
	assert.Equal(t, "36f97d9a96457e2bab511db30fe2db03893ebc64", tags[0].ID.String())
	assert.Equal(t, "tag", tags[0].Type)
	assert.Equal(t, "test", tags[1].Name)
	assert.Equal(t, "3ad28a9149a2864384548f3d17ed7f38014c9e8a", tags[1].ID.String())
	assert.Equal(t, "tag", tags[1].Type)
	assert.False(t, tags[0].CommitDate.IsZero(), "for-each-ref resolves the tagged commit's date")
	assert.Empty(t, tags[0].MessageRaw, "messages are only read for a page of tags")

	clonedPath, err := cloneRepo(t, bareRepo1Path)
	require.NoError(t, err)
	clonedRepo, err := OpenRepositoryLocal(t.Context(), clonedPath)
	require.NoError(t, err)
	defer clonedRepo.Close()
	tooLong := strings.Repeat("x", maxTagInfoObjectSize)
	require.NoError(t, clonedRepo.CreateAnnotatedTag(t.Context(), "long-message", tooLong, "HEAD"))
	require.NoError(t, clonedRepo.CreateAnnotatedTag(t.Context(), "long-signature", "message\n-----BEGIN PGP SIGNATURE-----\n"+tooLong+"\n-----END PGP SIGNATURE-----\n", "HEAD"))
	require.NoError(t, clonedRepo.CreateTag(t.Context(), "lightweight", "HEAD"))

	tags, total, err = clonedRepo.GetTagInfos(t.Context(), 1, 4)
	require.NoError(t, err)
	assert.Equal(t, 5, total)
	require.Len(t, tags, 4)
	messages := map[string]string{}
	for _, tag := range tags {
		messages[tag.Name] = tag.MessageRaw
	}
	assert.Equal(t, "signed-tag-message", messages["signed-tag"])
	assert.Equal(t, "signed-commit\n", messages["lightweight"], "a lightweight tag has the message of its commit")
	assert.Equal(t, "message", messages["long-signature"], "the signature is removed even if its end was not read")
	assert.True(t, strings.HasPrefix(messages["long-message"], "xxx"))
	assert.Less(t, len(messages["long-message"]), maxTagInfoObjectSize)
}

func TestRepository_GetTag(t *testing.T) {
	bareRepo1Path := filepath.Join(testReposDir, "repo1_bare")

	clonedPath, err := cloneRepo(t, bareRepo1Path)
	if err != nil {
		assert.NoError(t, err)
		return
	}

	bareRepo1, err := OpenRepositoryLocal(t.Context(), clonedPath)
	if err != nil {
		assert.NoError(t, err)
		return
	}
	defer bareRepo1.Close()

	// LIGHTWEIGHT TAGS
	lTagCommitID := "6fbd69e9823458e6c4a2fc5c0f6bc022b2f2acd1"
	lTagName := "lightweightTag"

	// Create the lightweight tag
	err = bareRepo1.CreateTag(t.Context(), lTagName, lTagCommitID)
	if err != nil {
		assert.NoError(t, err, "Unable to create the lightweight tag: %s for ID: %s. Error: %v", lTagName, lTagCommitID, err)
		return
	}

	// and try to get the Tag for lightweight tag
	lTag, err := bareRepo1.GetTag(t.Context(), lTagName)
	require.NoError(t, err)
	require.NotNil(t, lTag, "nil lTag: %s", lTagName)

	assert.Equal(t, lTagName, lTag.Name)
	assert.Equal(t, lTagCommitID, lTag.ID.String())
	assert.Equal(t, lTagCommitID, lTag.Object.String())
	assert.Equal(t, "commit", lTag.Type)

	// ANNOTATED TAGS
	aTagCommitID := "8006ff9adbf0cb94da7dad9e537e53817f9fa5c0"
	aTagName := "annotatedTag"
	aTagMessage := "my annotated message \n - test two line"

	// Create the annotated tag
	err = bareRepo1.CreateAnnotatedTag(t.Context(), aTagName, aTagMessage, aTagCommitID)
	if err != nil {
		assert.NoError(t, err, "Unable to create the annotated tag: %s for ID: %s. Error: %v", aTagName, aTagCommitID, err)
		return
	}

	// Now try to get the tag for the annotated Tag
	aTagID, err := bareRepo1.GetTagID(t.Context(), aTagName)
	if err != nil {
		assert.NoError(t, err)
		return
	}

	aTag, err := bareRepo1.GetTag(t.Context(), aTagName)
	require.NoError(t, err)
	require.NotNil(t, aTag, "nil aTag: %s", aTagName)

	assert.Equal(t, aTagName, aTag.Name)
	assert.Equal(t, aTagID, aTag.ID.String())
	assert.NotEqual(t, aTagID, aTag.Object.String())
	assert.Equal(t, aTagCommitID, aTag.Object.String())
	assert.Equal(t, "tag", aTag.Type)

	// RELEASE TAGS

	rTagCommitID := "8006ff9adbf0cb94da7dad9e537e53817f9fa5c0"
	rTagName := "release/" + lTagName

	err = bareRepo1.CreateTag(t.Context(), rTagName, rTagCommitID)
	if err != nil {
		assert.NoError(t, err, "Unable to create the  tag: %s for ID: %s. Error: %v", rTagName, rTagCommitID, err)
		return
	}

	rTagID, err := bareRepo1.GetTagID(t.Context(), rTagName)
	if err != nil {
		assert.NoError(t, err)
		return
	}
	assert.Equal(t, rTagCommitID, rTagID)

	oTagID, err := bareRepo1.GetTagID(t.Context(), lTagName)
	if err != nil {
		assert.NoError(t, err)
		return
	}
	assert.Equal(t, lTagCommitID, oTagID)
}

func TestRepository_GetAnnotatedTag(t *testing.T) {
	bareRepo1Path := filepath.Join(testReposDir, "repo1_bare")

	clonedPath, err := cloneRepo(t, bareRepo1Path)
	if err != nil {
		assert.NoError(t, err)
		return
	}

	bareRepo1, err := OpenRepositoryLocal(t.Context(), clonedPath)
	if err != nil {
		assert.NoError(t, err)
		return
	}
	defer bareRepo1.Close()

	lTagCommitID := "6fbd69e9823458e6c4a2fc5c0f6bc022b2f2acd1"
	lTagName := "lightweightTag"
	bareRepo1.CreateTag(t.Context(), lTagName, lTagCommitID)

	aTagCommitID := "8006ff9adbf0cb94da7dad9e537e53817f9fa5c0"
	aTagName := "annotatedTag"
	aTagMessage := "my annotated message"
	bareRepo1.CreateAnnotatedTag(t.Context(), aTagName, aTagMessage, aTagCommitID)
	aTagID, _ := bareRepo1.GetTagID(t.Context(), aTagName)

	// Try an annotated tag
	tag, err := bareRepo1.GetAnnotatedTag(t.Context(), aTagID)
	if err != nil {
		assert.NoError(t, err)
		return
	}
	assert.NotNil(t, tag)
	assert.Equal(t, aTagName, tag.Name)
	assert.Equal(t, aTagID, tag.ID.String())
	assert.Equal(t, "tag", tag.Type)

	// Annotated tag's Commit ID should fail
	tag2, err := bareRepo1.GetAnnotatedTag(t.Context(), aTagCommitID)
	assert.Error(t, err)
	assert.True(t, IsErrNotExist(err))
	assert.Nil(t, tag2)

	// Annotated tag's name should fail
	tag3, err := bareRepo1.GetAnnotatedTag(t.Context(), aTagName)
	assert.Errorf(t, err, "Length must be 40: %d", len(aTagName))
	assert.Nil(t, tag3)

	// Lightweight Tag should fail
	tag4, err := bareRepo1.GetAnnotatedTag(t.Context(), lTagCommitID)
	assert.Error(t, err)
	assert.True(t, IsErrNotExist(err))
	assert.Nil(t, tag4)
}

func TestRepository_parseTagRef(t *testing.T) {
	tests := []struct {
		name string

		givenRef map[string]string

		want        *Tag
		wantErr     bool
		expectedErr error
	}{
		{
			name: "lightweight tag",

			givenRef: map[string]string{
				"objecttype":       "commit",
				"refname:lstrip=2": "v1.9.1",
				// object will be empty for lightweight tags
				"object":              "",
				"objectname":          "ab23e4b7f4cd0caafe0174c0e7ef6d651ba72889",
				"creator":             "Foo Bar <foo@bar.com> 1565789218 +0300",
				"committerdate:unix":  "1565789218",
				"*committerdate:unix": "",
			},

			want: &Tag{
				Name:       "v1.9.1",
				ID:         MustIDFromString("ab23e4b7f4cd0caafe0174c0e7ef6d651ba72889"),
				Object:     MustIDFromString("ab23e4b7f4cd0caafe0174c0e7ef6d651ba72889"),
				Type:       "commit",
				Tagger:     parseSignatureFromCommitLine("Foo Bar <foo@bar.com> 1565789218 +0300"),
				CommitDate: time.Unix(1565789218, 0),
			},
		},

		{
			name: "annotated tag",

			givenRef: map[string]string{
				"objecttype":       "tag",
				"refname:lstrip=2": "v0.0.1",
				// object will refer to commit hash for annotated tag
				"object":     "3325fd8a973321fd59455492976c042dde3fd1ca",
				"objectname": "8c68a1f06fc59c655b7e3905b159d761e91c53c9",
				"creator":    "Foo Bar <foo@bar.com> 1565789218 +0300",
				// an annotated tag can be made long after the commit, so its own date is not the commit date
				"committerdate:unix":  "",
				"*committerdate:unix": "1565700000",
			},

			want: &Tag{
				Name:       "v0.0.1",
				ID:         MustIDFromString("8c68a1f06fc59c655b7e3905b159d761e91c53c9"),
				Object:     MustIDFromString("3325fd8a973321fd59455492976c042dde3fd1ca"),
				Type:       "tag",
				Tagger:     parseSignatureFromCommitLine("Foo Bar <foo@bar.com> 1565789218 +0300"),
				CommitDate: time.Unix(1565700000, 0),
			},
		},
	}

	for _, test := range tests {
		tc := test // don't close over loop variable
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseTagRef(tc.givenRef)

			if tc.wantErr {
				require.Error(t, err)
				require.ErrorIs(t, err, tc.expectedErr)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			}
		})
	}
}
