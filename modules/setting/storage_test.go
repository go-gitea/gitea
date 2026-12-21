// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// loadTestStorages returns "type path" or "type bucket base-path" of all storages, "{root}" in the config is replaced by
// a temporary directory. The local paths are relative to it, APP_DATA_PATH is "{root}/appdata".
func loadTestStorages(t *testing.T, content string) (map[string]string, error) {
	root := t.TempDir()
	defer test.MockVariableValue(&AppDataPath, filepath.Join(root, "appdata"))()
	defer test.MockVariableValue(&StartupProblems)()
	defer test.MockVariableValue(&Attachment)()
	defer test.MockVariableValue(&LFS)()
	defer test.MockVariableValue(&Avatar)()
	defer test.MockVariableValue(&RepoAvatar)()
	defer test.MockVariableValue(&Packages)()
	defer test.MockVariableValue(&Actions)()

	cfg, err := NewConfigProviderFromData(strings.ReplaceAll(content, "{root}", root))
	require.NoError(t, err)
	applyDeprecatedKeys(cfg)
	for _, load := range []func(ConfigProvider) error{loadAttachmentFrom, loadLFSFrom, loadPackagesFrom, loadActionsFrom, loadAvatarsFrom, loadRepoAvatarFrom} {
		if err := load(cfg); err != nil {
			return nil, err
		}
	}

	storages := map[string]string{}
	for name, storage := range map[string]*Storage{
		"attachments": Attachment.Storage, "lfs": LFS.Storage, "packages": Packages.Storage, "actions_log": Actions.LogStorage,
		"actions_artifacts": Actions.ArtifactStorage, "avatars": Avatar.Storage, "repo-avatars": RepoAvatar.Storage,
	} {
		switch storage.Type {
		case LocalStorageType:
			path, err := filepath.Rel(root, storage.Path)
			require.NoError(t, err)
			storages[name] = "local " + filepath.ToSlash(path)
		case S3StorageType:
			storages[name] = "s3 " + storage.S3Config.Bucket + " " + storage.S3Config.BasePath
		case AzureBlobStorageType:
			storages[name] = "azureblob " + storage.AzureBlobConfig.Container + " " + storage.AzureBlobConfig.BasePath
		}
		if storage.ServeDirect() {
			storages[name] += " direct"
		}
	}
	return storages, nil
}

