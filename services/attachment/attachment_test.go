// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package attachment

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/base"
	"gitea.dev/modules/storage"

	_ "gitea.dev/models/actions"

	"github.com/stretchr/testify/assert"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestUploadAttachment(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})

	content := "attachment content"
	attach, err := NewAttachment(t.Context(), &repo_model.Attachment{
		RepoID:     1,
		UploaderID: user.ID,
		Name:       "attachment.txt",
	}, strings.NewReader(content), -1)
	assert.NoError(t, err)

	attachment, err := repo_model.GetAttachmentByUUID(t.Context(), attach.UUID)
	assert.NoError(t, err)
	assert.Equal(t, user.ID, attachment.UploaderID)
	assert.Equal(t, int64(0), attachment.DownloadCount)
	assert.Equal(t, base.EncodeSha256(content), attachment.HashSHA256)

	t.Run("DatabaseWritableWhileFileIsRead", func(t *testing.T) {
		// another request writes to the database while this upload is still being received,
		// it gets "database is locked" on SQLite if the file is read inside a transaction
		file := readerFunc(func([]byte) (int, error) {
			if err := attachment.IncreaseDownloadCount(t.Context()); err != nil {
				return 0, err
			}
			return 0, io.EOF
		})
		_, err := NewAttachment(t.Context(), &repo_model.Attachment{RepoID: 1, Name: "attachment.txt"}, file, -1)
		assert.NoError(t, err)
	})

	t.Run("FileRemovedWhenInsertFails", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel() // storing the file needs no context, so only the insert fails

		attach := &repo_model.Attachment{RepoID: 1, Name: "attachment.txt"}
		_, err := NewAttachment(ctx, attach, strings.NewReader(content), -1)
		assert.ErrorIs(t, err, context.Canceled)
		_, err = storage.Attachments.Stat(attach.RelativePath())
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
}
