// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.dev/models/packages"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	packages_module "gitea.dev/modules/packages"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	packages_service "gitea.dev/services/packages"

	"github.com/stretchr/testify/assert"
)

func TestMigrateStorageSecret(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, tt := range []struct{ storage, option, otherOption string }{
		{"s3", "--s3-secret-access-key", "--azureblob-account-key"},
		{"MinIO", "--s3-secret-access-key", "--azureblob-account-key"},
		{"azureblob", "--azureblob-account-key", "--s3-secret-access-key"},
	} {
		run := func(args ...string) error {
			cmd := newMigrateStorageCommand()
			cmd.Reader = strings.NewReader("")
			return cmd.Run(t.Context(), append([]string{"migrate-storage", "--storage", tt.storage}, args...))
		}
		assert.ErrorIs(t, run(tt.option+"-file", missing), os.ErrNotExist, tt.storage)
		assert.ErrorContains(t, run(tt.option+"-file", "-", tt.otherOption+"-file", missing), "no input on stdin", tt.storage)
		assert.ErrorContains(t, run(tt.option+"-file", "-", tt.option, "key"), "only one of "+tt.option+"-file", tt.storage)
	}
}

func TestMigratePackages(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	creator := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})

	content := "package main\n\nfunc main() {\nfmt.Println(\"hi\")\n}\n"
	buf, err := packages_module.CreateHashedBufferFromReaderWithSize(strings.NewReader(content), 1024)
	assert.NoError(t, err)
	defer buf.Close()

	v, f, err := packages_service.CreatePackageAndAddFile(t.Context(), &packages_service.PackageCreationInfo{
		PackageInfo: packages_service.PackageInfo{
			Owner:       creator,
			PackageType: packages.TypeGeneric,
			Name:        "test",
			Version:     "1.0.0",
		},
		Creator:           creator,
		SemverCompatible:  true,
		VersionProperties: map[string]string{},
	}, &packages_service.PackageFileCreationInfo{
		PackageFileInfo: packages_service.PackageFileInfo{
			Filename: "a.go",
		},
		Creator: creator,
		Data:    buf,
		IsLead:  true,
	})
	assert.NoError(t, err)
	assert.NotNil(t, v)
	assert.NotNil(t, f)

	ctx := t.Context()

	p := t.TempDir()

	dstStorage, err := storage.NewLocalStorage(
		ctx,
		&setting.Storage{
			Path: p,
		})
	assert.NoError(t, err)

	err = migratePackages(ctx, dstStorage)
	assert.NoError(t, err)

	entries, err := os.ReadDir(p)
	assert.NoError(t, err)
	assert.Len(t, entries, 2)
	assert.Equal(t, "01", entries[0].Name())
	assert.Equal(t, "tmp", entries[1].Name())
}