func TestStorage(t *testing.T) {
	for _, tt := range []struct {
		name, config string
		others       string // the storages which are not in "want", "*" is the name of the storage
		want         map[string]string
	}{
		{"Default", "", "local appdata/*", nil},
		{"Local", "[storage]\nPATH = {root}/data", "local data/*", nil},
		{"LocalRelative", "[storage]\nSTORAGE_TYPE = local\nPATH = storages", "local appdata/storages/*", nil},
		{"LocalOverride", "[storage]\nPATH = {root}/data\n[lfs]\nPATH = {root}/lfs-dir\n[attachment]", "local data/*", map[string]string{"lfs": "local lfs-dir"}},
		{"LocalOverrideRelative", "[storage]\nPATH = {root}/data\n[lfs]\nPATH = lfs-dir", "local data/*", map[string]string{"lfs": "local data/lfs-dir"}},
		{"LocalByName", "[storage.lfs]\nSTORAGE_TYPE = local\nPATH = {root}/lfs-dir\n[lfs]", "local appdata/*", map[string]string{"lfs": "local lfs-dir"}},
		{"LocalByNameRelative", "[storage.lfs]\nSTORAGE_TYPE = local\nPATH = lfs-dir", "local appdata/*", map[string]string{"lfs": "local appdata/lfs-dir"}},
		{"LocalByNameWithoutType", "[storage.lfs]\nPATH = lfs-dir", "local appdata/*", map[string]string{"lfs": "local appdata/lfs-dir"}},
		{"LocalByNameEmpty", "[storage.attachments]\n[storage.lfs]", "local appdata/*", nil},
		{"LocalFirstByNameWithoutType", "[storage.attachments]\nPATH = att-dir", "local appdata/*", map[string]string{"attachments": "local appdata/att-dir"}},
		{"LocalByNameOverride", "[storage.lfs]\nSTORAGE_TYPE = local\nPATH = {root}/lfs-dir\n[lfs]\nPATH = {root}/other", "local appdata/*", map[string]string{"lfs": "local other"}},
		{"LocalOwnSection", "[lfs]\nSTORAGE_TYPE = local\nPATH = lfs-dir", "local appdata/*", map[string]string{"lfs": "local appdata/lfs-dir"}},
		{"LocalCustomTypeWithoutType", "[lfs]\nSTORAGE_TYPE = my_storage\n[storage.my_storage]\nPATH = lfs-dir", "local appdata/*", map[string]string{"lfs": "local appdata/lfs-dir"}},
		{"DeprecatedPath", "[server]\nLFS_CONTENT_PATH = old", "local appdata/*", map[string]string{"lfs": "local appdata/old"}},
		{"DeprecatedPathIgnored", "[server]\nLFS_CONTENT_PATH = old\n[lfs]\nPATH = new", "local appdata/*", map[string]string{"lfs": "local appdata/new"}},

		{"S3", "[storage]\nSTORAGE_TYPE = s3", "s3 gitea */", nil},
		{"S3BasePath", "[storage]\nSTORAGE_TYPE = s3\nS3_BASE_PATH = /prefix", "s3 gitea /prefix/*/", nil},
		{
			"S3Override", "[storage]\nSTORAGE_TYPE = s3\nS3_BUCKET = shared\nS3_BASE_PATH = /prefix\n[lfs]\nS3_BUCKET = own\nS3_BASE_PATH = /lfs\n[storage.attachments]\nS3_BASE_PATH = /att",
			"s3 shared /prefix/*/",
			map[string]string{"lfs": "s3 own /lfs", "attachments": "s3 shared /att"},
		},
		{
			"S3ByName", "[storage]\nS3_BUCKET = shared\n[storage.attachments]\nSTORAGE_TYPE = s3\n[storage.packages]\nSTORAGE_TYPE = s3\n[storage.actions_log]\nSTORAGE_TYPE = s3",
			"local appdata/*",
			map[string]string{"attachments": "s3 shared attachments/", "packages": "s3 shared packages/", "actions_log": "s3 shared actions_log/"},
		},
		{
			"S3SharedSection", "[storage]\nS3_BUCKET = unused\n[storage.s3]\nS3_BUCKET = shared\n[attachment]\nSTORAGE_TYPE = s3\n[lfs]\nSTORAGE_TYPE = s3\nS3_BUCKET = own\n[storage.lfs]\nS3_BUCKET = unused",
			"local appdata/*",
			map[string]string{"attachments": "s3 shared attachments/", "lfs": "s3 own lfs/"},
		},
		{
			"CustomType", "[storage.my_s3]\nSTORAGE_TYPE = s3\nS3_BUCKET = shared\n[attachment]\nSTORAGE_TYPE = my_s3\nS3_BUCKET = own\n[lfs]\nSTORAGE_TYPE = my_s3\nS3_BASE_PATH = my_lfs/\n[storage.actions_artifacts]\nSTORAGE_TYPE = my_s3",
			"local appdata/*",
			map[string]string{"attachments": "s3 own attachments/", "lfs": "s3 shared my_lfs/", "actions_artifacts": "s3 shared actions_artifacts/"},
		},
		{
			"OtherNameAsType", "[attachment]\nSTORAGE_TYPE = lfs\n[storage.lfs]\nSTORAGE_TYPE = s3\nS3_BUCKET = shared",
			"local appdata/*",
			map[string]string{"attachments": "s3 shared attachments/", "lfs": "s3 shared lfs/"},
		},
		{"ServeDirect", "[storage]\nSTORAGE_TYPE = s3\n[packages]\nSERVE_DIRECT = true", "s3 gitea */", map[string]string{"packages": "s3 gitea packages/ direct"}},
		{"ServeDirectByName", "[storage]\nSTORAGE_TYPE = s3\n[storage.packages]\nSERVE_DIRECT = true", "s3 gitea */", map[string]string{"packages": "s3 gitea packages/ direct"}},
		{
			"ServeDirectCustomType", "[storage.my_s3]\nSTORAGE_TYPE = s3\n[packages]\nSTORAGE_TYPE = my_s3\nS3_BASE_PATH = my_packages/\nSERVE_DIRECT = true",
			"local appdata/*",
			map[string]string{"packages": "s3 gitea my_packages/ direct"},
		},
		{ // FIXME: unlike the other storages, packages ignore the overrides here, but changing the path would lose the existing files
			"PackagesIgnoreOverride", "[storage.my_s3]\nSTORAGE_TYPE = s3\n[storage.packages]\nSTORAGE_TYPE = my_s3\nS3_BASE_PATH = my_packages/\nSERVE_DIRECT = true",
			"local appdata/*",
			map[string]string{"packages": "s3 gitea packages/"},
		},

		{"AzureBlob", "[storage]\nSTORAGE_TYPE = azureblob", "azureblob gitea */", nil},
		{
			"AzureBlobOverride", "[storage]\nSTORAGE_TYPE = azureblob\nAZURE_BLOB_CONTAINER = shared\nAZURE_BLOB_BASE_PATH = /prefix\n[lfs]\nAZURE_BLOB_BASE_PATH = /lfs\n[storage.attachments]\nAZURE_BLOB_BASE_PATH = /att",
			"azureblob shared /prefix/*/",
			map[string]string{"lfs": "azureblob shared /lfs", "attachments": "azureblob shared /att"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			storages, err := loadTestStorages(t, tt.config)
			require.NoError(t, err)
			for name, storage := range storages {
				want, ok := tt.want[name]
				if !ok {
					want = strings.ReplaceAll(tt.others, "*", name)
				}
				assert.Equal(t, want, storage, name)
			}
		})
	}

	for name, config := range map[string]string{
		"MissingSection":      "[lfs]\nSTORAGE_TYPE = my_storage\nPATH = archives",
		"FirstWithoutType":    "[attachment]\nSTORAGE_TYPE = my_storage\n[storage.my_storage]\nPATH = archives",
		"UnknownType":         "[lfs]\nSTORAGE_TYPE = my_storage\n[storage.my_storage]\nSTORAGE_TYPE = unknown",
		"UnknownTypeForLocal": "[lfs]\nSTORAGE_TYPE = local\n[storage.local]\nSTORAGE_TYPE = unknown",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadTestStorages(t, config)
			assert.Error(t, err)
		})
	}
}

func TestStorageCredentials(t *testing.T) {
	defer test.MockVariableValue(&LFS)()
	for _, section := range []string{"lfs", "storage.lfs", "storage"} {
		cfg, err := NewConfigProviderFromData("[" + section + "]\nSTORAGE_TYPE = s3\nS3_ACCESS_KEY_ID = id\nS3_SECRET_ACCESS_KEY = key\nS3_IAM_ENDPOINT = iam\nS3_USE_SSL = true")
		assert.NoError(t, err)
		assert.NoError(t, loadLFSFrom(cfg))
		s3 := LFS.Storage.S3Config
		assert.Equal(t, []any{"id", "key", "iam", true}, []any{s3.AccessKeyID, s3.SecretAccessKey, s3.IamEndpoint, s3.UseSSL}, section)
		s3 = LFS.Storage.ToShadowCopy().S3Config
		assert.Equal(t, []string{"******", "******"}, []string{s3.AccessKeyID, s3.SecretAccessKey})

		cfg, err = NewConfigProviderFromData("[" + section + "]\nSTORAGE_TYPE = azureblob\nAZURE_BLOB_ACCOUNT_NAME = name\nAZURE_BLOB_ACCOUNT_KEY = key")
		assert.NoError(t, err)
		assert.NoError(t, loadLFSFrom(cfg))
		azure := LFS.Storage.AzureBlobConfig
		assert.Equal(t, []string{"name", "key"}, []string{azure.AccountName, azure.AccountKey}, section)
		azure = LFS.Storage.ToShadowCopy().AzureBlobConfig
		assert.Equal(t, "******", azure.AccountKey)
	}
}

func Test_getStorageDeprecatedMinioKeys(t *testing.T) {
	t.Run("legacy MINIO_ keys still populate config", func(t *testing.T) {
		savedProblems := StartupProblems
		StartupProblems = nil
		defer func() { StartupProblems = savedProblems }()

		legacyKeys := []string{"MINIO_ENDPOINT", "MINIO_ACCESS_KEY_ID", "MINIO_SECRET_ACCESS_KEY", "MINIO_BUCKET", "MINIO_BASE_PATH", "MINIO_USE_SSL"}
		cfg, err := NewConfigProviderFromData(`
[storage]
STORAGE_TYPE = minio
MINIO_ENDPOINT = minio.example.com:9000
MINIO_IAM_ENDPOINT = https://%(MINIO_ENDPOINT)s/iam
MINIO_ACCESS_KEY_ID = old_access
MINIO_SECRET_ACCESS_KEY = old_secret
MINIO_BUCKET = old-bucket
MINIO_BASE_PATH = /old-prefix
MINIO_USE_SSL = true
`)
		assert.NoError(t, err)
		assert.NoError(t, loadLFSFrom(cfg))
		assert.Equal(t, "minio.example.com:9000", LFS.Storage.S3Config.Endpoint)
		assert.Equal(t, "https://minio.example.com:9000/iam", LFS.Storage.S3Config.IamEndpoint)
		assert.Equal(t, "old_access", LFS.Storage.S3Config.AccessKeyID)
		assert.Equal(t, "old_secret", LFS.Storage.S3Config.SecretAccessKey)
		assert.Equal(t, "old-bucket", LFS.Storage.S3Config.Bucket)
		assert.True(t, LFS.Storage.S3Config.UseSSL)
		assert.Equal(t, "/old-prefix/lfs/", LFS.Storage.S3Config.BasePath)

		joined := fmt.Sprint(StartupProblems)
		assert.Contains(t, joined, "storage type `minio`")
		for _, k := range legacyKeys {
			assert.Contains(t, joined, k, "expected deprecation warning for %s", k)
		}
	})

	t.Run("S3_ takes precedence when both are set", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData(`
[storage]
STORAGE_TYPE = minio
MINIO_BUCKET = old-bucket
S3_BUCKET = new-bucket
`)
		assert.NoError(t, err)
		assert.NoError(t, loadLFSFrom(cfg))
		assert.Equal(t, "new-bucket", LFS.Storage.S3Config.Bucket)
	})

	t.Run("legacy overrides stay local after parent migration", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData(`
[storage]
STORAGE_TYPE = minio
MINIO_BUCKET = default-bucket
MINIO_BASE_PATH = /default-prefix

[storage.lfs]
MINIO_BUCKET = lfs-bucket
MINIO_BASE_PATH = /lfs-prefix
`)
		assert.NoError(t, err)
		assert.NoError(t, loadAttachmentFrom(cfg))
		assert.NoError(t, loadLFSFrom(cfg))
		assert.Equal(t, "lfs-bucket", LFS.Storage.S3Config.Bucket)
		assert.Equal(t, "/lfs-prefix", LFS.Storage.S3Config.BasePath)
		assert.NoError(t, loadAttachmentFrom(cfg))
		assert.Equal(t, "default-bucket", Attachment.Storage.S3Config.Bucket)
		assert.Equal(t, "/default-prefix/attachments/", Attachment.Storage.S3Config.BasePath)
	})

	t.Run("both types select the legacy section", func(t *testing.T) {
		for _, storageType := range []string{"s3", "minio"} {
			t.Run(storageType, func(t *testing.T) {
				cfg, err := NewConfigProviderFromData(`
[picture]
AVATAR_STORAGE_TYPE = ` + storageType + `

[storage]
MINIO_ACCESS_KEY_ID = inherited-access

[storage.lfs]
STORAGE_TYPE = ` + storageType + `

[storage.minio]
S3_ENDPOINT = s3.example.com:9000
S3_BUCKET = shared-bucket
`)
				assert.NoError(t, err)
				assert.NoError(t, loadLFSFrom(cfg))
				assert.Equal(t, S3StorageType, LFS.Storage.Type)
				assert.Equal(t, "inherited-access", LFS.Storage.S3Config.AccessKeyID)
				assert.Equal(t, "s3.example.com:9000", LFS.Storage.S3Config.Endpoint)
				assert.Equal(t, "shared-bucket", LFS.Storage.S3Config.Bucket)
				assert.NoError(t, loadAvatarsFrom(cfg))
				assert.Equal(t, S3StorageType, Avatar.Storage.Type)
				assert.Equal(t, "shared-bucket", Avatar.Storage.S3Config.Bucket)
			})
		}
	})

	t.Run("each type prefers its own section", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData(`
[picture]
AVATAR_STORAGE_TYPE = minio
REPOSITORY_AVATAR_STORAGE_TYPE = s3

[storage.minio]
S3_BUCKET = minio-bucket

[storage.s3]
S3_BUCKET = s3-bucket
`)
		assert.NoError(t, err)
		assert.NoError(t, loadAvatarsFrom(cfg))
		assert.NoError(t, loadRepoAvatarFrom(cfg))
		assert.Equal(t, "minio-bucket", Avatar.Storage.S3Config.Bucket)
		assert.Equal(t, "s3-bucket", RepoAvatar.Storage.S3Config.Bucket)
	})

	t.Run("legacy keys inherited from parent sections", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData(`
[actions]
STORAGE_TYPE = minio
MINIO_ENDPOINT = artifacts.example.com:9000

[actions.artifacts]
MINIO_BASE_PATH = /artifacts
`)
		assert.NoError(t, err)
		assert.NoError(t, loadActionsFrom(cfg))
		assert.Equal(t, S3StorageType, Actions.ArtifactStorage.Type)
		assert.Equal(t, "artifacts.example.com:9000", Actions.ArtifactStorage.S3Config.Endpoint)
		assert.Equal(t, "/artifacts", Actions.ArtifactStorage.S3Config.BasePath)
	})
}
